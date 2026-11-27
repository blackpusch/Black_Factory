// Comando review: CLI del equipo 4_Revisores de Black Factory.
//
//	review packet <dir-tarea> [--vault V] [--json]
//	review submit <dir-tarea> --reviewer <security|quality|ux|ui> --file <informe.md>
//	review status <dir-tarea> [--json]
//
// Códigos de salida: 0 ok (status: panel completo), 1 error o panel incompleto, 2 uso incorrecto.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	reviewers "blackfactory/reviewers"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now)) }

func run(args []string, out, errOut io.Writer, now func() time.Time) int {
	if len(args) == 0 {
		usage(errOut)
		return exitUsage
	}
	switch args[0] {
	case "packet":
		return cmdPacket(args[1:], out, errOut, now)
	case "submit":
		return cmdSubmit(args[1:], out, errOut, now)
	case "status":
		return cmdStatus(args[1:], out, errOut)
	case "-h", "--help", "help":
		usage(out)
		return exitOK
	}
	fmt.Fprintf(errOut, "subcomando desconocido: %s\n", args[0])
	usage(errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: review <subcomando> [banderas]

Subcomandos:
  packet  Genera review/packet.md|json: diff del worktree, evidencia, nivel de riesgo y revisores obligatorios
  submit  Valida y registra el informe de un revisor (security | quality | ux | ui)
  status  Indica revisores obligatorios, entregados, desactualizados y conteo de hallazgos

Códigos de salida: 0 ok (status: panel completo), 1 error o incompleto, 2 uso incorrecto.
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

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func cmdPacket(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{"vault": true})
	fs := flag.NewFlagSet("packet", flag.ContinueOnError)
	fs.SetOutput(errOut)
	vault := fs.String("vault", "", "bóveda de 0_Brain (zonas de riesgo y contexto)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: review packet <dir-tarea> [--vault V] [--json]")
		return exitUsage
	}
	p, err := reviewers.Packet(pos[0], *vault, now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(out, p)
		return exitOK
	}
	req := "ninguno"
	if len(p.Required) > 0 {
		req = strings.Join(p.Required, ", ")
	}
	fmt.Fprintf(out, "Paquete: %s/review/packet.md\nID del paquete: %s (entrégalo al revisor y úsalo en review submit --packet)\nNivel de riesgo %d (%s)\nRevisores obligatorios: %s\n",
		pos[0], p.ID, p.Tier, strings.Join(p.TierReasons, "; "), req)
	return exitOK
}

func cmdSubmit(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{"reviewer": true, "file": true, "packet": true})
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	fs.SetOutput(errOut)
	reviewer := fs.String("reviewer", "", "rol del revisor")
	file := fs.String("file", "", "informe del revisor")
	packet := fs.String("packet", "", "ID del paquete que se entregó al revisor (cabecera de packet.md)")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || *reviewer == "" || *file == "" || *packet == "" {
		fmt.Fprintln(errOut, "uso: review submit <dir-tarea> --packet <ID> --reviewer <security|quality|ux|ui> --file <informe.md>")
		return exitUsage
	}
	rep, err := reviewers.Submit(pos[0], *packet, *reviewer, *file, now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(out, "%s: %s (%d hallazgo(s))\n", rep.Reviewer, rep.Verdict, len(rep.Findings))
	return exitOK
}

func cmdStatus(args []string, out, errOut io.Writer) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: review status <dir-tarea> [--json]")
		return exitUsage
	}
	st, err := reviewers.GetStatus(pos[0])
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(out, st)
	} else {
		fmt.Fprintf(out, "Nivel %d · obligatorios: %v · entregados: %v · faltan: %v\n", st.Tier, st.Required, st.Submitted, st.Missing)
		if len(st.Stale) > 0 {
			fmt.Fprintf(out, "  informes de un paquete anterior (repetir): %v\n", st.Stale)
		}
		if !st.Current {
			fmt.Fprintln(out, "  el worktree cambió desde el paquete: ejecuta review packet y repite la revisión")
		}
		fmt.Fprintf(out, "  hallazgos: P0=%d P1=%d P2=%d P3=%d · panel completo: %v\n", st.Counts["P0"], st.Counts["P1"], st.Counts["P2"], st.Counts["P3"], st.Complete)
	}
	if !st.Complete {
		return exitError
	}
	return exitOK
}
