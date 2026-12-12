// Comando gate: CLI del equipo 6_Filtro_de_Riesgo de Black Factory.
//
//	gate check <dir-tarea> [--hitl "motivo"]... [--json]
//	gate approve <dir-tarea> --by "<persona>"   (solo en una terminal interactiva)
//	gate status <dir-tarea> [--json]
//	gate integrate <dir-tarea> --target <rama> [--test "cmd"]... [--apply] [--json]
//
// Códigos de salida: 0 vía rápida o HITL aprobado (integrate: lista o
// integrada), 5 HITL pendiente de una persona, 6 integrate requiere acción
// (conflicto, re-revisión o comprobaciones fallidas), 1 error, 2 uso incorrecto.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	riskgate "blackfactory/riskgate"
)

const (
	exitOK      = 0
	exitError   = 1
	exitUsage   = 2
	exitPending = 5
	exitAction  = 6
)

type env struct {
	in          io.Reader
	out, errOut io.Writer
	now         func() time.Time
	isTTY       bool
}

func main() {
	info, _ := os.Stdin.Stat()
	os.Exit(run(os.Args[1:], env{in: os.Stdin, out: os.Stdout, errOut: os.Stderr, now: time.Now,
		isTTY: info != nil && info.Mode()&os.ModeCharDevice != 0}))
}

