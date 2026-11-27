package approver

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	builder "blackfactory/builder"
	reviewers "blackfactory/reviewers"
)

var now = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fixture: repo + worktree con un commit del build que toca `files`, carpeta
// de tarea con build.json y bóveda mínima. Devuelve tarea, worktree y bóveda.
func fixture(t *testing.T, files map[string]string) (task, wt, vault string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("app\n"), 0o644)
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "init")
	wt = filepath.Join(base, "wt")
	runGit(t, repo, "worktree", "add", "-q", "-b", "bf/x", wt)
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(wt, p)), 0o755)
		os.WriteFile(filepath.Join(wt, p), []byte(c), 0o644)
	}
	if len(files) > 0 {
		runGit(t, wt, "add", "-A")
		runGit(t, wt, "commit", "-qm", "build")
	}
	task = filepath.Join(base, "task")
	os.MkdirAll(task, 0o755)
	bc, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	js, _ := json.Marshal(builder.Manifest{Doc: "/v/x.md", DocType: "ftd", Repo: repo, Worktree: wt, Branch: "bf/x", BaseCommit: strings.TrimSpace(string(bc))})
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)
	vault = filepath.Join(base, "vault")
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), []byte("| ID | P | Rutas | Nivel |\n"), 0o644)
	return task, wt, vault
}

