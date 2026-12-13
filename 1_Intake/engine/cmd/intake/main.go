// Comando intake: CLI del equipo 1_Intake de Black Factory.
//
//	intake new      --title T (--request R | --from-file F) [--dir D] [--json]
//	intake validate <workitem.md> [--json]
//	intake triage   <workitem.md> [--vault V] [--json]
//
// Códigos de salida: 0 ok (triage: FTD o ASDD), 1 error o WorkItem inválido,
// 2 uso incorrecto, 3 triage CONSULTA, 4 triage ACLARAR.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	intake "blackfactory/intake"
)

const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitConsulta = 3
	exitAclarar  = 4
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now))
}

func run(args []string, out, errOut io.Writer, now func() time.Time) int {
	if len(args) == 0 {
		usage(errOut)
		return exitUsage
	}
	switch args[0] {
	case "new":
		return cmdNew(args[1:], out, errOut, now)
	case "validate":
		return cmdValidate(args[1:], out, errOut)
	case "triage":
		return cmdTriage(args[1:], out, errOut, now)
	case "-h", "--help", "help":
		usage(out)
		return exitOK
	}
	fmt.Fprintf(errOut, "subcomando desconocido: %s\n", args[0])
	usage(errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: intake <subcomando> [banderas]

Subcomandos:
  new       Crea un WorkItem en borrador (--title, --request o --from-file, --dir)
  validate  Valida esquema, valores permitidos, coherencia y G4 de un WorkItem
  triage    Valida, asigna carril (FTD | ASDD | CONSULTA | ACLARAR) y marca zonas de riesgo (--vault)

Códigos de salida: 0 ok/FTD/ASDD, 1 error o inválido, 2 uso, 3 CONSULTA, 4 ACLARAR.
`)
}

// splitArgs separa banderas de argumentos posicionales para admitir ambos órdenes.
func splitArgs(args []string, valued map[string]bool) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if valued[name] && !strings.Contains(a, "=") && i+1 < len(args) {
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

func cmdNew(args []string, out, errOut io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	fs.SetOutput(errOut)
	title := fs.String("title", "", "título del WorkItem")
	project := fs.String("project", "", "proyecto destino (decide qué zonas de riesgo aplican; vacío = todas)")
	request := fs.String("request", "", "texto de la petición")
	fromFile := fs.String("from-file", "", "archivo con el texto de la petición")
	dir := fs.String("dir", "", "carpeta de WorkItems (por defecto <raíz del repo>/1_Intake/work_items)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if strings.TrimSpace(*title) == "" {
		fmt.Fprintln(errOut, "error: --title es obligatorio")
		return exitUsage
	}
	if *dir == "" {
		root, err := findRepoRoot()
		if err != nil {
			fmt.Fprintln(errOut, "error:", err, "(indica --dir)")
			return exitUsage
		}
		*dir = filepath.Join(root, "1_Intake", "work_items")
	}
	if (*request == "") == (*fromFile == "") {
		fmt.Fprintln(errOut, "error: indica exactamente uno de --request o --from-file")
		return exitUsage
	}
	source, text := "cli", *request
	if *fromFile != "" {
		raw, err := os.ReadFile(*fromFile)
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return exitError
		}
		source, text = "file", string(raw)
	}
	path, err := intake.New(intake.NewOptions{Dir: *dir, Title: *title, Request: text, Source: source, Project: *project, Now: now()})
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(out, map[string]string{"path": path})
	} else {
		fmt.Fprintln(out, path)
	}
	return exitOK
}

func loadAndValidate(path string, errOut io.Writer) (intake.WorkItem, []intake.Issue, bool) {
	wi, err := intake.Load(path)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return wi, nil, false
	}
	return wi, intake.Validate(wi), true
}

func cmdValidate(args []string, out, errOut io.Writer) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: intake validate <workitem.md> [--json]")
		return exitUsage
	}
	_, issues, ok := loadAndValidate(pos[0], errOut)
	if !ok {
		return exitError
	}
	if *asJSON {
		writeJSON(out, map[string]any{"ok": len(issues) == 0, "issues": issues})
	} else {
		printIssues(out, pos[0], issues)
	}
	if len(issues) > 0 {
		return exitError
	}
	return exitOK
}

func printIssues(w io.Writer, path string, issues []intake.Issue) {
	if len(issues) == 0 {
		fmt.Fprintf(w, "%s: válido\n", path)
		return
	}
	fmt.Fprintf(w, "%s: %d problema(s)\n", path, len(issues))
	for _, i := range issues {
		fmt.Fprintf(w, "  - %s\n", i)
	}
}

func cmdTriage(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{"vault": true})
	fs := flag.NewFlagSet("triage", flag.ContinueOnError)
	fs.SetOutput(errOut)
	vault := fs.String("vault", "", "bóveda de 0_Brain (para cruzar affected_paths con wiki/risk_zones.md)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: intake triage <workitem.md> [--vault V] [--json]")
		return exitUsage
	}
	path := pos[0]
	res, issues, err := intake.Triage(path, *vault, now())
	if errors.Is(err, intake.ErrInputInvalid) {
		printIssues(errOut, path, issues)
		return exitError
	}
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if res.Warning != "" {
		fmt.Fprintln(errOut, "aviso:", res.Warning)
	}
	dec, risk, ts := intake.Decision{Lane: res.Lane, Reason: res.Reason}, res.RiskZones, res.TriagedAt
	wi := struct{ ID string }{res.ID}

	if *asJSON {
		writeJSON(out, map[string]any{"id": wi.ID, "lane": dec.Lane, "reason": dec.Reason, "risk_zones": risk, "triaged_at": ts})
	} else {
		fmt.Fprintf(out, "%s → %s (%s)\n", wi.ID, dec.Lane, dec.Reason)
		if len(risk) > 0 {
			fmt.Fprintf(out, "  zonas de riesgo: %s (para 6_Filtro_de_Riesgo)\n", strings.Join(risk, ", "))
		}
	}
	switch dec.Lane {
	case intake.LaneConsulta:
		return exitConsulta
	case intake.LaneAclarar:
		return exitAclarar
	}
	return exitOK
}

// findRepoRoot sube desde el directorio actual hasta la raíz de Black Factory
// (la carpeta que contiene 0_Brain/ y 1_Intake/).
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		a, errA := os.Stat(filepath.Join(dir, "0_Brain"))
		b, errB := os.Stat(filepath.Join(dir, "1_Intake"))
		if errA == nil && errB == nil && a.IsDir() && b.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no se encontró la raíz de Black Factory desde el directorio actual")
		}
		dir = parent
	}
}
