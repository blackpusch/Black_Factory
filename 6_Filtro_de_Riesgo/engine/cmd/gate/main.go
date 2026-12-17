// Comando gate: CLI del equipo 6_Filtro_de_Riesgo de Black Factory.
//
//	gate check <dir-tarea> [--hitl "motivo"]... [--json]
//	gate approve <dir-tarea> --by "<persona>" [--resume] [--llave <archivo>]   (solo en una terminal interactiva)
//	gate status <dir-tarea> [--json]
//	gate integrate <dir-tarea> --target <rama> [--test "cmd"]... [--apply] [--json]
//	gate bench --repo <ruta> --vault <ruta> --project <nombre> [--config-ref <ref>] [--max <n>] [--json]
//
// Códigos de salida: 0 vía rápida o HITL aprobado (integrate: lista o
// integrada; bench: informe generado), 5 HITL pendiente de una persona, 6
// integrate requiere acción (conflicto, re-revisión o comprobaciones
// fallidas), 1 error, 2 uso incorrecto. Al reanudar se devuelve el código de bf.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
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
	executable  func() (string, error)
	resume      func(bf, record string) int
	// sign firma msg con el ayudante bf-llave y la llave keyFile (Touch ID).
	sign func(helper, keyFile string, msg []byte) (string, error)
}

func main() {
	info, _ := os.Stdin.Stat()
	os.Exit(run(os.Args[1:], env{in: os.Stdin, out: os.Stdout, errOut: os.Stderr, now: time.Now,
		isTTY:      info != nil && info.Mode()&os.ModeCharDevice != 0,
		executable: os.Executable, resume: resumeBF, sign: signWithKey}))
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
	case "bench":
		return cmdBench(args[1:], e)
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
  approve  Aprobación humana de una ruta HITL (terminal interactiva y Touch ID, o «aprobar» sin llave)
           Con --resume ejecuta bf resume tras aprobar y devuelve su código de salida.
  status     Indica si la rama puede integrarse
  integrate  Fusión de prueba con la rama destino + comprobaciones de la tarea y del proyecto; --apply avanza la rama destino
  bench      Aplica las reglas de hoy a los commits ya integrados (trailer Work-Item) y da la ruta de cada uno; no escribe nada

Códigos de salida: 0 vía rápida o HITL aprobado (integrate: lista o integrada; bench: informe generado), 5 HITL pendiente,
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

// BCSX-R14: Aprobación humana presencial
func cmdApprove(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"by": true, "llave": true})
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	by := fs.String("by", "", "persona que aprueba")
	resume := fs.Bool("resume", false, "reanudar con bf tras la aprobación")
	keyFile := fs.String("llave", "", "archivo de la llave de bf-llave (por defecto ~/.blackfactory/llave/aprobador.llave)")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || strings.TrimSpace(*by) == "" {
		fmt.Fprintln(e.errOut, `uso: gate approve <dir-tarea> --by "<persona>" [--resume] [--llave <archivo>]`)
		return exitUsage
	}
	if !e.isTTY {
		fmt.Fprintln(e.errOut, "error: gate approve requiere una terminal interactiva: la aprobación la hace una persona, nunca un agente")
		return exitError
	}
	var record, bf string
	if *resume {
		var err error
		record, err = runRecord(pos[0])
		if err == nil {
			bf, err = findBF(e.executable)
		}
		if err != nil {
			if record == "" {
				record = "<registro>"
			}
			fmt.Fprintf(e.errOut, "error: %v. Para continuar manualmente, aprueba sin --resume y ejecuta bf resume %s\n", err, record)
			return exitError
		}
	}
	st, err := riskgate.GetStatus(pos[0])
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	keys, err := riskgate.ApproverKeys(pos[0], st.Result)
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	var signer riskgate.Signer
	if len(keys) > 0 {
		helper, kf, err := llavePaths(e.executable, *keyFile)
		if err != nil {
			fmt.Fprintln(e.errOut, "error:", err)
			return exitError
		}
		signer = func(msg []byte) (string, error) { return e.sign(helper, kf, msg) }
	}
	printResult(e.out, pos[0], st.Result)
	fmt.Fprint(e.out, riskgate.HumanBrief(pos[0]).Render())
	fmt.Fprintf(e.out, "Vas a aprobar la integración de %s (commit %s) como %q.\n", st.Result.Branch, st.Result.Head, *by)
	if *resume {
		fmt.Fprintf(e.out, "Después se reanudará: bf resume %s\n", record)
	}
	if signer != nil {
		// Con llave, Touch ID es la confirmación: sin el dedo no hay firma y
		// cancelar el aviso cancela la aprobación. No se pide «aprobar».
		fmt.Fprintln(e.out, "Pon el dedo en Touch ID para aprobar (cancela el aviso para no aprobar).")
	} else {
		fmt.Fprint(e.out, "Escribe «aprobar» para confirmar: ")
		line, _ := bufio.NewReader(e.in).ReadString('\n')
		if strings.TrimSpace(line) != "aprobar" {
			fmt.Fprintln(e.errOut, "cancelado: no se escribió «aprobar»")
			return exitError
		}
	}
	a, err := riskgate.ApproveSigned(pos[0], *by, st.Result, e.now(), signer)
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if a.Signature != "" {
		fmt.Fprintf(e.out, "aprobado por %s (commit %s), firmado con la llave %s\n", a.By, a.Head, a.KeyID)
	} else {
		fmt.Fprintf(e.out, "aprobado por %s (commit %s)\n", a.By, a.Head)
	}
	if *resume {
		fmt.Fprintf(e.out, "reanudando: %s resume %s\n", bf, record)
		return e.resume(bf, record)
	}
	return exitOK
}

