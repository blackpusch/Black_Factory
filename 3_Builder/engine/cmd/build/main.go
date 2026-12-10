// Comando build: CLI del equipo 3_Builder de Black Factory.
//
//	build plan     <spec.md>                                   (ASDD: crea plans/<slug>.md)
//	build task     <ftd.md|plan.md> --repo R [--branch B] [--tasks-root D] [--worktree-root W] [--json]
//	build ready    <dir-tarea> [--json]
//	build evidence <dir-tarea> [--json]
//
// Códigos de salida: 0 ok, 1 error o no listo, 2 uso incorrecto.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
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
	case "plan":
		return cmdPlan(args[1:], out, errOut, now)
	case "task":
		return cmdTask(args[1:], out, errOut, now)
	case "ready":
		return cmdReady(args[1:], out, errOut)
	case "evidence":
		return cmdEvidence(args[1:], out, errOut)
	case "reverify":
		return cmdReverify(args[1:], out, errOut, now)
	case "rework":
		return cmdRework(args[1:], out, errOut, now)
	case "-h", "--help", "help":
		usage(out)
		return exitOK
	}
	fmt.Fprintf(errOut, "subcomando desconocido: %s\n", args[0])
	usage(errOut)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Uso: build <subcomando> [banderas]

Subcomandos:
  plan      Crea el plan ASDD (plans/<slug>.md) de una spec aprobada
  task      Crea worktree + rama y la tarea GengiSWAP (index.md + chunks) de un FTD o plan
  ready     Comprueba que la tarea no tiene marcadores y que gengis la parsea y valida
  evidence  Lleva al documento la evidencia literal de gengis (.ring/state.json)
  reverify  Repite en el worktree los comandos de verificación sobre el HEAD actual (tras correcciones fuera de gengis)
  rework    Abre un chunk de corrección dentro del anillo de gengis tras un REWORK de 5_Cycle_Approver

Códigos de salida: 0 ok, 1 error o no listo, 2 uso incorrecto.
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

func cmdPlan(args []string, out, errOut io.Writer, now func() time.Time) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "uso: build plan <spec.md>")
		return exitUsage
	}
	p, err := builder.Plan(args[0], now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintln(out, p)
	return exitOK
}

// findRepoRoot sube hasta la raíz de Black Factory (contiene 0_Brain/ y GengiSWAP/).
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		a, errA := os.Stat(filepath.Join(dir, "0_Brain"))
		b, errB := os.Stat(filepath.Join(dir, "GengiSWAP"))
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

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type formatterSliceFlag []bfcore.FormatterRule

func (f *formatterSliceFlag) String() string { return fmt.Sprintf("%d regla(s)", len(*f)) }
func (f *formatterSliceFlag) Set(v string) error {
	rule, err := bfcore.ParseFormatterSpec(v)
	if err != nil {
		return err
	}
	*f = append(*f, rule)
	return nil
}

func cmdTask(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, map[string]bool{
		"repo":             true,
		"tasks-root":       true,
		"worktree-root":    true,
		"branch":           true,
		"from":             true,
		"maturity":         true,
		"format":           true,
		"sidecar":          true,
		"ignore-generated": true,
	})
	fs := flag.NewFlagSet("task", flag.ContinueOnError)
	fs.SetOutput(errOut)
	repo := fs.String("repo", "", "repositorio destino")
	tasksRoot := fs.String("tasks-root", "", "carpeta de tareas gengis (por defecto <raíz>/GengiSWAP/gengis_task)")
	wtRoot := fs.String("worktree-root", "", "carpeta de worktrees (por defecto <repo>/../<repo>.worktrees)")
	branch := fs.String("branch", "", "rama nueva del build (por defecto bf/<slug>; no debe existir)")
	from := fs.String("from", "", "la rama nueva parte de este ref (p. ej. la rama de un FTD promovido)")
	maturity := fs.String("maturity", "", "perfil de madurez (beta | prod)")
	var formatters formatterSliceFlag
	var sidecars stringSliceFlag
	var ignoreGenerated stringSliceFlag
	fs.Var(&formatters, "format", "regla de auto-formateo '.ext1,.ext2:bin args' (repetible)")
	fs.Var(&sidecars, "sidecar", "sufijo o patrón sidecar permitido junto a CanModify (repetible)")
	fs.Var(&ignoreGenerated, "ignore-generated", "patrón de artefacto generado a ignorar (repetible)")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || *repo == "" {
		fmt.Fprintln(errOut, "uso: build task <ftd.md|plan.md> --repo R [--branch B] [--from REF] [--tasks-root D] [--worktree-root W] [--maturity beta|prod] [--format SPEC] [--sidecar PAT] [--ignore-generated PAT] [--json]")
		return exitUsage
	}
	if *tasksRoot == "" {
		root, err := findRepoRoot()
		if err != nil {
			fmt.Fprintln(errOut, "error:", err, "(indica --tasks-root)")
			return exitUsage
		}
		*tasksRoot = filepath.Join(root, "GengiSWAP", "gengis_task")
	}
	res, err := builder.Task(builder.TaskOptions{
		DocPath:         pos[0],
		Repo:            *repo,
		TasksRoot:       *tasksRoot,
		WorktreeRoot:    *wtRoot,
		Branch:          *branch,
		From:            *from,
		Maturity:        *maturity,
		Formatters:      []bfcore.FormatterRule(formatters),
		Sidecars:        []string(sidecars),
		IgnoreGenerated: []string(ignoreGenerated),
		Now:             now(),
	})
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(out, res)
		return exitOK
	}
	fmt.Fprintf(out, "Tarea:    %s (%d chunks)\nWorktree: %s (rama %s)\n", res.TaskDir, res.Chunks, res.Worktree, res.Branch)
	fmt.Fprintln(out, "Siguiente: completa <COMANDO_…> y <PRUEBA_DE_FALLO> en los chunks (rol Preparador) y ejecuta build ready.")
	return exitOK
}

