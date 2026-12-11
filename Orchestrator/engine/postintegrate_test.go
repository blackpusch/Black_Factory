package orchestrator

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPostIntegrationDefects(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	git := func(at time.Time, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(day int, file, msg string, extra ...string) {
		t.Helper()
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		p := filepath.Join(repo, file)
		os.MkdirAll(filepath.Dir(p), 0o755)
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.WriteString(msg + "\n")
		f.Close()
		git(at, "add", "-A")
		git(at, append([]string{"commit", "-q", "-m", msg}, extra...)...)
	}
	git(base, "init", "-q", "-b", "main")
	commit(0, "README.md", "init")
	commit(1, "src/a.go", "Tarea A", "--trailer", "Work-Item: WI-A")                                                             // con trailer
	commit(2, "src/b.go", "Tarea legada\n\nIntegrado por Black Factory desde bf/x (commit revisado 1234).\nTarea: tarea-legada") // sin trailer
	commit(3, "src/a.go", "fix(a): corrige A")                                                                                   // defecto de A (2 días)
	commit(4, "src/c.go", "fix: otro archivo")                                                                                   // no toca A ni B
	commit(5, "src/a.go", "feat: nueva función en a")                                                                            // no es fix
	commit(6, "src/b.go", `Revert "algo de b"`)                                                                                  // defecto de la legada
	commit(30, "src/a.go", "hotfix: fuera de ventana")                                                                           // > 14 días después de A
	commit(31, "src/d.go", "Tarea D reciente", "--trailer", "Work-Item: WI-D")                                                   // ventana abierta

	now := base.Add(35 * 24 * time.Hour)
	rep := PostIntegrationDefects([]string{repo}, 14, now)
	if len(rep.Errors) != 0 || len(rep.Tasks) != 3 {
		t.Fatalf("esperaba 3 tareas sin errores: %+v", rep)
	}
	byID := map[string]IntegratedTask{}
	for _, tk := range rep.Tasks {
		byID[tk.WorkItem] = tk
	}
	a, legacy, d := byID["WI-A"], byID["tarea:tarea-legada"], byID["WI-D"]
	if len(a.Defects) != 1 || a.Legacy || a.WindowOpen || len(a.Files) != 1 || a.Files[0] != "src/a.go" {
		t.Fatalf("WI-A: %+v", a)
	}
	if !legacy.Legacy || len(legacy.Defects) != 1 || legacy.WindowOpen {
		t.Fatalf("legada: %+v", legacy)
	}
	if !d.WindowOpen || len(d.Defects) != 0 {
		t.Fatalf("WI-D: %+v", d)
	}
	if rep.Closed != 2 || rep.Defective != 2 || rep.OpenWindows != 1 {
		t.Fatalf("totales: closed=%d defective=%d open=%d", rep.Closed, rep.Defective, rep.OpenWindows)
	}
	// Un repo inexistente se informa sin abortar.
	if bad := PostIntegrationDefects([]string{filepath.Join(repo, "no-existe")}, 0, now); len(bad.Errors) != 1 || bad.WindowDays != DefaultDefectWindowDays {
		t.Fatalf("repo inexistente: %+v", bad)
	}
}