// runRecord devuelve también la ruta conocida en caso de error, para indicar
// cómo reanudar a mano.
func runRecord(task string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(task, "gate", "run_record"))
	if err != nil {
		return "", fmt.Errorf("no se pudo leer gate/run_record: %w", err)
	}
	path := strings.TrimSpace(string(raw))
	if !filepath.IsAbs(path) || !strings.HasSuffix(path, ".json") {
		return path, errors.New("gate/run_record debe contener una ruta absoluta terminada en .json")
	}
	if filepath.Base(filepath.Dir(path)) != "runs" {
		return path, errors.New("el registro de gate/run_record debe estar en un directorio llamado runs")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return path, fmt.Errorf("no se pudo leer el registro: %w", err)
	}
	var rec struct {
		TaskDir string `json:"task_dir"`
		Stage   string `json:"stage"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return path, fmt.Errorf("registro JSON inválido: %w", err)
	}
	abs, err := filepath.Abs(task)
	if err != nil {
		return path, err
	}
	if !filepath.IsAbs(rec.TaskDir) || filepath.Clean(rec.TaskDir) != abs {
		return path, fmt.Errorf("task_dir del registro (%q) no coincide con la tarea %q", rec.TaskDir, abs)
	}
	if rec.Stage != "hitl" {
		return path, fmt.Errorf("stage del registro (%q) debe ser «hitl»", rec.Stage)
	}
	return path, nil
}

func bfExecutableName(goos string) string {
	if goos == "windows" {
		return "bf.exe"
	}
	return "bf"
}

func findBF(executable func() (string, error)) (string, error) {
	gate, err := executable()
	if err != nil {
		return "", fmt.Errorf("no se pudo localizar gate: %w", err)
	}
	gate, err = filepath.EvalSymlinks(gate)
	if err != nil {
		return "", fmt.Errorf("no se pudo resolver la ruta de gate: %w", err)
	}
	bf := filepath.Join(filepath.Dir(gate), "..", "Orchestrator", bfExecutableName(runtime.GOOS))
	if _, err := exec.LookPath(bf); err != nil {
		return "", fmt.Errorf("no se encontró un bf ejecutable en %s: %w", bf, err)
	}
	return bf, nil
}

// BCSX-R18: Firma de la aprobación con la llave de la Mac

// llavePaths localiza el ayudante bf-llave (junto al ejecutable de gate) y el
// archivo de la llave (--llave o ~/.blackfactory/llave/aprobador.llave).
func llavePaths(executable func() (string, error), keyFile string) (string, string, error) {
	gate, err := executable()
	if err == nil {
		gate, err = filepath.EvalSymlinks(gate)
	}
	if err != nil {
		return "", "", fmt.Errorf("no se pudo localizar gate: %w", err)
	}
	helper := filepath.Join(filepath.Dir(gate), "bf-llave")
	if _, err := os.Stat(helper); err != nil {
		return "", "", fmt.Errorf("el repositorio exige firmar con la llave de la Mac y falta %s (compílalo: swiftc -O 6_Filtro_de_Riesgo/llave/main.swift -o 6_Filtro_de_Riesgo/bf-llave)", helper)
	}
	if strings.TrimSpace(keyFile) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", fmt.Errorf("no se pudo localizar la llave: %w", err)
		}
		keyFile = filepath.Join(home, ".blackfactory", "llave", "aprobador.llave")
	}
	return helper, keyFile, nil
}

// signWithKey ejecuta bf-llave firmar con el mensaje por stdin; el aviso de
// Touch ID lo muestra macOS y los errores del ayudante van a la terminal.
func signWithKey(helper, keyFile string, msg []byte) (string, error) {
	cmd := exec.Command(helper, "firmar", keyFile)
	cmd.Stdin = bytes.NewReader(msg)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("bf-llave: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func resumeBF(bf, record string) int {
	cmd := exec.Command(bf, "resume", record)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "error al reanudar: %v. Reintenta con bf resume %s\n", err, record)
		return exitError
	}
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
		case st.SignatureError != "":
			fmt.Fprintf(e.out, "  aprobación sin validez: %s (repite gate approve)\n", st.SignatureError)
		default:
			fmt.Fprintln(e.out, "  pendiente de aprobación humana (gate approve)")
			fmt.Fprint(e.out, riskgate.HumanBrief(pos[0]).Render())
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

// benchMaxDefault es el máximo de commits con trailer Work-Item que recorre
// gate bench si no se indica --max.
const benchMaxDefault = 50

// benchSubjectMax es la longitud máxima (en caracteres) del asunto en la tabla.
const benchSubjectMax = 50

// benchRow es una fila de gate bench: un commit integrado y la ruta que le
// darían hoy las reglas de contenido del filtro.
type benchRow struct {
	Commit     string   `json:"commit"`
	WorkItem   string   `json:"work_item"`
	Subject    string   `json:"subject"`
	Level      string   `json:"level"`
	Route      string   `json:"route"`
	NumReasons int      `json:"num_reasons"`
	NumNotes   int      `json:"num_notes"`
	Reasons    []string `json:"reasons"`
	Notes      []string `json:"notes"`
}

// benchCommit es un commit del historial con trailer Work-Item.
type benchCommit struct {
	hash, short, subject, workItem string
}

func cmdBench(args []string, e env) int {
	flags, pos := splitArgs(args, map[string]bool{"repo": true, "vault": true, "project": true, "config-ref": true, "max": true})
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	repo := fs.String("repo", "", "repositorio del proyecto (se recorre el historial de HEAD)")
	vault := fs.String("vault", "", "bóveda de 0_Brain (zonas de riesgo, wiki/risk_zones.md)")
	project := fs.String("project", "", "proyecto de la bóveda: decide qué zonas aplican")
	configRef := fs.String("config-ref", "HEAD", "ref de la que se leen los niveles de .blackfactory.json")
	maxN := fs.Int("max", benchMaxDefault, "máximo de commits con trailer Work-Item")
	asJSON := fs.Bool("json", false, "salida JSON")
	if err := fs.Parse(flags); err != nil || len(pos) != 0 || *maxN <= 0 ||
		strings.TrimSpace(*repo) == "" || strings.TrimSpace(*vault) == "" || strings.TrimSpace(*project) == "" ||
		strings.TrimSpace(*configRef) == "" || strings.HasPrefix(strings.TrimSpace(*configRef), "-") {
		fmt.Fprintln(e.errOut, "uso: gate bench --repo <ruta> --vault <ruta> --project <nombre> [--config-ref <ref>] [--max <n>] [--json]")
		return exitUsage
	}
	rows, err := runBench(*repo, *vault, *project, *configRef, *maxN)
	if err != nil {
		fmt.Fprintln(e.errOut, "error:", err)
		return exitError
	}
	if *asJSON {
		writeJSON(e.out, rows)
	} else {
		printBench(e.out, rows)
	}
	return exitOK
}

// runBench aplica las reglas de hoy (zonas de la bóveda y niveles de
// .blackfactory.json en configRef) a los commits de HEAD con trailer
// Work-Item, del más reciente al más antiguo, como mucho maxN. Solo lee: no
// escribe en disco ni usa la red.
func runBench(repo, vault, project, configRef string, maxN int) ([]benchRow, error) {
	if _, err := os.Stat(filepath.Join(vault, "wiki", "risk_zones.md")); err != nil {
		return nil, fmt.Errorf("%s no es una bóveda de 0_Brain con wiki/risk_zones.md", vault)
	}
	rz, err := intake.LoadRiskZones(vault)
	if err != nil {
		return nil, err
	}
	// La ref se resuelve antes a un identificador completo: a
	// LoadProjectConfigFromGit nunca llega un valor que git tome por opción.
	cfgCommit, err := resolveCommit(repo, configRef)
	if err != nil {
		return nil, fmt.Errorf("niveles de riesgo: %w", err)
	}
	cfg, err := bfcore.LoadProjectConfigFromGit(repo, cfgCommit)
	if err != nil {
		return nil, fmt.Errorf("niveles de riesgo: .blackfactory.json de %s: %w", configRef, err)
	}
	commits, err := workItemCommits(repo, maxN)
	if err != nil {
		return nil, err
	}
	rows := []benchRow{}
	for _, c := range commits {
		parent, isRoot, err := parentOf(repo, c.hash)
		if err != nil {
			return nil, err
		}
		// parent y c.hash son identificadores validados (isObjectID); «--»
		// cierra además la lista de revisiones.
		names, err := gitOut(repo, "diff", "--name-only", "-z", "--no-renames", parent, c.hash, "--")
		if err != nil {
			return nil, err
		}
		var files []string
		for _, f := range strings.Split(names, "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		sort.Strings(files)
		diff, err := gitOut(repo, "diff", "--no-color", "--no-ext-diff", "--no-renames", parent, c.hash, "--")
		if err != nil {
			return nil, err
		}
		zones := intake.MatchRiskZones(rz, project, files)
		a := reviewers.AssessDiff(diff, files, zones, cfg.Levels)
		p := riskgate.BenchPacket(a, diff, files, zones)
		var guardErr error
		if !isRoot {
			// BCSX-R17: Guardia del núcleo
			guardErr = riskgate.ApplyBenchBCSXGuard(repo, parent, &p)
		}
		route, reasons, notes := riskgate.BenchRoute(p)
		if guardErr != nil {
			if route == riskgate.RouteFast {
				route = riskgate.RouteHITL
			}
			reasons = append(reasons, "registro BCSX inválido en el padre: "+guardErr.Error())
		}
		rows = append(rows, benchRow{
			Commit: c.short, WorkItem: c.workItem, Subject: clipRunes(c.subject, benchSubjectMax),
			Level: a.Level, Route: route, NumReasons: len(reasons), NumNotes: len(notes),
			Reasons: append([]string{}, reasons...), Notes: append([]string{}, notes...),
		})
	}
	return rows, nil
}

// isObjectID indica si s es un identificador de objeto git completo (SHA-1 o
// SHA-256 en hexadecimal). Solo estos valores llegan como argumentos de
// posición a git diff: nunca empiezan por «-» y no se interpretan como opción.
func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// resolveCommit resuelve ref a un identificador de commit completo. Rechaza
// refs vacías o que empiezan por «-», que git tomaría como opciones.
func resolveCommit(repo, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("ref git no válida %q", ref)
	}
	out, err := gitOut(repo, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("ref git no válida %q", ref)
	}
	id := strings.TrimSpace(out)
	if !isObjectID(id) {
		return "", fmt.Errorf("ref git no válida %q: %q no es un commit", ref, id)
	}
	return id, nil
}

// workItemCommits lista los commits de HEAD con trailer Work-Item, del más
// reciente al más antiguo, como mucho maxN. La lista de commits sale de
// git rev-list (solo identificadores, validados uno a uno) y los metadatos se
// leen commit a commit: el texto de un mensaje no puede inventar registros ni
// trailers de otros commits.
func workItemCommits(repo string, maxN int) ([]benchCommit, error) {
	out, err := gitOut(repo, "rev-list", "HEAD")
	if err != nil {
		return nil, err
	}
	var commits []benchCommit
	for _, hash := range strings.Split(out, "\n") {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			continue
		}
		if !isObjectID(hash) {
			return nil, fmt.Errorf("git rev-list devolvió un identificador no válido: %q", hash)
		}
		trailers, err := gitOut(repo, "show", "-s", "--no-color",
			"--format=%(trailers:key="+riskgate.WorkItemTrailer+",valueonly,unfold)", hash, "--")
		if err != nil {
			return nil, err
		}
		wi := ""
		for _, line := range strings.Split(trailers, "\n") {
			if v := sanitizeField(line); v != "" {
				wi = v
				break
			}
		}
		if wi == "" {
			continue
		}
		meta, err := gitOut(repo, "show", "-s", "--no-color", "--format=%h%x00%s", hash, "--")
		if err != nil {
			return nil, err
		}
		short, subject, ok := strings.Cut(meta, "\x00")
		if !ok || !isShortID(short, hash) {
			return nil, fmt.Errorf("metadatos inesperados del commit %s", hash)
		}
		commits = append(commits, benchCommit{hash: hash, short: short, subject: sanitizeField(subject), workItem: wi})
		if len(commits) >= maxN {
			break
		}
	}
	return commits, nil
}

// isShortID indica si short es un prefijo hexadecimal no vacío de hash.
func isShortID(short, hash string) bool {
	return short != "" && strings.HasPrefix(hash, short)
}

// sanitizeField cambia los caracteres de control por espacios y recorta: lo
// que sale del mensaje de un commit no puede partir filas de la tabla ni
// inyectar secuencias de terminal.
func sanitizeField(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

// parentOf devuelve la base del diff e indica si el commit es la raíz.
// En la raíz se usa el árbol vacío para el diff y no hay registro padre.
func parentOf(repo, hash string) (string, bool, error) {
	if !isObjectID(hash) {
		return "", false, fmt.Errorf("commit no válido %q", hash)
	}
	out, err := gitOut(repo, "log", "-1", "--format=%P", hash, "--")
	if err != nil {
		return "", false, err
	}
	if parents := strings.Fields(out); len(parents) > 0 {
		p := parents[0]
		if !isObjectID(p) {
			return "", false, fmt.Errorf("padre no válido de %s: %q", hash, p)
		}
		return p, false, nil
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", "-C", repo, "hash-object", "-t", "tree", "--stdin")
	cmd.Stdin = strings.NewReader("")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("git hash-object (árbol vacío): %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	empty := strings.TrimSpace(stdout.String())
	if !isObjectID(empty) {
		return "", false, fmt.Errorf("árbol vacío no válido: %q", empty)
	}
	return empty, true, nil
}

func gitOut(dir string, args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// clipRunes recorta s a n caracteres y cambia tabuladores y saltos por espacios.
func clipRunes(s string, n int) string {
	s = strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s)
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func printBench(w io.Writer, rows []benchRow) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "COMMIT\tWORK-ITEM\tASUNTO\tNIVEL\tRUTA\tMOTIVOS\tNOTAS")
	totals := map[string]int{}
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\n", r.Commit, r.WorkItem, r.Subject, r.Level, r.Route, r.NumReasons, r.NumNotes)
		totals[r.Route]++
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "Total por ruta (%d commits): %s %d · %s %d · %s %d\n", len(rows),
		riskgate.RouteFast, totals[riskgate.RouteFast], riskgate.RouteHITL, totals[riskgate.RouteHITL],
		riskgate.RouteBlocked, totals[riskgate.RouteBlocked])
}
