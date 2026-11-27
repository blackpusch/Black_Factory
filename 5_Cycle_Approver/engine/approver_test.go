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
	"blackfactory/builder/buildtest"
	reviewers "blackfactory/reviewers"
)

var now = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fixture: tarea real construida por 3_Builder (gengis + evidencia) que
// escribe `files`; el alcance es la carpeta superior de cada archivo.
func fixture(t *testing.T, files map[string]string) (task, wt, vault string) {
	t.Helper()
	b := buildtest.Built(t, buildtest.Options{Files: files, Covers: coversOf(files)})
	return b.TaskDir, b.Worktree, b.Vault
}

func reverify(t *testing.T, task string) {
	t.Helper()
	if rv, _, err := builder.Reverify(task, now); err != nil || !rv.Passed {
		t.Fatalf("reverify: %+v %v", rv, err)
	}
}

func coversOf(files map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for f := range files {
		top := strings.SplitN(f, "/", 2)[0] + "/"
		if !seen[top] {
			seen[top] = true
			out = append(out, top)
		}
	}
	return out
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
	reverify(t, task)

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
	reverify(t, task)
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

// Aceptación: una tarea documental de nivel 0 con una comprobación pendiente
// indica exactamente qué falta; al completarla se aprueba sin revisores.
func TestTierZeroIncompleteThenApproves(t *testing.T) {
	b := buildtest.New(t, buildtest.Options{Files: map[string]string{"docs/guia.md": "# Guía\n"}, Covers: []string{"docs/"}})
	b.Step(t) // la tarea queda hecha; el chunk de integración sigue pendiente
	panel(t, b.TaskDir, b.Vault, nil)
	d, err := Decide(b.TaskDir, 5, now)
	if err != nil || d.Verdict != VerdictIncomplete || d.Tier != 0 || len(d.Reviewers) != 0 {
		t.Fatalf("debía quedar INCOMPLETE: %+v %v", d, err)
	}
	want := []string{
		"la tarea gengis está en estado RUNNING (debe estar DONE)",
		"«Aplicar el cambio — los archivos están en el repo» (01_aplicar-el-cambio): su evidencia no está en el documento (ejecuta build evidence)",
		"Integración (02_integracion): chunk 02_integracion en estado PENDING, sin cerrar",
		"tarea sin completar en el documento: «Aplicar el cambio — los archivos están en el repo»",
	}
	if strings.Join(d.Missing, "\n") != strings.Join(want, "\n") {
		t.Fatalf("pendientes:\n%s\nesperado:\n%s", strings.Join(d.Missing, "\n"), strings.Join(want, "\n"))
	}
	md, _ := os.ReadFile(filepath.Join(b.TaskDir, "cycle", "incomplete.md"))
	if !strings.Contains(string(md), "- [ ] Integración (02_integracion)") {
		t.Fatalf("informe:\n%s", md)
	}
	if _, err := os.Stat(filepath.Join(b.TaskDir, "cycle", "history.json")); err == nil {
		t.Fatal("INCOMPLETE no debe consumir ciclo")
	}
	if d, err := Verify(b.TaskDir); err != nil || d.Verdict != VerdictIncomplete {
		t.Fatalf("status de una decisión INCOMPLETE: %+v %v", d, err)
	}

	b.Finish(t)
	panel(t, b.TaskDir, b.Vault, nil)
	d, err = Decide(b.TaskDir, 0, now)
	if err != nil || d.Verdict != VerdictApprove || d.Cycle != 1 || len(d.Reviewers) != 0 || len(d.Missing) != 0 || d.MaxCycles != 5 {
		t.Fatalf("debía aprobarse sin revisores: %+v %v", d, err)
	}
}

func TestBlockersWinOverIncomplete(t *testing.T) {
	b := buildtest.New(t, buildtest.Options{Files: map[string]string{"src/a.go": "package a\n"}, Covers: []string{"src/"}})
	b.Step(t)
	panel(t, b.TaskDir, b.Vault, map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía da panic"})
	d, err := Decide(b.TaskDir, 0, now)
	if err != nil || d.Verdict != VerdictRework || len(d.Missing) == 0 {
		t.Fatalf("una revisión preliminar con bloqueantes devuelve REWORK y lista lo pendiente: %+v %v", d, err)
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
