package approver

import "testing"

func TestAuditRepeatKeepsOutcome(t *testing.T) {
	t.Parallel()
	task, _, vault := fixture(t, map[string]string{"src/demo.go": "package demo\n"})
	panel(t, task, vault, map[string]string{"quality": "- [P3] src/demo.go:1 — ejemplo de estilo — nombre del paquete"})
	d, err := Decide(task, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	id := d.Notes[0].ID
	if _, err = RecordOutcome(task, id, OutcomeIntentional, "Nombre acordado por el equipo", now); err != nil {
		t.Fatal(err)
	}
	if _, err = Decide(task, 0, now); err != nil {
		t.Fatal(err)
	}
	got := ledgerOfTask(t, task).Items[0]
	if got.Outcome != OutcomeIntentional {
		t.Fatalf("resultado tras repetir: %q; evidencia: %q", got.Outcome, got.Evidence)
	}
}
