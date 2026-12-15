package orchestrator

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"blackfactory/approver"
	"blackfactory/brain"
	"blackfactory/pkg/bfcore"
)

var pendingDate = time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

func pendingTask(t *testing.T, name string, notes ...approver.Item) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	writeJSONFile(t, filepath.Join(dir, "cycle", "decision.json"), approver.Decision{
		Verdict: approver.VerdictApprove, Blocking: []approver.Item{}, Notes: notes,
	})
	return dir
}

func pendingDocument(t *testing.T, vault string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vault, "wiki", "bf-pendientes.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Una fecha antigua detecta incluso una reescritura inmediata de los mismos bytes.
func assertPendingUnchanged(t *testing.T, vault string, action func()) {
	t.Helper()
	path := filepath.Join(vault, PendingDocPath)
	before := pendingDocument(t, vault)
	stamp := time.Unix(1000000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	proposals, err := os.ReadDir(filepath.Join(vault, "_proposals"))
	if err != nil {
		t.Fatal(err)
	}
	action()
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(stamp) || pendingDocument(t, vault) != before {
		t.Fatalf("se modificó el documento: %v", err)
	}
	after, err := os.ReadDir(filepath.Join(vault, "_proposals"))
	if err != nil || len(after) != len(proposals) {
		t.Fatalf("cambiaron las propuestas sin cambios de estado: %v", err)
	}
}

func TestRecordPending(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	task := pendingTask(t, "ajuste",
		approver.Item{ID: "F-007", Severity: "P2", File: "a.go", Line: 7, Summary: "Revisar a | b", Reviewers: []string{"quality", "security"}},
		approver.Item{ID: "F-009", Severity: "P3", File: "b.go", Line: 20, Summary: "Añadir prueba", Reviewers: []string{"quality"}},
	)
	wi := filepath.Join("/", "Users", "alice", "app.blackfactory", "wi", "WI-20261213-001.md")
	if n, err := RecordPending(v, "app", task, wi, pendingDate); err != nil || n != 2 {
		t.Fatalf("alta: %d, %v", n, err)
	}
	want := []Pending{
		{ID: "P-001", Key: "app/ajuste/F-007", Project: "app", Task: "ajuste", WorkItem: "WI-20261213-001.md",
			File: "a.go", Finding: "F-007", Severity: "P2", Line: 7, Summary: "Revisar a | b",
			Reviewers: []string{"quality", "security"}, OpenedAt: "2026-12-13", Status: "abierto"},
		{ID: "P-002", Key: "app/ajuste/F-009", Project: "app", Task: "ajuste", WorkItem: "WI-20261213-001.md",
			File: "b.go", Finding: "F-009", Severity: "P3", Line: 20, Summary: "Añadir prueba",
			Reviewers: []string{"quality"}, OpenedAt: "2026-12-13", Status: "abierto"},
	}
	if got, err := loadPending(v); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("datos recuperados: %+v, %v", got, err)
	}
	doc := pendingDocument(t, v)
	for _, text := range []string{"# Pendientes de Black Factory", "bf pendientes --close P-NNN",
		"| P-001 | P2 | app | ajuste | a.go:7 | Revisar a \\| b | 2026-12-13 |",
		"| P-002 | P3 | app | ajuste | b.go:20 | Añadir prueba | 2026-12-13 |",
		"## Cerrados", "## Datos", "```json bf-pendientes", `"work_item": "WI-20261213-001.md"`} {
		if !strings.Contains(doc, text) {
			t.Errorf("falta %q en el documento", text)
		}
	}
	if issues := brain.ScanG4(PendingDocPath, doc); len(issues) != 0 || strings.Contains(doc, "alice") {
		t.Fatalf("se filtró la ruta del WorkItem: %v", issues)
	}
	if report, err := brain.ValidateVault(v); err != nil || !report.OK {
		t.Fatalf("bóveda inválida: %v, %v", report.Issues, err)
	}
	assertPendingUnchanged(t, v, func() {
		if n, err := RecordPending(v, "app", task, wi, pendingDate.AddDate(0, 0, 1)); err != nil || n != 0 {
			t.Fatalf("segunda alta: %d, %v", n, err)
		}
	})
}

func TestRecordPendingNothingToAdd(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	rework := t.TempDir()
	writeJSONFile(t, filepath.Join(rework, "cycle", "decision.json"), approver.Decision{
		Verdict: approver.VerdictRework, Notes: []approver.Item{{ID: "F-001", Severity: "P2"}},
	})
	for _, dir := range []string{rework, t.TempDir(), pendingTask(t, "sin-notas"),
		pendingTask(t, "beta", approver.Item{ID: "F-002", Severity: "P1"})} {
		if n, err := RecordPending(v, "app", dir, "", pendingDate); err != nil || n != 0 {
			t.Fatalf("%s: %d, %v", dir, n, err)
		}
		if _, err := os.Stat(filepath.Join(v, PendingDocPath)); !os.IsNotExist(err) {
			t.Fatalf("no debía existir el documento: %v", err)
		}
	}
	if n, exists, err := CountOpenPending(v); err != nil || n != 0 || exists {
		t.Fatalf("sin documento: %d, %v, %v", n, exists, err)
	}
}

func TestClosePending(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	note := approver.Item{ID: "F-001", Severity: "P3"}
	task := pendingTask(t, "fix", note, note, approver.Item{ID: "F-002", Severity: "P2"})
	if n, err := RecordPending(v, "app", task, "", pendingDate); err != nil || n != 2 {
		t.Fatalf("alta con duplicado: %d, %v", n, err)
	}
	if n, exists, err := CountOpenPending(v); err != nil || !exists || n != 2 {
		t.Fatalf("abiertos: %d, %v, %v", n, exists, err)
	}
	tomorrow := pendingDate.AddDate(0, 0, 1)
	if err := ClosePending(v, "P-001", "Ana", "Verificado en abc", tomorrow); err != nil {
		t.Fatal(err)
	}
	doc := pendingDocument(t, v)
	open, closed, ok := strings.Cut(doc, "## Cerrados")
	if !ok || strings.Contains(open, "P-001") || !strings.Contains(closed, "| P-001 | P3 | fix | 2026-12-14 | Ana | Verificado en abc |") {
		t.Fatalf("tablas tras el cierre:\n%s", doc)
	}
	if rows, err := ListOpenPending(v); err != nil || len(rows) != 1 || rows[0].ID != "P-002" || rows[0].WorkItem != "" {
		t.Fatalf("lista de abiertos: %+v, %v", rows, err)
	}
	if n, exists, err := CountOpenPending(v); err != nil || !exists || n != 1 {
		t.Fatalf("tras el cierre: %d, %v, %v", n, exists, err)
	}
	assertPendingUnchanged(t, v, func() {
		for _, args := range [][3]string{{"P-404", "Ana", "ok"}, {"P-001", "Leo", "otra"}, {"P-002", " ", "ok"}, {"P-002", "Ana", " "}} {
			if err := ClosePending(v, args[0], args[1], args[2], tomorrow); err == nil {
				t.Fatalf("cierre inválido aceptado: %v", args)
			}
		}
		if n, err := RecordPending(v, "app", task, "", tomorrow); err != nil || n != 0 {
			t.Fatalf("no debe reabrir: %d, %v", n, err)
		}
	})
	if n, err := RecordPending(v, "otro", task, "", tomorrow); err != nil || n != 2 {
		t.Fatalf("mismos hallazgos en otro proyecto: %d, %v", n, err)
	}
	rows, err := loadPending(v)
	if err != nil || len(rows) != 4 || rows[2].ID != "P-003" || rows[0].Status != "cerrado" ||
		rows[0].ClosedAt != "2026-12-14" || rows[0].ClosedBy != "Ana" || rows[0].Evidence != "Verificado en abc" {
		t.Fatalf("datos tras el cierre y otra alta: %+v, %v", rows, err)
	}
}

func TestPendingRedactionAndLength(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	secret := "ghp_" + strings.Repeat("x", 20)
	text := "Revisar " + secret + " " + strings.Repeat("ñ", 310)
	task := pendingTask(t, "fix", approver.Item{ID: "F-001", Severity: "P2",
		File: filepath.ToSlash(filepath.Join("/", "Users", "alice", "src", "a.go")), Summary: text})
	if n, err := RecordPending(v, "app", task, "", pendingDate); err != nil || n != 1 {
		t.Fatalf("alta: %d, %v", n, err)
	}
	checkDoc := func() {
		t.Helper()
		doc := pendingDocument(t, v)
		if strings.Contains(doc, secret) || strings.Contains(doc, "alice") || len(brain.ScanG4(PendingDocPath, doc)) > 0 {
			t.Fatal("se filtraron datos sensibles en el documento")
		}
	}
	checkDoc()
	if err := ClosePending(v, "P-001", "Ana", text, pendingDate); err != nil {
		t.Fatal(err)
	}
	checkDoc()
	if n, exists, err := CountOpenPending(v); err != nil || !exists || n != 0 {
		t.Fatalf("documento con todos cerrados: %d, %v, %v", n, exists, err)
	}
	rows, err := loadPending(v)
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].File, "REDACTED:G4") {
		t.Fatalf("archivo: %+v, %v", rows, err)
	}
	for _, got := range []string{rows[0].Summary, rows[0].Evidence} {
		if !strings.Contains(got, "REDACTED:G4") || utf8.RuneCountInString(got) != 300 || strings.Contains(got, "�") {
			t.Fatalf("redacción o límite incorrecto: %q", got)
		}
	}
}

