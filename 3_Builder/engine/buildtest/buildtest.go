// Package buildtest monta, para los tests de otros equipos, una tarea real
// construida por 3_Builder: bóveda de 0_Brain, FTD que pasa su gate, worktree
// en rama nueva, anillo de gengis y evidencia en el documento. No es parte de
// la tubería: solo lo usan los tests.
package buildtest

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	builder "blackfactory/builder"
	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

// Now es la hora fija de las tareas de prueba.
var Now = time.Date(2026, 11, 26, 17, 0, 0, 0, time.UTC)

// Options describe la tarea de prueba.
type Options struct {
	Files     map[string]string // lo que escribe el chunk de la tarea (dentro de Covers)
	Covers    []string          // affected_paths del WorkItem → covers_paths del FTD
	InitFiles map[string]string // archivos iniciales sembrados antes del commit base (p. ej. .blackfactory.json)
}

// Build es una tarea de prueba. Step avanza un chunk; Finish termina y
// registra la evidencia.
type Build struct {
	Repo, Vault, Doc, TaskDir, Worktree string
	opts                                Options
	root                                string
	next                                int
	chunks                              int
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func schemasDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "0_Brain", "schemas")
}

func replaceSection(t *testing.T, path, heading, content string) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	s := string(raw)
	i := strings.Index(s, heading+"\n")
	if i < 0 {
		t.Fatalf("no está %s en %s", heading, path)
	}
	end := len(s)
	if j := strings.Index(s[i+len(heading):], "\n## "); j >= 0 {
		end = i + len(heading) + j + 1
	}
	os.WriteFile(path, []byte(s[:i]+heading+"\n\n"+content+"\n\n"+s[end:]), 0o644)
}

// New crea la tarea lista para el anillo (plan aprobado), sin construir.
func New(t *testing.T, o Options) *Build {
	t.Helper()
	b := &Build{opts: o}
	base := t.TempDir()
	b.Vault = filepath.Join(base, "vault")
	if err := bfcore.InitVault(b.Vault, schemasDir()); err != nil {
		t.Fatal(err)
	}
	b.Repo = filepath.Join(base, "app")
	os.MkdirAll(b.Repo, 0o755)
	os.WriteFile(filepath.Join(b.Repo, "README.md"), []byte("app\n"), 0o644)
	for rel, content := range o.InitFiles {
		dst := filepath.Join(b.Repo, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		os.WriteFile(dst, []byte(content), 0o644)
	}
	seedDir := func(relDir string) {
		relDir = strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), "\\", "/"), "/")
		if relDir == "" || relDir == "." {
			return
		}
		dir := filepath.Join(b.Repo, filepath.FromSlash(relDir))
		os.MkdirAll(dir, 0o755)
		keep := filepath.Join(dir, ".gitkeep")
		if _, err := os.Stat(keep); os.IsNotExist(err) {
			os.WriteFile(keep, []byte(""), 0o644)
		}
	}
	for _, c := range o.Covers {
		norm := strings.ReplaceAll(strings.TrimSpace(c), "\\", "/")
		if strings.HasSuffix(norm, "/") {
			seedDir(norm)
		}
	}
	for rel := range o.Files {
		norm := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
		if idx := strings.LastIndexByte(norm, '/'); idx > 0 {
			parent := norm[:idx]
			if strings.Contains(parent, "/") {
				seedDir(parent)
			}
		}
	}
	git(t, b.Repo, "init", "-q")
	git(t, b.Repo, "config", "user.email", "t@t")
	git(t, b.Repo, "config", "user.name", "t")
	git(t, b.Repo, "config", "commit.gpgsign", "false")
	git(t, b.Repo, "add", "-A")
	git(t, b.Repo, "commit", "-qm", "init")

	wi, err := intake.New(intake.NewOptions{Dir: filepath.Join(base, "wi"), Title: "Cambio de prueba", Request: "Aplica el cambio", Source: "cli", Now: Now})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(wi)
	s, _ := intake.SetFrontmatter(string(raw), []string{"authorizes_change", "scope_size", "decisions_interdependent", "affected_paths"},
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": intake.InlineList(o.Covers)})
	os.WriteFile(wi, []byte(s), 0o644)
	w, _ := intake.Load(wi)
	dec := intake.Classify(w)
	s, _ = intake.SetFrontmatter(w.Raw, []string{"status", "lane", "lane_reason", "triaged_at"}, map[string]string{
		"status": "triaged", "lane": dec.Lane, "lane_reason": intake.Quote(dec.Reason), "triaged_at": `"t"`})
	os.WriteFile(wi, []byte(s), 0o644)

	b.Doc, err = specwriter.New(specwriter.NewOptions{WorkItemPath: wi, Vault: b.Vault, Project: "app", Author: "Ana", Branch: "feat/x", Now: Now})
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, b.Doc, "## Intent", "Aplicar el cambio de prueba.")
	replaceSection(t, b.Doc, "## Scope", "Dentro: los archivos del cambio. Fuera: todo lo demás.")
	replaceSection(t, b.Doc, "## Checklist", "- [ ] Aplicar el cambio — los archivos están en el repo")
	replaceSection(t, b.Doc, "## Next", "Construir con gengis.")
	if r, _ := specwriter.Gate(b.Doc, false); !r.OK {
		t.Fatalf("el FTD de prueba no pasa el gate: %+v", r.Issues)
	}

	tasks := filepath.Join(base, "gengis", "gengis_task")
	b.root = filepath.Dir(tasks)
	res, err := builder.Task(builder.TaskOptions{DocPath: b.Doc, Repo: b.Repo, TasksRoot: tasks, WorktreeRoot: filepath.Join(base, "wt"), Now: Now})
	if err != nil {
		t.Fatal(err)
	}
	b.TaskDir, b.Worktree, b.chunks = res.TaskDir, res.Worktree, res.Chunks

	var names []string
	for p := range o.Files {
		names = append(names, p)
	}
	sort.Strings(names)
	verify := "git ls-files --error-unmatch " + strings.Join(names, " ")
	files, _ := filepath.Glob(filepath.Join(b.TaskDir, "chunks", "*.md"))
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		s := strings.Replace(string(raw), "`<COMANDO_VERIFICACION>`", "`"+verify+"`", 1)
		// Sin la entrega los archivos no existen: la verificación falla (rojo).
		s = strings.Replace(s, "`<COMANDO_ROJO>`", "`"+verify+"`", 1)
		s = strings.Replace(s, "<PRUEBA_DE_FALLO>", "sin los archivos, git ls-files sale con código distinto de 0", 1)
		os.WriteFile(f, []byte(s), 0o644)
	}
	if issues := builder.Ready(b.TaskDir); len(issues) > 0 {
		t.Fatalf("la tarea de prueba no está lista: %v", issues)
	}
	if err := ring.PlanTask(context.Background(), b.cfg("s\nok\n")); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *Build) cfg(in string) ring.CLIConfig {
	var out bytes.Buffer
	return ring.CLIConfig{GengisRoot: b.root, TaskDir: b.TaskDir, Now: func() time.Time { return Now }, In: strings.NewReader(in), Out: &out}
}

