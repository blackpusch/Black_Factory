// Comando cycle: CLI del equipo 5_Cycle_Approver de Black Factory.
//
//	cycle decide <dir-tarea> [--max-cycles N] [--json]
//	cycle status <dir-tarea> [--json]
//
// Códigos de salida: 0 APPROVE, 3 REWORK, 4 ESCALATE, 5 INCOMPLETE, 1 error (o
// decisión que ya no vale), 2 uso incorrecto.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	approver "blackfactory/approver"
)

const (
	exitApprove  = 0
	exitError    = 1
	exitUsage    = 2
	exitRework   = 3
	exitEscalate = 4
	exitIncomp   = 5
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now)) }

func run(args []string, out, errOut io.Writer, now func() time.Time) int {
	if len(args) == 0 {
		usage(errOut)
		return exitUsage
	}
	switch args[0] {
	case "decide":
		return cmdDecide(args[1:], out, errOut, now)
	case "status":
		return cmdStatus(args[1:], out, errOut)
	case "outcome":
		return cmdOutcome(args[1:], out, errOut, now)
	case "-h", "--help", "help":
		usage(out)
		return exitApprove
	}
	fmt.Fprintf(errOut, "subcomando desconocido: %s\n", args[0])
	usage(errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: cycle <subcomando> [banderas]

Subcomandos:
  decide  Consolida el panel de 4_Revisores y decide: APPROVE, REWORK (feedback a 3_Builder), ESCALATE o INCOMPLETE (construcción sin terminar)
  status  Muestra la última decisión y comprueba que sigue valiendo
  outcome Registra el resultado de un hallazgo (fixed | false | intentional | irrelevant) con su evidencia

Códigos de salida: 0 APPROVE, 3 REWORK, 4 ESCALATE, 5 INCOMPLETE, 1 error, 2 uso incorrecto.
`)
}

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

func exitFor(v string) int {
	switch v {
	case approver.VerdictApprove:
		return exitApprove
	case approver.VerdictRework:
		return exitRework
	case approver.VerdictEscalate:
		return exitEscalate
	case approver.VerdictIncomplete:
		return exitIncomp
	}
	return exitError
}

func print(out io.Writer, task string, d approver.Decision, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(d)
		return
	}
	fmt.Fprintf(out, "Ciclo %d de %d: %s — %s\n", d.Cycle, d.MaxCycles, d.Verdict, d.Reason)
	fmt.Fprintf(out, "  bloqueantes: %d · notas: %d · informe: %s/%s\n", len(d.Blocking), len(d.Notes), task, d.Report)
	if len(d.Missing) > 0 {
		fmt.Fprintln(out, "  construcción incompleta:")
		for _, m := range d.Missing {
			fmt.Fprintf(out, "    - %s\n", m)
		}
	}
}

func cmdDecide(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{"max-cycles": true})
	fs := flag.NewFlagSet("decide", flag.ContinueOnError)
	fs.SetOutput(errOut)
	max := fs.Int("max-cycles", 0, "máximo de ciclos antes de escalar (por defecto 3; se fija en la primera decisión)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: cycle decide <dir-tarea> [--max-cycles N] [--json]")
		return exitUsage
	}
	d, err := approver.Decide(pos[0], *max, now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	print(out, pos[0], d, *asJSON)
	return exitFor(d.Verdict)
}

func cmdStatus(args []string, out, errOut io.Writer) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: cycle status <dir-tarea> [--json]")
		return exitUsage
	}
	d, err := approver.Verify(pos[0])
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	print(out, pos[0], d, *asJSON)
	return exitFor(d.Verdict)
}

func cmdOutcome(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{"status": true, "evidence": true})
	fs := flag.NewFlagSet("outcome", flag.ContinueOnError)
	fs.SetOutput(errOut)
	status := fs.String("status", "", "fixed | false | intentional | irrelevant")
	evidence := fs.String("evidence", "", "commit y test que lo corrigen, o por qué no es un defecto")
	if err := fs.Parse(flags); err != nil || len(pos) != 2 || *status == "" {
		fmt.Fprintln(errOut, `uso: cycle outcome <dir-tarea> <F-NNN> --status fixed|false|intentional|irrelevant --evidence "…"`)
		return exitUsage
	}
	it, err := approver.RecordOutcome(pos[0], pos[1], *status, *evidence, now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(out, "%s: %s (ciclo %d)\n", it.ID, it.Outcome, it.OutcomeCycle)
	return exitApprove
}
