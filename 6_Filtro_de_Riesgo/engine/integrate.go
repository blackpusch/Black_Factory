package riskgate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	builder "blackfactory/builder"
)

// Integration es el resultado de gate integrate (gate/integration.json).
type Integration struct {
	Target         string                `json:"target"`
	TargetCommit   string                `json:"target_commit"`
	ReviewedHead   string                `json:"reviewed_head"`
	MergeBase      string                `json:"merge_base"`
	MergeCommit    string                `json:"merge_commit,omitempty"`
	WorkItem       string                `json:"work_item,omitempty"` // valor del trailer Work-Item del commit integrado
	AlreadyMerged  bool                  `json:"already_merged"`
	TargetAdvanced bool                  `json:"target_advanced"` // la rama destino avanzó desde que partió la rama
	TargetFiles    []string              `json:"target_files,omitempty"`
	Overlap        []string              `json:"overlap,omitempty"` // archivos revisados que la sincronización modifica
	Conflict       string                `json:"conflict,omitempty"`
	Checks         []builder.CheckResult `json:"checks,omitempty"`
	ChecksPassed   bool                  `json:"checks_passed"`
	Ready          bool                  `json:"ready"` // sin conflicto, sin re-revisión y comprobaciones en 0
	Applied        bool                  `json:"applied"`
	Actions        []string              `json:"actions,omitempty"` // qué hay que repetir o resolver
	At             string                `json:"at"`
}

// IntegrateOptions configura gate integrate.
type IntegrateOptions struct {
	Target string   // rama destino (p. ej. main)
	Tests  []string // pruebas del proyecto, ejecutadas sobre el resultado de la fusión
	Apply  bool     // si todo pasa, avanzar la rama destino al commit de integración
	// KeepHistory fusiona con --no-ff y conserva los commits de la tarea (uno por
	// intento de cada chunk). Por defecto se integra un solo commit (squash).
	KeepHistory bool
	Now         time.Time
}

// ErrNotCleared indica que el filtro no permite integrar todavía.
var ErrNotCleared = errors.New("el filtro no permite integrar: gate status no está despejado (HITL pendiente de aprobación humana)")

func gitC(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && stderr.Len() > 0 {
		err = &gitError{err: err, stderr: strings.TrimSpace(stderr.String())}
	}
	// runInCleanWorktree usa el primer valor para informar del fallo de worktree add.
	if err != nil && len(args) >= 2 && args[0] == "worktree" && args[1] == "add" {
		return err.Error(), err
	}
	return strings.TrimSpace(string(out)), err
}

// gitError conserva el stderr de git aparte del error del proceso, para que
// quien lo necesite (el texto de un conflicto) lo use sin «exit status N».
type gitError struct {
	err    error
	stderr string
}

func (e *gitError) Error() string { return e.err.Error() + ": " + e.stderr }
func (e *gitError) Unwrap() error { return e.err }

// gitStderr devuelve el stderr de git que lleva err, o "" si no lo lleva.
func gitStderr(err error) string {
	var ge *gitError
	if errors.As(err, &ge) {
		return ge.stderr
	}
	return ""
}