// Step cierra el siguiente chunk (el primero escribe Files) con check y GO_NEXT.
func (b *Build) Step(t *testing.T) {
	t.Helper()
	if b.next >= b.chunks {
		t.Fatal("no quedan chunks")
	}
	if b.next == 0 {
		for p, c := range b.opts.Files {
			os.MkdirAll(filepath.Dir(filepath.Join(b.Worktree, p)), 0o755)
			os.WriteFile(filepath.Join(b.Worktree, p), []byte(c), 0o644)
		}
	}
	ctx := context.Background()
	if err := ring.CheckChunk(ctx, b.cfg("")); err != nil {
		t.Fatalf("gengis check: %v", err)
	}
	if err := ring.DecideChunk(ctx, b.cfg("GO_NEXT\nverificado\n"), ring.DecideOptions{}); err != nil {
		t.Fatalf("gengis decide: %v", err)
	}
	b.next++
}

// Finish cierra los chunks que queden y registra la evidencia en el documento.
func (b *Build) Finish(t *testing.T) {
	t.Helper()
	for b.next < b.chunks {
		b.Step(t)
	}
	if _, err := builder.Evidence(b.TaskDir); err != nil {
		t.Fatal(err)
	}
}

// Built crea y construye una tarea completa con evidencia.
func Built(t *testing.T, o Options) *Build {
	t.Helper()
	b := New(t, o)
	b.Finish(t)
	return b
}

// CloseActive aplica edit en el worktree y cierra el chunk activo del anillo
// (check + GO_NEXT), sea cual sea: sirve para chunks añadidos después (REWORK).
func (b *Build) CloseActive(t *testing.T, edit func(worktree string)) {
	t.Helper()
	if edit != nil {
		edit(b.Worktree)
	}
	ctx := context.Background()
	if err := ring.CheckChunk(ctx, b.cfg("")); err != nil {
		t.Fatalf("gengis check: %v", err)
	}
	if err := ring.DecideChunk(ctx, b.cfg("GO_NEXT\nverificado\n"), ring.DecideOptions{}); err != nil {
		t.Fatalf("gengis decide: %v", err)
	}
}