func run(args []string, e env) int {
	if len(args) == 0 {
		usage(e.errOut)
		return exitUsage
	}
	switch args[0] {
	case "check":
		return cmdCheck(args[1:], e)
	case "approve":
		return cmdApprove(args[1:], e)
	case "status":
		return cmdStatus(args[1:], e)
	case "integrate":
		return cmdIntegrate(args[1:], e)
	case "-h", "--help", "help":
		usage(e.out)
		return exitOK
	}
	fmt.Fprintf(e.errOut, "subcomando desconocido: %s\n", args[0])
	usage(e.errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: gate <subcomando> [banderas]

Subcomandos:
  check    Aplica las reglas deterministas (y --hitl del agente) y decide FAST_TRACK o HITL
  approve  Aprobación humana de una ruta HITL (terminal interactiva y «aprobar»)
  status     Indica si la rama puede integrarse
  integrate  Fusión de prueba con la rama destino + comprobaciones de la tarea y del proyecto; --apply avanza la rama destino

Códigos de salida: 0 vía rápida o HITL aprobado (integrate: lista o integrada), 5 HITL pendiente,
6 integrate requiere acción, 1 error, 2 uso incorrecto.
`)
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, "; ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func splitArgs(args []string, valued map[string]bool) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if valued[strings.TrimLeft(a, "-")] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return flags, pos
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func printResult(w io.Writer, task string, r riskgate.Result) {
	fmt.Fprintf(w, "Ruta: %s (nivel %d, ciclo %d) · informe: %s/gate/gate.md\n", r.Route, r.Tier, r.Cycle, task)
	for _, m := range r.Reasons {
		fmt.Fprintf(w, "  - %s\n", m)
	}
	if len(r.SoftNotes) > 0 {
		fmt.Fprintln(w, "Notas del filtro (no bloquean)")
		for _, note := range r.SoftNotes {
			fmt.Fprintf(w, "  - %s\n", note)
		}
	}
}

func cmdCheck(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"hitl": true})
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	var hitl multi
	fs.Var(&hitl, "hitl", "motivo de la evaluación asistida para exigir revisión humana (repetible)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(e.errOut, `uso: gate check <dir-tarea> [--hitl "motivo"]... [--json]`)
		return exitUsage
	}
	r, err := riskgate.Check(pos[0], hitl, e.now())
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, r)
	} else {
		printResult(e.out, pos[0], r)
	}
	if r.Route == riskgate.RouteHITL {
		return exitPending
	}
	return exitOK
}

func cmdApprove(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"by": true})
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	by := fs.String("by", "", "persona que aprueba")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || strings.TrimSpace(*by) == "" {
		fmt.Fprintln(e.errOut, `uso: gate approve <dir-tarea> --by "<persona>"`)
		return exitUsage
	}
	if !e.isTTY {
		fmt.Fprintln(e.errOut, "error: gate approve requiere una terminal interactiva: la aprobación la hace una persona, nunca un agente")
		return exitError
	}
	st, err := riskgate.GetStatus(pos[0])
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	printResult(e.out, pos[0], st.Result)
	fmt.Fprintf(e.out, "Vas a aprobar la integración de %s (commit %s) como %q.\nEscribe «aprobar» para confirmar: ", st.Result.Branch, st.Result.Head, *by)
	line, _ := bufio.NewReader(e.in).ReadString('\n')
	if strings.TrimSpace(line) != "aprobar" {
		fmt.Fprintln(e.errOut, "cancelado: no se escribió «aprobar»")
		return exitError
	}
	a, err := riskgate.Approve(pos[0], *by, st.Result, e.now())
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(e.out, "aprobado por %s (commit %s)\n", a.By, a.Head)
	return exitOK
}

func cmdStatus(args []string, e env) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(e.errOut, "uso: gate status <dir-tarea> [--json]")
		return exitUsage
	}
	st, err := riskgate.GetStatus(pos[0])
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, st)
	} else {
		printResult(e.out, pos[0], st.Result)
		switch {
		case st.Result.Route == riskgate.RouteFast:
			fmt.Fprintln(e.out, "  puede integrarse por la vía rápida")
		case st.Cleared:
			fmt.Fprintf(e.out, "  aprobado por %s: puede integrarse (PR)\n", st.Approval.By)
		default:
			fmt.Fprintln(e.out, "  pendiente de aprobación humana (gate approve)")
		}
	}
	if !st.Cleared {
		return exitPending
	}
	return exitOK
}

func cmdIntegrate(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"target": true, "test": true})
	fs := flag.NewFlagSet("integrate", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	target := fs.String("target", "", "rama destino (p. ej. main)")
	keepHistory := fs.Bool("keep-history", false, "conserva los commits de la tarea (merge --no-ff) en lugar de integrar un solo commit")
	var tests multi
	fs.Var(&tests, "test", "prueba del proyecto sobre el resultado de la fusión (repetible)")
	apply := fs.Bool("apply", false, "si todo pasa, avanzar la rama destino")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || strings.TrimSpace(*target) == "" {
		fmt.Fprintln(e.errOut, `uso: gate integrate <dir-tarea> --target <rama> [--test "cmd"]... [--apply] [--json]`)
		return exitUsage
	}
	in, err := riskgate.Integrate(pos[0], riskgate.IntegrateOptions{Target: *target, Tests: tests, Apply: *apply, KeepHistory: *keepHistory, Now: e.now()})
	if errors.Is(err, riskgate.ErrNotCleared) {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitPending
	}
	if err != nil && in.TargetCommit == "" {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, in)
	} else {
		fmt.Fprintf(e.out, "Integración en %s · informe: %s/gate/integration.md\n", in.Target, pos[0])
		for _, c := range in.Checks {
			fmt.Fprintf(e.out, "  %s: `%s` → %d\n", c.Chunk, c.Command, c.ExitCode)
		}
		for _, a := range in.Actions {
			fmt.Fprintf(e.out, "  - %s\n", a)
		}
		switch {
		case in.Applied:
			fmt.Fprintf(e.out, "  %s avanzó a %s\n", in.Target, in.MergeCommit)
		case in.Ready && !in.AlreadyMerged:
			fmt.Fprintf(e.out, "  lista para integrarse (commit de prueba %s); usa --apply para avanzar %s\n", in.MergeCommit, in.Target)
		}
	}
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if !in.Ready {
		return exitAction
	}
	return exitOK
}