func TestPendingConcurrentWriters(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	record := func(project, name string) func() error {
		task := pendingTask(t, name, approver.Item{ID: "F-001", Severity: "P2"})
		return func() error {
			n, err := RecordPending(v, project, task, "", pendingDate)
			if err == nil && n != 1 {
				return fmt.Errorf("alta de %s: %d en vez de 1", name, n)
			}
			return err
		}
	}
	pair := func(a, b func() error) {
		t.Helper()
		// Ambos escritores encuentran el cerrojo ocupado. Si leen antes de
		// tomarlo, los dos van a intentar guardar la misma versión de partida.
		lock, err := bfcore.AcquireFileLock(filepath.Join(v, ".bf-pendientes.lock"), 0)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 2)
		go func() { done <- a() }()
		go func() { done <- b() }()
		select {
		case err := <-done:
			lock.Unlock()
			<-done
			t.Fatalf("el escritor no esperó el cerrojo: %v", err)
		case <-time.After(75 * time.Millisecond):
		}
		lock.Unlock()
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	pair(record("alfa", "uno"), record("beta", "dos"))
	if rows, err := ListOpenPending(v); err != nil || len(rows) != 2 {
		t.Fatalf("altas simultáneas: %+v, %v", rows, err)
	}
	pair(record("alfa", "tres"), func() error {
		return ClosePending(v, "P-001", "Ana", "probado", pendingDate)
	})
	rows, err := loadPending(v)
	if err != nil || len(rows) != 3 || rows[0].ID != "P-001" || rows[0].Status != "cerrado" ||
		rows[0].Evidence != "probado" || rows[1].Status != "abierto" || rows[2].Status != "abierto" {
		t.Fatalf("alta y cierre simultáneos: %+v, %v", rows, err)
	}
	keys := map[string]bool{}
	for _, row := range rows {
		keys[row.Key] = true
	}
	for _, key := range []string{"alfa/uno/F-001", "beta/dos/F-001", "alfa/tres/F-001"} {
		if !keys[key] {
			t.Errorf("se perdió %s", key)
		}
	}
}

func TestPendingRetriesBrainLock(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	task := pendingTask(t, "uno", approver.Item{ID: "F-001", Severity: "P2"})
	lock, err := brain.AcquireVaultLock(v)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { lock.Unlock() })
	if n, err := RecordPending(v, "app", task, "", pendingDate); err != nil || n != 1 {
		t.Fatalf("cerrojo transitorio de brain: %d, %v", n, err)
	}
}

func TestPendingUnreadableData(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	task := pendingTask(t, "uno", approver.Item{ID: "F-001", Severity: "P2"})
	for _, data := range []string{"sin bloque", "```json bf-pendientes\n[]", "```json bf-pendientes\n{\n```\n"} {
		if err := os.WriteFile(filepath.Join(v, PendingDocPath), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := CountOpenPending(v); err == nil {
			t.Fatal("documento ilegible sin error")
		}
		if n, err := RecordPending(v, "app", task, "", pendingDate); err == nil || n != 0 || pendingDocument(t, v) != data {
			t.Fatalf("alta con documento ilegible: %d, %v", n, err)
		}
	}
}