// panel genera el paquete y entrega un informe por revisor (rol → contenido).
func panel(t *testing.T, task, vault string, reports map[string]string) {
	t.Helper()
	if _, err := reviewers.Packet(task, vault, now); err != nil {
		t.Fatal(err)
	}
	for role, content := range reports {
		p := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(p, []byte(content), 0o644)
		if _, err := reviewers.Submit(task, role, p, now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
}

func TestConsolidateMergesDuplicates(t *testing.T) {
	reps := []reviewers.Report{
		{Reviewer: "security", Findings: []reviewers.Finding{
			{Severity: "P2", File: "a.go", Line: 3, Summary: "s1", Scenario: "e1"},
			{Severity: "P3", File: "b.go", Line: 1, Summary: "menor", Scenario: "x"},
		}},
		{Reviewer: "quality", Findings: []reviewers.Finding{
			{Severity: "P0", File: "a.go", Line: 3, Summary: "s2", Scenario: "e2"},
			{Severity: "P1", File: "a.go", Line: 9, Summary: "s3", Scenario: "e3"},
		}},
	}
	b, n := Consolidate(reps)
	if len(b) != 2 || b[0].File != "a.go" || b[0].Line != 3 || b[0].Severity != "P0" || strings.Join(b[0].Reviewers, ",") != "quality,security" || len(b[0].Details) != 2 {
		t.Fatalf("bloqueantes: %+v", b)
	}
	if b[1].Line != 9 || len(n) != 1 || n[0].File != "b.go" {
		t.Fatalf("orden o notas: %+v %+v", b, n)
	}
}

func TestDecideCycleFlow(t *testing.T) {
	task, wt, vault := fixture(t, map[string]string{"src/auth/login.go": "package auth\n"})
	if _, err := Decide(task, 2, now); err == nil {
		t.Fatal("sin paquete no se puede decidir")
	}
	if _, err := reviewers.Packet(task, vault, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Decide(task, 2, now); err == nil || !strings.Contains(err.Error(), "incompleto") {
		t.Fatalf("panel incompleto: %v", err)
	}

	// Ciclo 1: un P1 → REWORK.
	panel(t, task, vault, map[string]string{
		"security": "- [P1] src/auth/login.go:1 — no valida — un login vacío entra",
		"quality":  "- [P3] src/auth/login.go:1 -- nombre -- confuso",
	})
	d, err := Decide(task, 2, now)
	if err != nil || d.Verdict != VerdictRework || d.Cycle != 1 || len(d.Blocking) != 1 || d.Blocking[0].Severity != "P1" {
		t.Fatalf("ciclo 1: %+v %v", d, err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "cycle", "cycle-01.md"))
	if !strings.Contains(string(md), "- [ ] [P1] src/auth/login.go:1") || !strings.Contains(string(md), "3_Builder") {
		t.Fatalf("feedback del ciclo 1:\n%s", md)
	}
	// Repetir sobre el mismo código no consume ciclo.
	if d2, _ := Decide(task, 2, now); d2.Cycle != 1 {
		t.Fatalf("repetir no debe consumir ciclo: %+v", d2)
	}
	if _, err := Verify(task); err != nil {
		t.Fatal(err)
	}

	// Un cambio en el worktree invalida la decisión.
	os.WriteFile(filepath.Join(wt, "src", "auth", "login.go"), []byte("package auth // fix\n"), 0o644)
	if _, err := Verify(task); err == nil {
		t.Fatal("tras cambiar el worktree la decisión no vale")
	}
	runGit(t, wt, "commit", "-qam", "fix")

	// Ciclo 2 (= máximo) con un P0 → ESCALATE.
	panel(t, task, vault, map[string]string{
		"security": "- [P0] src/auth/login.go:1 — sigue roto — cualquier usuario entra",
		"quality":  "[✅ LGTM]",
	})
	d, err = Decide(task, 2, now)
	if err != nil || d.Verdict != VerdictEscalate || d.Cycle != 2 {
		t.Fatalf("ciclo 2: %+v %v", d, err)
	}

	// El máximo quedó fijado: no se puede ampliar a mitad de tarea.
	if _, err := Decide(task, 10, now); err == nil || !strings.Contains(err.Error(), "fijado") {
		t.Fatalf("ampliar el máximo debe fallar: %v", err)
	}

	// Ciclo 3 limpio: la escalada es definitiva, el motor no vuelve a aprobar.
	os.WriteFile(filepath.Join(wt, "src", "auth", "login.go"), []byte("package auth // fix2\n"), 0o644)
	runGit(t, wt, "commit", "-qam", "fix2")
	panel(t, task, vault, map[string]string{"security": "[✅ LGTM]", "quality": "- [P2] src/auth/login.go:1 — pulir — mensaje poco claro"})
	d, err = Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictEscalate || d.Cycle != 3 || len(d.Notes) != 1 || d.MaxCycles != 2 {
		t.Fatalf("ciclo 3 tras escalar: %+v %v", d, err)
	}
	if _, err := Verify(task); err != nil {
		t.Fatal(err)
	}
	var h []Entry
	raw, _ := os.ReadFile(filepath.Join(task, "cycle", "history.json"))
	json.Unmarshal(raw, &h)
	if len(h) != 3 || h[0].Verdict != VerdictRework || h[1].Verdict != VerdictEscalate || h[2].Verdict != VerdictEscalate {
		t.Fatalf("historial: %+v", h)
	}
}

func TestTierZeroApproves(t *testing.T) {
	task, _, vault := fixture(t, map[string]string{"docs/guia.md": "x\n"})
	panel(t, task, vault, nil)
	d, err := Decide(task, DefaultMaxCycles, now)
	if err != nil || d.Verdict != VerdictApprove || d.Tier != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestVerifyDetectsTamperedDecision(t *testing.T) {
	task, _, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía da panic"})
	if _, err := Decide(task, 3, now); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(task, "cycle", "decision.json")
	raw, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(raw), VerdictRework, VerdictApprove, 1)), 0o644)
	if _, err := Verify(task); err == nil || !strings.Contains(err.Error(), "no coincide") {
		t.Fatalf("una decisión editada a mano debe detectarse: %v", err)
	}
	// Editar campos distintos del veredicto también se detecta.
	if _, err := Decide(task, 3, now); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(raw), `"tier": 1`, `"tier": 0`, 1)), 0o644)
	if _, err := Verify(task); err == nil {
		t.Fatal("un nivel editado a mano debe detectarse")
	}
	if _, err := Evaluate(task, -1); err == nil {
		t.Fatal("máximo de ciclos negativo debe fallar")
	}
}