func gitFiles(dir string, args ...string) ([]string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

// Integrate sincroniza el commit revisado con la rama destino en un worktree
// temporal, ejecuta las comprobaciones de la tarea y las pruebas del proyecto
// sobre el resultado de la fusión y, con Apply, avanza la rama destino solo si
// todo pasa. El worktree revisado no se modifica.
func Integrate(taskDir string, o IntegrateOptions) (Integration, error) {
	if strings.TrimSpace(o.Target) == "" {
		return Integration{}, errors.New("falta la rama destino (--target)")
	}
	st, err := GetStatus(taskDir)
	if err != nil {
		return Integration{}, err
	}
	if !st.Cleared {
		return Integration{}, ErrNotCleared
	}
	var man builder.Manifest
	if err := readJSON(filepath.Join(taskDir, "build.json"), &man); err != nil {
		return Integration{}, fmt.Errorf("build.json ilegible: %w", err)
	}
	if s, err := gitC(man.Worktree, "status", "--porcelain"); err != nil || s != "" {
		return Integration{}, errors.New("el worktree de la tarea tiene cambios sin commitear: lo revisado debe estar commiteado para integrarse")
	}
	// Todo commit integrado lleva el trailer Work-Item: sin él no se integra.
	wi, err := WorkItemOf(man.Doc)
	if err != nil {
		return Integration{}, err
	}
	in := Integration{Target: o.Target, ReviewedHead: st.Result.Head, WorkItem: wi, At: o.Now.Format(time.RFC3339)}
	// Todo error a partir de aquí deja un informe que lo dice (nunca uno anterior).
	fail := func(err error) (Integration, error) {
		in.Ready = false
		in.Actions = append(in.Actions, "error: "+err.Error())
		save(taskDir, in)
		return in, err
	}
	gitC(man.Repo, "worktree", "prune") // restos de integraciones interrumpidas
	if in.TargetCommit, err = gitC(man.Repo, "rev-parse", "--verify", "refs/heads/"+o.Target+"^{commit}"); err != nil {
		return fail(fmt.Errorf("la rama destino %q no existe en %s", o.Target, man.Repo))
	}
	if in.MergeBase, err = gitC(man.Repo, "merge-base", in.ReviewedHead, in.TargetCommit); err != nil {
		return fail(fmt.Errorf("sin historia común entre la rama revisada y %s: %w", o.Target, err))
	}
	if in.MergeBase == in.ReviewedHead || squashedBefore(taskDir, man.Repo, in) {
		in.AlreadyMerged, in.Ready = true, true
		in.Actions = []string{"la rama revisada ya está integrada en " + o.Target + ": no hay nada que hacer"}
		return in, save(taskDir, in)
	}
	in.TargetAdvanced = in.MergeBase != in.TargetCommit
	branchFiles, err := gitFiles(man.Repo, "diff", "--name-only", "-z", "--no-renames", in.MergeBase, in.ReviewedHead)
	if err != nil {
		return fail(err)
	}
	if in.TargetAdvanced {
		if in.TargetFiles, err = gitFiles(man.Repo, "diff", "--name-only", "-z", "--no-renames", in.MergeBase, in.TargetCommit); err != nil {
			return fail(err)
		}
		mine := map[string]bool{}
		for _, f := range branchFiles {
			mine[f] = true
		}
		for _, f := range in.TargetFiles {
			if mine[f] {
				in.Overlap = append(in.Overlap, f)
			}
		}
	}

	// Fusión de prueba en un worktree temporal, desde la rama destino.
	tmp, err := os.MkdirTemp("", "bf-integrate-")
	if err != nil {
		return fail(err)
	}
	os.Remove(tmp) // git worktree add crea el directorio
	if _, err := gitC(man.Repo, "worktree", "add", "-q", "--detach", tmp, in.TargetCommit); err != nil {
		return fail(fmt.Errorf("no se pudo crear el worktree de integración: %w", err))
	}
	cleanup := func() {
		gitC(man.Repo, "worktree", "remove", "--force", tmp)
		os.RemoveAll(tmp)
	}
	defer cleanup()
	// Una interrupción (Ctrl+C) durante pruebas largas no deja el worktree temporal.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	defer func() { signal.Stop(sig); close(done) }()
	go func() {
		select {
		case <-sig:
			cleanup()
			os.Exit(130)
		case <-done:
		}
	}()
	msg := integrationMessage(man, filepath.Base(filepath.Clean(taskDir)), in.ReviewedHead, o.Target)
	// La fusión no crea el commit: lo crea siempre git commit --trailer, para
	// que el trailer Work-Item lo escriba git de forma nativa.
	mergeArgs := []string{"merge", "--squash", in.ReviewedHead}
	if o.KeepHistory {
		mergeArgs = []string{"merge", "--no-ff", "--no-commit", in.ReviewedHead}
	}
	if out, err := gitC(tmp, mergeArgs...); err != nil {
		gitC(tmp, "merge", "--abort")
		gitC(tmp, "reset", "-q", "--merge") // un squash a medias no deja merge que abortar
		// Git enumera los conflictos por stdout y el motivo por stderr; el
		// código de salida del proceso no aporta nada a la persona.
		in.Conflict = strings.TrimSpace(out + "\n" + gitStderr(err))
		in.Actions = append(in.Actions, fmt.Sprintf("conflicto al fusionar con %s: una persona debe resolverlo en la rama de la tarea (merge de %s en el worktree), y repetir build reverify, review packet, el panel, cycle decide y gate check", o.Target, o.Target))
		return in, save(taskDir, in)
	}
	// --allow-empty (squash): si el destino ya tiene el mismo contenido, el flujo
	// sigue igual que con --no-ff (comprobaciones y re-revisión por solapamiento).
	// Con --keep-history y el revisado ya contenido no hay MERGE_HEAD ni commit.
	commitArgs := []string{"commit", "-q", "--allow-empty", "-m", msg, "--trailer", WorkItemTrailer + ": " + wi}
	if _, mergeErr := gitC(tmp, "rev-parse", "-q", "--verify", "MERGE_HEAD"); !o.KeepHistory || mergeErr == nil {
		if _, err := gitC(tmp, commitArgs...); err != nil {
			return fail(fmt.Errorf("no se pudo crear el commit de integración: %w", err))
		}
	}
	if in.MergeCommit, err = gitC(tmp, "rev-parse", "HEAD"); err != nil {
		return fail(err)
	}
	slug := filepath.Base(filepath.Clean(taskDir))
	if _, err := gitC(man.Repo, "update-ref", "refs/blackfactory/integration/"+slug, in.MergeCommit); err != nil {
		return fail(fmt.Errorf("no se pudo guardar el commit de integración: %w", err))
	}

	chunkChecks, err := builder.VerifyCommands(taskDir)
	if err != nil {
		return fail(err)
	}
	// Las pruebas del proyecto van primero: el worktree de la fusión es nuevo y
	// suelen ser ellas las que preparan el entorno (npm ci, go mod download…)
	// que necesitan las comprobaciones de los chunks. Todas deben pasar igual.
	var checks []builder.CheckResult
	projectTests := 0
	for _, t := range o.Tests {
		if t = strings.TrimSpace(t); t != "" {
			checks = append(checks, builder.CheckResult{Chunk: "proyecto", Command: t})
			projectTests++
		}
	}
	checks = append(checks, chunkChecks...)
	if in.Checks, _, err = builder.RunChecks(tmp, checks); err != nil {
		return fail(err)
	}
	// Lo que falla se diagnostica repitiéndolo en copias LIMPIAS (no en este
	// worktree, cuyo estado heredaría una segunda ejecución): del cambio y de la
	// base. La salida original se conserva; nada de esto permite integrar.
	if err := diagnoseFailures(man.Repo, in.MergeCommit, in.TargetCommit, in.Checks); err != nil {
		return fail(err)
	}
	in.ChecksPassed = true
	for _, c := range in.Checks {
		if c.ExitCode != 0 {
			in.ChecksPassed = false
			in.Actions = append(in.Actions, failureAction(c, o.Target))
		}
	}
	if len(in.Overlap) > 0 {
		in.Actions = append(in.Actions, fmt.Sprintf("la sincronización con %s modifica contenido revisado (%s): fusiona %s en la rama de la tarea, ejecuta build reverify y repite review packet, el panel (al menos sobre esos archivos), cycle decide y gate check", o.Target, strings.Join(in.Overlap, ", "), o.Target))
	}
	if projectTests == 0 {
		in.Actions = append(in.Actions, "falta al menos una prueba del proyecto (--test): las comprobaciones de esta tarea no cubren lo que ya integraron otras")
	}
	in.Ready = in.ChecksPassed && len(in.Overlap) == 0 && projectTests > 0
	if in.Ready && o.Apply {
		// La autorización se vuelve a comprobar justo antes de avanzar: un
		// --hitl, un cambio de código o de decisión durante las pruebas lo impide.
		st2, err := GetStatus(taskDir)
		if err != nil {
			return fail(fmt.Errorf("el filtro ya no es válido: %w", err))
		}
		if !st2.Cleared || !SameResult(st.Result, st2.Result) {
			return fail(errors.New("el filtro cambió durante la integración (motivos, ruta o código): no se avanza; vuelve a ejecutar gate integrate"))
		}
		if err := advance(man.Repo, o.Target, in.TargetCommit, in.MergeCommit); err != nil {
			return fail(err)
		}
		in.Applied = true
		// El documento de la tarea se cierra con la evidencia de la integración.
		// La integración ya está hecha: si esto falla, se avisa sin deshacerla.
		var project []builder.CheckResult
		for _, c := range in.Checks {
			if c.Chunk == "proyecto" {
				project = append(project, c)
			}
		}
		if err := builder.RecordIntegration(taskDir, o.Target, in.MergeCommit, project, o.Now); err != nil {
			in.Actions = append(in.Actions, "aviso: la integración se aplicó, pero no se pudo cerrar el documento de la tarea: "+err.Error())
		}
	}
	return in, save(taskDir, in)
}

// squashedBefore: una integración anterior de este mismo commit revisado ya se
// aplicó y su commit de integración está en la rama destino. Con squash, el
// commit revisado no es ancestro del destino y la comprobación por ancestros no basta.
func squashedBefore(taskDir, repo string, in Integration) bool {
	var prev Integration
	if readJSON(filepath.Join(taskDir, "gate", "integration.json"), &prev) != nil {
		return false
	}
	if !prev.Applied || prev.MergeCommit == "" || prev.ReviewedHead != in.ReviewedHead || prev.Target != in.Target {
		return false
	}
	_, err := gitC(repo, "merge-base", "--is-ancestor", prev.MergeCommit, in.TargetCommit)
	return err == nil
}

// integrationMessage es el mensaje del commit de integración: el título del
// documento (FTD o spec) y de dónde sale, para que el historial se lea solo.
func integrationMessage(man builder.Manifest, task, reviewed, target string) string {
	title := ""
	if raw, err := os.ReadFile(man.Doc); err == nil {
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, "# ") {
				title = strings.TrimSpace(strings.TrimPrefix(l, "# "))
				break
			}
		}
	}
	if title == "" {
		title = "Integra " + man.Branch + " en " + target
	}
	short := reviewed
	if len(short) > 12 {
		short = short[:12]
	}
	// El trailer Work-Item no va aquí: lo añade git commit --trailer.
	return fmt.Sprintf("%s\n\nIntegrado por Black Factory desde %s (commit revisado %s).\nTarea: %s\n", title, man.Branch, short, task)
}

