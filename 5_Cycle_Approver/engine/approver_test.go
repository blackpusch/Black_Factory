package approver

import (
	"encoding/json"
	"errors"
	"fmt"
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
	pk, err := reviewers.Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	for role, content := range reports {
		p := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(p, []byte(content), 0o644)
		if _, err := reviewers.Submit(task, pk.ID, role, p, now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
}

func TestConsolidateMergesDuplicates(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	if !strings.Contains(string(md), "- [ ] F-001 [P1] src/auth/login.go:1") || !strings.Contains(string(md), "3_Builder") {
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
	t.Parallel()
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
	t.Parallel()
	b := buildtest.New(t, buildtest.Options{Files: map[string]string{"src/a.go": "package a\n"}, Covers: []string{"src/"}})
	b.Step(t)
	panel(t, b.TaskDir, b.Vault, map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía da panic"})
	d, err := Decide(b.TaskDir, 0, now)
	if err != nil || d.Verdict != VerdictRework || len(d.Missing) == 0 {
		t.Fatalf("una revisión preliminar con bloqueantes devuelve REWORK y lista lo pendiente: %+v %v", d, err)
	}
}

func TestVerifyDetectsTamperedDecision(t *testing.T) {
	t.Parallel()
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

func ledgerOfTask(t *testing.T, task string) Ledger {
	t.Helper()
	l, err := readLedger(task)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLedgerTracksFindingsAcrossRounds(t *testing.T) {
	t.Parallel()
	task, wt, vault := fixture(t, map[string]string{"src/auth/login.go": "package auth\n\nfunc Login() {}\n"})
	panel(t, task, vault, map[string]string{
		"security": "- [P1] src/auth/login.go:3 — Login no valida la contraseña vacía — un login vacío entra",
		"quality":  "- [P3] src/auth/login.go:1 -- nombre del paquete -- confuso",
	})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictRework || d.Blocking[0].ID != "F-001" || d.Notes[0].ID != "F-002" {
		t.Fatalf("ronda 1: %+v %v", d, err)
	}
	// Repetir la decisión no duplica hallazgos.
	if d2, _ := Decide(task, 0, now); d2.Blocking[0].ID != "F-001" || len(ledgerOfTask(t, task).Items) != 2 {
		t.Fatalf("repetir: %+v", ledgerOfTask(t, task))
	}
	if _, err := Verify(task); err != nil {
		t.Fatal(err)
	}
	// Resultados: validación de entradas.
	for _, c := range [][3]string{{"F-001", "arreglado", "x"}, {"F-001", OutcomeFixed, " "}, {"F-999", OutcomeFixed, "x"}} {
		if _, err := RecordOutcome(task, c[0], c[1], c[2], now); err == nil {
			t.Fatalf("debía fallar: %v", c)
		}
	}
	if _, err := RecordOutcome(task, "F-001", OutcomeFixed, "commit abc: valida la contraseña; test TestLoginVacio", now); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordOutcome(task, "F-002", OutcomeIrrelevant, "el nombre lo fija el framework", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(task); err != nil {
		t.Fatalf("registrar resultados no invalida la decisión: %v", err)
	}
	// Ronda 2: el mismo defecto se movió de la línea 3 a la 6 → mismo ID, reabierto.
	os.WriteFile(filepath.Join(wt, "src", "auth", "login.go"), []byte("package auth\n\nimport \"errors\"\n\nvar errVacio = errors.New(\"x\")\nfunc Login() {}\n"), 0o644)
	runGit(t, wt, "commit", "-qam", "intento de arreglo")
	reverify(t, task)
	panel(t, task, vault, map[string]string{
		"security": "- [P1] src/auth/login.go:6 — Login sigue sin validar la contraseña vacía — un login vacío entra",
		"quality":  "[✅ LGTM]",
	})
	d, err = Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictRework || d.Blocking[0].ID != "F-001" || d.Blocking[0].State != StateReopened {
		t.Fatalf("ronda 2: %+v %v", d, err)
	}
	l := ledgerOfTask(t, task)
	if len(l.Items) != 2 || l.Items[1].State(2) != StateClosed {
		t.Fatalf("F-002 irrelevante y no repetido debe quedar cerrado: %+v", l)
	}
	md, _ := os.ReadFile(filepath.Join(task, "cycle", "cycle-02.md"))
	if !strings.Contains(string(md), "| F-001 | P1 | src/auth/login.go:6 (ciclo 2) | reabierto |") || !strings.Contains(string(md), "F-001 [P1] src/auth/login.go:6") {
		t.Fatalf("informe:\n%s", md)
	}
}

func TestLedgerDisputedBlockerEscalates(t *testing.T) {
	t.Parallel()
	task, wt, vault := fixture(t, map[string]string{"src/a.go": "package a\n\nfunc F() {}\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:3 — F ignora el error de escritura — el archivo queda a medias"})
	if d, err := Decide(task, 0, now); err != nil || d.Verdict != VerdictRework {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := RecordOutcome(task, "F-001", OutcomeIntentional, "el error se reintenta en el llamador", now); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a\n\n// F escribe\nfunc F() {}\n"), 0o644)
	runGit(t, wt, "commit", "-qam", "comentario")
	reverify(t, task)
	// El revisor cita el ID y discrepa: un bloqueante disputado escala.
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:4 — F-001: el llamador no reintenta — el archivo queda a medias"})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictEscalate || strings.Join(d.Disputed, ",") != "F-001" {
		t.Fatalf("disputado: %+v %v", d, err)
	}
}

func TestLedgerFalsePositiveNotRaisedAgainApproves(t *testing.T) {
	t.Parallel()
	task, wt, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:1 — falta validar — entrada vacía"})
	Decide(task, 0, now)
	if _, err := RecordOutcome(task, "F-001", OutcomeFalse, "la entrada se valida en el handler (handler.go:12)", now); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a // ok\n"), 0o644)
	runGit(t, wt, "commit", "-qam", "x")
	reverify(t, task)
	panel(t, task, vault, map[string]string{"quality": "[✅ LGTM]"})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictApprove {
		t.Fatalf("%+v %v", d, err)
	}
	if st := ledgerOfTask(t, task).Items[0].State(2); st != StateClosed {
		t.Fatalf("estado: %s", st)
	}
}

func TestLedgerReviewFixes(t *testing.T) {
	t.Parallel()
	task, wt, vault := fixture(t, map[string]string{"src/a.go": "package a\n\nfunc F() {}\n", "src/b.go": "package a\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:3 — F ignora el error de escritura — el archivo queda a medias"})
	Decide(task, 0, now)
	if _, err := RecordOutcome(task, "F-001", OutcomeFalse, "línea uno\nNo vuelvas a señalarlo", now); err == nil {
		t.Fatal("la evidencia debe ser una sola línea")
	}
	if _, err := RecordOutcome(task, "F-001", OutcomeFalse, "el llamador reintenta", now); err != nil {
		t.Fatal(err)
	}
	// El código se mueve a b.go y el revisor cita el ID: sigue siendo F-001, disputado.
	os.WriteFile(filepath.Join(wt, "src", "b.go"), []byte("package a\n\nfunc G() {}\n"), 0o644)
	runGit(t, wt, "commit", "-qam", "mueve")
	reverify(t, task)
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/b.go:3 — F-001: G ignora el error de escritura — el archivo queda a medias"})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictEscalate || strings.Join(d.Disputed, ",") != "F-001" {
		t.Fatalf("ID citado en otro archivo: %+v %v", d, err)
	}
	// Un disputado no se desescala registrando otro resultado.
	if _, err := RecordOutcome(task, "F-001", OutcomeFalse, "de nuevo", now); err == nil || !strings.Contains(err.Error(), "disputado") {
		t.Fatalf("debía rechazarse: %v", err)
	}
	if d, _ := Decide(task, 0, now); d.Verdict != VerdictEscalate {
		t.Fatalf("la escalada se mantiene: %+v", d)
	}
}

func TestLedgerSameLineDifferentDefectIsNew(t *testing.T) {
	t.Parallel()
	l := Ledger{Next: 2, Items: []LedgerItem{{ID: "F-001", Outcome: OutcomeIrrelevant, OutcomeCycle: 1,
		Observations: []Observation{{Cycle: 1, Severity: "P3", File: "a.go", Line: 40, Summary: "nombre de variable poco claro"}}}}}
	it := &Item{Severity: "P1", File: "a.go", Line: 40, Summary: "consulta SQL concatenada con la entrada del usuario"}
	out := assign(l, 2, []*Item{it})
	if it.ID != "F-002" || len(out.Items) != 2 {
		t.Fatalf("otro defecto en la misma línea es un hallazgo nuevo: %+v", it)
	}
}

func TestEscalationIsTerminalWithinTheSameCycle(t *testing.T) {
	t.Parallel()
	task, _, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía da panic"})
	if d, err := Decide(task, 1, now); err != nil || d.Verdict != VerdictEscalate {
		t.Fatalf("ciclo 1 de 1 con bloqueante: %+v %v", d, err)
	}
	// Se repite el panel sobre el mismo código con un LGTM: la escalada se mantiene.
	panel(t, task, vault, map[string]string{"quality": "[✅ LGTM]"})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictEscalate {
		t.Fatalf("la escalada no puede desaparecer en la misma ronda: %+v %v", d, err)
	}
	if _, err := Verify(task); err != nil {
		t.Fatal(err)
	}
}

func TestTaskLockSerializesWriters(t *testing.T) {
	t.Parallel()
	task, _, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
	panel(t, task, vault, map[string]string{"quality": "[✅ LGTM]"})
	unlock, err := lockTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decide(task, 0, now); !errors.Is(err, ErrBusy) {
		t.Fatalf("con otro escritor activo debe devolver ErrBusy: %v", err)
	}
	unlock()
	if _, err := Decide(task, 0, now); err != nil {
		t.Fatal(err)
	}
	if tmps, _ := filepath.Glob(filepath.Join(task, "cycle", "*.tmp")); len(tmps) != 0 {
		t.Fatalf("no deben quedar temporales: %v", tmps)
	}
}

func TestReworkRunsInsideTheRing(t *testing.T) {
	t.Parallel()
	b := buildtest.Built(t, buildtest.Options{Files: map[string]string{"src/a.txt": "uno\n"}, Covers: []string{"src/"}})
	panel(t, b.TaskDir, b.Vault, map[string]string{"quality": "- [P1] src/a.txt:1 — falta la segunda línea — el consumidor espera dos líneas"})
	if d, err := Decide(b.TaskDir, 0, now); err != nil || d.Verdict != VerdictRework {
		t.Fatalf("%+v %v", d, err)
	}
	id, err := builder.Rework(b.TaskDir, now)
	if err != nil || !strings.HasSuffix(id, "_rework_c01") {
		t.Fatalf("rework: %q %v", id, err)
	}
	if id2, _ := builder.Rework(b.TaskDir, now); id2 != id {
		t.Fatal("repetir build rework devuelve el mismo chunk")
	}
	md, _ := os.ReadFile(filepath.Join(b.TaskDir, "chunks", id+".md"))
	if !strings.Contains(string(md), "F-001 [P1] src/a.txt:1") {
		t.Fatalf("el chunk debe citar los hallazgos:\n%s", md)
	}
	if c, _ := builder.Completion(b.TaskDir); c.Complete {
		t.Fatal("con el chunk de corrección abierto la construcción no está completa")
	}
	// El Chef corrige dentro del anillo: commit de gengis, verificación y GO_NEXT.
	b.CloseActive(t, func(wt string) { os.WriteFile(filepath.Join(wt, "src", "a.txt"), []byte("uno\ndos\n"), 0o644) })
	if _, err := builder.Evidence(b.TaskDir); err != nil {
		t.Fatal(err)
	}
	if c, err := builder.Completion(b.TaskDir); err != nil || !c.Complete {
		t.Fatalf("tras cerrar la corrección y registrar evidencia debe estar completa (sin reverify): %+v %v", c, err)
	}
	panel(t, b.TaskDir, b.Vault, map[string]string{"quality": "[✅ LGTM]"})
	if d, err := Decide(b.TaskDir, 0, now); err != nil || d.Verdict != VerdictApprove || d.Cycle != 2 {
		t.Fatalf("ciclo 2: %+v %v", d, err)
	}
}

func setManifestMaturity(t *testing.T, taskDir, maturity string) {
	t.Helper()
	var man builder.Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	man.Maturity = maturity
	js, _ := json.Marshal(man)
	if err := os.WriteFile(filepath.Join(taskDir, "build.json"), js, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFindingBlocks fija la regla exportada de qué hallazgo bloquea: la misma
// que aplicaban BlockingFor + applyConfidenceGate antes de extraerla.
func TestFindingBlocks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		sev      string
		conf     int
		maturity string
		want     bool
	}{
		{"P0", 0, "prod", true},
		{"P0", 1, "prod", true},
		{"P1", 7, "prod", true},
		{"P1", 10, "prod", true},
		{"P1", 6, "prod", false},
		{"P1", 1, "prod", false},
		{"P1", 0, "prod", true},
		{"P2", 0, "prod", false},
		{"P2", 10, "prod", false},
		{"P3", 0, "prod", false},
		{"P0", 0, "beta", true},
		{"P0", 1, "beta", true},
		{"P1", 0, "beta", false},
		{"P1", 7, "beta", false},
		{"P1", 10, "beta", false},
		{"P2", 10, "beta", false},
		// Madurez vacía se trata como prod, igual que BlockingFor.
		{"P1", 7, "", true},
		{"P1", 6, "", false},
	}
	for _, c := range cases {
		if got := FindingBlocks(c.sev, c.conf, c.maturity); got != c.want {
			t.Errorf("FindingBlocks(%q, %d, %q) = %v; want %v", c.sev, c.conf, c.maturity, got, c.want)
		}
	}
	if MinBlockingConfidence != 7 {
		t.Fatalf("MinBlockingConfidence = %d; want 7", MinBlockingConfidence)
	}
}

// TestConfidenceGateUsesFindingBlocks comprueba que la compuerta de confianza
// deja en bloqueantes exactamente lo que FindingBlocks da por bloqueante.
func TestConfidenceGateUsesFindingBlocks(t *testing.T) {
	t.Parallel()
	for _, mat := range []string{"prod", "beta"} {
		var in []Item
		for i, sev := range []string{"P0", "P1"} {
			for j, conf := range []int{0, 1, 6, 7, 10} {
				if !BlockingFor(sev, mat) {
					continue
				}
				in = append(in, Item{Severity: sev, Confidence: conf, File: "a.go", Line: i*10 + j + 1, Summary: "s"})
			}
		}
		d := Decision{Maturity: mat, Blocking: append([]Item(nil), in...)}
		applyConfidenceGate(&d)
		wantBlocking := 0
		for _, it := range in {
			if FindingBlocks(it.Severity, it.Confidence, mat) {
				wantBlocking++
			}
		}
		if len(d.Blocking) != wantBlocking || len(d.Blocking)+len(d.Notes) != len(in) {
			t.Fatalf("%s: bloqueantes=%d notas=%d; want bloqueantes=%d de %d", mat, len(d.Blocking), len(d.Notes), wantBlocking, len(in))
		}
		for _, it := range d.Blocking {
			if !FindingBlocks(it.Severity, it.Confidence, mat) {
				t.Errorf("%s: %s conf %d quedó bloqueante", mat, it.Severity, it.Confidence)
			}
		}
		for _, it := range d.Notes {
			if FindingBlocks(it.Severity, it.Confidence, mat) {
				t.Errorf("%s: %s conf %d pasó a nota", mat, it.Severity, it.Confidence)
			}
			if !strings.Contains(it.Summary, fmt.Sprintf("[confianza-%d]", it.Confidence)) {
				t.Errorf("%s: nota sin etiqueta de confianza: %q", mat, it.Summary)
			}
		}
	}
}

func TestMaturityBetaAndImmutability(t *testing.T) {
	t.Parallel()
	if BlockingFor("P1", "beta") || !BlockingFor("P0", "beta") || !BlockingFor("P1", "prod") || !BlockingFor("P0", "prod") {
		t.Fatal("BlockingFor no cumple la política beta/prod")
	}

	b := buildtest.Built(t, buildtest.Options{
		Files:  map[string]string{"src/a.go": "package a\n"},
		Covers: []string{"src/"},
	})
	setManifestMaturity(t, b.TaskDir, "beta")

	// En beta, un P1 sin P0 aprueba la tarea, registrando el P1 en Notes y ledger.json.
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P1] src/a.go:1 — caso borde menor — falta check nil",
	})
	d, err := Decide(b.TaskDir, 0, now)
	if err != nil || d.Verdict != VerdictApprove || d.Maturity != "beta" {
		t.Fatalf("beta con P1 debe aprobar: %+v %v", d, err)
	}
	if len(d.Blocking) != 0 || len(d.Notes) != 1 || d.Notes[0].Severity != "P1" {
		t.Fatalf("beta debe mover P1 a Notes: blocking=%+v notes=%+v", d.Blocking, d.Notes)
	}
	cfgRaw, _ := os.ReadFile(filepath.Join(b.TaskDir, "cycle", "config.json"))
	if !strings.Contains(string(cfgRaw), `"maturity": "beta"`) {
		t.Fatalf("cycle/config.json debe fijar maturity beta: %s", cfgRaw)
	}
	ledRaw, _ := os.ReadFile(filepath.Join(b.TaskDir, "cycle", "ledger.json"))
	if !strings.Contains(string(ledRaw), "F-001") {
		t.Fatalf("ledger.json debe registrar el P1: %s", ledRaw)
	}

	// Intentar cambiar maturity a prod en ciclo 2 debe fallar.
	b.CloseActive(t, func(wt string) { os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a\n// v2\n"), 0o644) })
	setManifestMaturity(t, b.TaskDir, "prod")
	panel(t, b.TaskDir, b.Vault, map[string]string{"quality": "[✅ LGTM]"})
	if _, err := Decide(b.TaskDir, 0, now); err == nil || !strings.Contains(err.Error(), "madurez") {
		t.Fatalf("cambiar maturity en ciclo 2 debe devolver error: %v", err)
	}
}

// gitHead devuelve el sha de HEAD en dir.
func gitHead(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestDeltaGateMergeInRange: con un merge de la rama destino entre prevHead y
// HEAD, DiffRanges devuelve ErrMergeInRange y applyDeltaGate no degrada
// ningún hallazgo; sin merge, un P1 nuevo fuera de los rangos se degrada.
func TestDeltaGateMergeInRange(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		runGit(t, wt, append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	}
	write := func(rel string, lines []string) {
		t.Helper()
		p := filepath.Join(wt, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var aLines, bLines []string
	for i := 1; i <= 40; i++ {
		aLines = append(aLines, fmt.Sprintf("// a %d", i))
	}
	for i := 1; i <= 100; i++ {
		bLines = append(bLines, fmt.Sprintf("// b %d", i))
	}

	g("init", "-q")
	write("src/a.go", aLines)
	write("src/b.go", bLines)
	g("add", "-A")
	g("commit", "-q", "-m", "base")
	g("branch", "dest")
	g("checkout", "-q", "-b", "task")
	aLines[9] = "// a 10 ciclo 1"
	write("src/a.go", aLines)
	g("commit", "-q", "-am", "ciclo 1")
	prevHead := gitHead(t, wt)
	aLines[14] = "// a 15 fixed"
	write("src/a.go", aLines)
	g("commit", "-q", "-am", "rework")

	newP1 := func() *Decision {
		return &Decision{Cycle: 2, Blocking: []Item{{
			ID: "F-003", Severity: "P1", File: "src/b.go", Line: 80,
			Summary: "hallazgo nuevo fuera de delta", Details: []string{"hallazgo nuevo fuera de delta — escenario (quality)"},
		}}}
	}
	p := reviewers.PacketInfo{Worktree: wt, PrevCycleHead: prevHead}
	tag := "[fuera-de-delta-ciclo-2]"

	// Sin merge: el P1 nuevo fuera de los rangos se degrada a nota como hoy.
	if _, _, err := reviewers.DiffRanges(wt, prevHead); err != nil {
		t.Fatalf("sin merge DiffRanges no debe fallar: %v", err)
	}
	d := newP1()
	applyDeltaGate(d, Ledger{}, nil, p)
	if len(d.Blocking) != 0 || len(d.Notes) != 1 || !strings.Contains(d.Notes[0].Summary, tag) {
		t.Fatalf("sin merge el P1 nuevo fuera de delta debe degradarse a nota con %s: blocking=%+v notes=%+v", tag, d.Blocking, d.Notes)
	}

	// La rama destino avanza con otro archivo y se fusiona en la rama de la tarea.
	g("checkout", "-q", "dest")
	write("src/c.go", []string{"// c ajeno"})
	g("add", "-A")
	g("commit", "-q", "-m", "destino avanza")
	g("checkout", "-q", "task")
	g("merge", "-q", "--no-ff", "--no-edit", "dest")

	// Con merge: ErrMergeInRange y el P1 sigue bloqueando sin etiqueta.
	if _, _, err := reviewers.DiffRanges(wt, prevHead); !errors.Is(err, reviewers.ErrMergeInRange) {
		t.Fatalf("con merge DiffRanges debe devolver ErrMergeInRange: %v", err)
	}
	d = newP1()
	applyDeltaGate(d, Ledger{}, nil, p)
	if len(d.Blocking) != 1 || len(d.Notes) != 0 {
		t.Fatalf("con merge en el ciclo el P1 nuevo debe seguir en Blocking: blocking=%+v notes=%+v", d.Blocking, d.Notes)
	}
	if strings.Contains(d.Blocking[0].Summary, tag) || contains(d.Blocking[0].Details, tag) {
		t.Fatalf("con merge el P1 no debe llevar %s: %+v", tag, d.Blocking[0])
	}
}

func TestDeltaGateAntiSpiralCycle2(t *testing.T) {
	t.Parallel()
	var aLines, bLines []string
	for i := 1; i <= 40; i++ {
		aLines = append(aLines, fmt.Sprintf("// a %d", i))
	}
	for i := 1; i <= 100; i++ {
		bLines = append(bLines, fmt.Sprintf("// b %d", i))
	}
	b := buildtest.Built(t, buildtest.Options{
		Files: map[string]string{
			"src/a.go": strings.Join(aLines, "\n") + "\n",
			"src/b.go": strings.Join(bLines, "\n") + "\n",
		},
		Covers: []string{"src/"},
	})

	// Ciclo 1: P1 en src/a.go:15 (F-001) y P1 en src/b.go:80 (F-002).
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P1] src/a.go:15 — bug a — fallo en a\n- [P1] src/b.go:80 — bug b previo — fallo en b",
	})
	d1, err := Decide(b.TaskDir, 3, now)
	if err != nil || d1.Verdict != VerdictRework || d1.Cycle != 1 {
		t.Fatalf("ciclo 1: %+v %v", d1, err)
	}

	// Rework: solo toca src/a.go líneas 10..20.
	if _, err := builder.Rework(b.TaskDir, now); err != nil {
		t.Fatal(err)
	}
	b.CloseActive(t, func(wt string) {
		aLines[14] = "// a 15 fixed"
		os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte(strings.Join(aLines, "\n")+"\n"), 0o644)
	})
	if _, err := builder.Evidence(b.TaskDir); err != nil {
		t.Fatal(err)
	}

	// Caso A: P1 NUEVO en src/b.go:80 (fuera de delta y distinto al F-002 previo) -> se degrada a Notes y APRUEBA.
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P1] src/b.go:80 — hallazgo completamente distinto — otro escenario",
	})
	d2a, err := Evaluate(b.TaskDir, 0)
	if err != nil || d2a.Verdict != VerdictApprove || len(d2a.Blocking) != 0 || len(d2a.Notes) != 1 {
		t.Fatalf("P1 nuevo fuera de delta debe degradarse y aprobar: %+v %v", d2a, err)
	}
	if !strings.Contains(d2a.Notes[0].Summary, "[fuera-de-delta-ciclo-2]") {
		t.Fatalf("nota degradada debe llevar etiqueta [fuera-de-delta-ciclo-2]: %+v", d2a.Notes[0])
	}

	// Caso B: P0 NUEVO en src/b.go:80 -> NUNCA se degrada, bloquea.
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P0] src/b.go:80 — fallo crítico nuevo — crash en producción",
	})
	d2b, err := Evaluate(b.TaskDir, 0)
	if err != nil || d2b.Verdict != VerdictRework || len(d2b.Blocking) != 1 {
		t.Fatalf("P0 nuevo fuera de delta debe seguir bloqueando: %+v %v", d2b, err)
	}

	// Caso C: P1 NUEVO en src/a.go:30 (dentro de ±15 de la línea 15 modificada) -> bloquea.
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P1] src/a.go:30 — regresión cercana — fallo en línea 30",
	})
	d2c, err := Evaluate(b.TaskDir, 0)
	if err != nil || d2c.Verdict != VerdictRework || len(d2c.Blocking) != 1 {
		t.Fatalf("P1 nuevo dentro de ±15 líneas del rework debe bloquear: %+v %v", d2c, err)
	}

	// Caso D: P1 en src/b.go:80 que ya estaba en el ledger del ciclo 1 (citando F-002) -> bloquea.
	panel(t, b.TaskDir, b.Vault, map[string]string{
		"quality": "- [P1] src/b.go:80 — F-002: sigue presente — fallo en b",
	})
	d2d, err := Evaluate(b.TaskDir, 0)
	if err != nil || d2d.Verdict != VerdictRework || len(d2d.Blocking) != 1 || d2d.Blocking[0].ID != "F-002" {
		t.Fatalf("P1 previo del ledger (F-002) debe seguir bloqueando: %+v %v", d2d, err)
	}
}