func cmdReady(args []string, out, errOut io.Writer) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("ready", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: build ready <dir-tarea> [--json]")
		return exitUsage
	}
	issues := builder.Ready(pos[0])
	if *asJSON {
		writeJSON(out, map[string]any{"ready": len(issues) == 0, "issues": issues})
	} else if len(issues) == 0 {
		fmt.Fprintf(out, "%s: lista para gengis plan\n", pos[0])
	} else {
		fmt.Fprintf(out, "%s: NO lista (%d problema(s))\n", pos[0], len(issues))
		for _, i := range issues {
			fmt.Fprintf(out, "  - %s\n", i)
		}
	}
	if len(issues) > 0 {
		return exitError
	}
	return exitOK
}

func cmdEvidence(args []string, out, errOut io.Writer) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("evidence", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: build evidence <dir-tarea> [--json]")
		return exitUsage
	}
	res, err := builder.Evidence(pos[0])
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(out, res)
		return exitOK
	}
	fmt.Fprintf(out, "%s: %d tarea(s) marcadas con evidencia; tarea gengis %s\n", res.Doc, len(res.Marked), res.TaskStatus)
	if len(res.Pending) > 0 {
		fmt.Fprintf(out, "  chunks pendientes: %s\n", strings.Join(res.Pending, ", "))
	}
	return exitOK
}

func cmdReverify(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("reverify", flag.ContinueOnError)
	fs.SetOutput(errOut)
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: build reverify <dir-tarea>")
		return exitUsage
	}
	rv, outputs, err := builder.Reverify(pos[0], now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	for i, r := range rv.Results {
		fmt.Fprintf(out, "%s: `%s` → %d\n", r.Chunk, r.Command, r.ExitCode)
		if r.ExitCode != 0 && strings.TrimSpace(outputs[i]) != "" {
			fmt.Fprintf(out, "  %s\n", strings.ReplaceAll(strings.TrimSpace(outputs[i]), "\n", "\n  "))
		}
	}
	if !rv.Passed {
		fmt.Fprintf(errOut, "reverificación fallida en %s\n", rv.Head)
		return exitError
	}
	fmt.Fprintf(out, "reverificado %s: todas las comprobaciones en 0\n", rv.Head)
	return exitOK
}

func cmdRework(args []string, out, errOut io.Writer, now func() time.Time) int {
	flags, pos := splitArgs(args, nil)
	fs := flag.NewFlagSet("rework", flag.ContinueOnError)
	fs.SetOutput(errOut)
	if err := fs.Parse(flags); err != nil || len(pos) != 1 {
		fmt.Fprintln(errOut, "uso: build rework <dir-tarea>")
		return exitUsage
	}
	id, err := builder.Rework(pos[0], now())
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return exitError
	}
	fmt.Fprintf(out, "chunk de corrección %s abierto en el anillo: el Chef corrige y siguen gengis check / gengis decide, build evidence y review packet\n", id)
	return exitOK
}