// WorkItemTrailer es la clave del trailer git que liga un commit integrado con
// su WorkItem: git log --format='%(trailers:key=Work-Item,valueonly)'.
const WorkItemTrailer = "Work-Item"

var reWorkItemID = regexp.MustCompile(`^WI-[0-9A-Za-z][0-9A-Za-z_-]*$`)

// WorkItemOf lee el campo work_item del frontmatter del documento de la tarea
// (FTD, spec o plan: los tres lo escriben al crearse) y exige un id WI-… válido.
func WorkItemOf(doc string) (string, error) {
	raw, err := os.ReadFile(doc)
	if err != nil {
		return "", fmt.Errorf("no se pudo leer el documento de la tarea para el trailer %s: %w", WorkItemTrailer, err)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", fmt.Errorf("%s: sin frontmatter; no se puede poner el trailer %s", doc, WorkItemTrailer)
	}
	for _, l := range lines[1:] {
		t := strings.TrimSpace(l)
		if t == "---" || t == "..." {
			break
		}
		if v, ok := strings.CutPrefix(t, "work_item:"); ok {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if !reWorkItemID.MatchString(v) {
				return "", fmt.Errorf("%s: work_item %q no es un id WI-… válido para el trailer %s", doc, v, WorkItemTrailer)
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("%s: el frontmatter no declara work_item; todo commit integrado debe llevar el trailer %s", doc, WorkItemTrailer)
}

// advance mueve la rama destino de old a next solo si sigue en old. Si la
// rama está activa en algún worktree, exige que esté limpio y avanza con
// merge --ff-only para que sus archivos no queden desincronizados.
func advance(repo, target, old, next string) error {
	list, err := gitC(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	wt := ""
	cur := ""
	for _, l := range strings.Split(list, "\n") {
		switch {
		case strings.HasPrefix(l, "worktree "):
			cur = strings.TrimPrefix(l, "worktree ")
		case l == "branch refs/heads/"+target:
			wt = cur
		}
	}
	if wt == "" {
		if _, err := gitC(repo, "update-ref", "refs/heads/"+target, next, old); err != nil {
			return fmt.Errorf("%s cambió durante la integración (o no se pudo actualizar): %w; repite gate integrate", target, err)
		}
		return nil
	}
	if s, err := gitC(wt, "status", "--porcelain"); err != nil || s != "" {
		return fmt.Errorf("%s está activa en %s con cambios sin commitear: no se avanza", target, wt)
	}
	if h, _ := gitC(wt, "rev-parse", "HEAD"); h != old {
		return fmt.Errorf("%s cambió durante la integración: repite gate integrate", target)
	}
	if _, err := gitC(wt, "merge", "--ff-only", "-q", next); err != nil {
		return fmt.Errorf("no se pudo avanzar %s: %w", target, err)
	}
	return nil
}

func save(taskDir string, in Integration) error {
	dir := filepath.Join(taskDir, "gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "integration.md"), []byte(renderIntegration(in)), 0o644); err != nil {
		return err
	}
	js, _ := json.MarshalIndent(in, "", "  ")
	return os.WriteFile(filepath.Join(dir, "integration.json"), append(js, '\n'), 0o644)
}

func renderIntegration(in Integration) string {
	var b strings.Builder
	state := "lista para integrarse"
	switch {
	case in.Applied:
		state = "integrada"
	case in.AlreadyMerged:
		state = "ya integrada"
	case !in.Ready:
		state = "requiere acción"
	}
	fmt.Fprintf(&b, "# Integración en %s: %s\n\n", in.Target, state)
	fmt.Fprintf(&b, "- Commit revisado: `%s`\n- %s: `%s` (base común `%s`)\n", in.ReviewedHead, in.Target, in.TargetCommit, in.MergeBase)
	if in.MergeCommit != "" {
		fmt.Fprintf(&b, "- Commit de integración: `%s`\n", in.MergeCommit)
	}
	if in.TargetAdvanced {
		fmt.Fprintf(&b, "- %s avanzó desde que partió la rama: %d archivo(s) cambiados allí\n", in.Target, len(in.TargetFiles))
	}
	if len(in.Overlap) > 0 {
		fmt.Fprintf(&b, "- Contenido revisado modificado por la sincronización: %s\n", strings.Join(in.Overlap, ", "))
	}
	if len(in.Checks) > 0 {
		b.WriteString("\n## Comprobaciones sobre el resultado de la fusión\n\n")
		for _, c := range in.Checks {
			suffix := ""
			if c.Diagnosis != "" {
				suffix = " (" + diagnosisLabel[c.Diagnosis] + ")"
			}
			if c.Reused {
				suffix += " (reutilizado)"
			}
			fmt.Fprintf(&b, "- %s: `%s` → %d%s\n", c.Chunk, c.Command, c.ExitCode, suffix)
			if c.DiagnosisNote != "" {
				fmt.Fprintf(&b, "  - %s\n", strings.ReplaceAll(c.DiagnosisNote, "`", "'"))
			}
			for _, f := range c.Failures {
				fmt.Fprintf(&b, "  - fallo: `%s`\n", strings.ReplaceAll(f, "`", "'"))
			}
		}
	}
	if len(in.Actions) > 0 {
		b.WriteString("\n## Qué hay que hacer\n\n")
		for _, a := range in.Actions {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}
	return b.String()
}
