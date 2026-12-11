package orchestrator

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskStatsLastClosurePerWorkItem(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	lines := []string{
		`{"event":"task_closed","timestamp":"2026-12-10T10:00:00Z","work_item_id":"WI-1","target_repo":"g","final_stage":"aborted","had_rework":true,"cost_usd":1,"cost_source":"reported"}`,
		`{"ts":"x","stage":"chef","model":"m"}`,
		`{"event":"task_closed","timestamp":"2026-12-10T11:00:00Z","work_item_id":"WI-2","target_repo":"g","final_stage":"integrated","had_rework":false,"cost_usd":2,"cost_source":"partial","unpriced_calls":3}`,
		`{"event":"task_closed","timestamp":"2026-12-10T12:00:00Z","work_item_id":"WI-3","target_repo":"g","final_stage":"abandoned","had_rework":true,"cost_usd":0.5,"cost_source":"reported"}`,
		// WI-1 reabierta y cerrada otra vez: vale este último cierre.
		`{"event":"task_closed","timestamp":"2026-12-11T09:00:00Z","work_item_id":"WI-1","target_repo":"g","final_stage":"integrated","had_rework":true,"cost_usd":3,"cost_source":"reported"}`,
		`{"event":"task_closed","timestamp":"2026-12-11T10:00:00Z","work_item_id":"WI-9","target_repo":"otro","final_stage":"integrated","cost_source":"reported"}`,
	}
	os.WriteFile(tel, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	rep, err := TaskStats(tel, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tasks) != 3 || rep.ByStage[StageIntegrated] != 2 || rep.ByStage[StageAborted] != 0 || rep.ByStage[StageAbandoned] != 1 {
		t.Fatalf("último cierre por WorkItem y filtro por proyecto: %+v", rep)
	}
	if rep.Finished != 2 || rep.WithRework != 1 || rep.CostReported != 5.5 || rep.Partial != 1 {
		t.Fatalf("totales: %+v", rep)
	}
	var buf bytes.Buffer
	PrintTasksReport(&buf, rep)
	if !strings.Contains(buf.String(), "RETRABAJO: 1 de 2 terminadas (50 %") || !strings.Contains(buf.String(), "(+3 sin coste)") {
		t.Fatalf("informe:\n%s", buf.String())
	}
	if empty, err := TaskStats(filepath.Join(t.TempDir(), "no.jsonl"), ""); err != nil || len(empty.Tasks) != 0 {
		t.Fatalf("sin telemetría: %+v %v", empty, err)
	}
}
