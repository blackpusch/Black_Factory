package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummarizeTaskFromTelemetry(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	lines := []string{
		`{"ts":"2026-12-11T10:00:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"1_Intake","actor":"intake","outcome":"FTD"}`,
		`{"ts":"2026-12-11T10:01:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"chef","role":"chef","family":"openai","model":"gpt","outcome":"ok","tokens_in":1000,"tokens_out":200,"tokens_cache_read":500,"cost_usd":0}`,
		`{"ts":"2026-12-11T10:02:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"GengiSWAP","actor":"autor","outcome":"RETRY","qa_passed":false}`,
		`{"ts":"2026-12-11T10:03:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"GengiSWAP","actor":"autor","outcome":"GO_NEXT","qa_passed":true}`,
		`{"ts":"2026-12-11T10:04:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"reviewer:security","role":"reviewer:security","family":"anthropic","model":"opus","outcome":"ok","tokens_in":8,"tokens_out":300,"tokens_cache_read":70000,"tokens_cache_write":2000,"cost_usd":0.12345}`,
		`{"ts":"2026-12-11T10:04:30-03:00","project":"the-game","work_item":"WI-1.md","stage":"chef","role":"chef","family":"openai","model":"gpt","outcome":"quota","cost_usd":0}`,
		`{"ts":"2026-12-11T10:05:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"5_Cycle_Approver","actor":"cycle","outcome":"APPROVE","cycle":1}`,
		`{"ts":"2026-12-11T10:06:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"6_Filtro_de_Riesgo","actor":"gate","outcome":"HITL"}`,
		// Otra tarea, otro proyecto y un cierre previo: no cuentan.
		`{"ts":"2026-12-10T10:00:00-03:00","project":"the-game","work_item":"WI-2.md","stage":"chef","model":"x","tokens_in":999999}`,
		`{"ts":"2026-12-09T10:00:00-03:00","project":"otro","work_item":"WI-1.md","stage":"chef","model":"x","tokens_in":999999}`,
		`{"ts":"2026-12-11T09:00:00-03:00","project":"the-game","work_item":"WI-1.md","stage":"task_closed","event":"task_closed"}`,
		`no es json`,
	}
	if err := os.WriteFile(tel, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now, _ := time.Parse(time.RFC3339, "2026-12-11T10:10:00-03:00")
	tc := SummarizeTask(tel, "the-game", "/x/wi/WI-1.md", StageIntegrated, 0, now)
	want := TaskClosed{
		Event: EventTaskClosed, Timestamp: "2026-12-11T13:10:00Z", WorkItemID: "WI-1", TargetRepo: "the-game",
		FinalStage: StageIntegrated, GateRoute: GateRouteHuman, DurationSec: 600, QAAttempts: 2, ReviewCycles: 1, HadRework: true,
		TotalTokens: TaskTokens{Input: 1000 + 500 + 8 + 70000 + 2000, Output: 500}, CostUSD: 0.1235, CostSource: CostPartial, UnpricedCalls: 1,
		TS: now.Format(time.RFC3339), Project: "the-game", WorkItem: "WI-1.md", Stage: EventTaskClosed,
	}
	if tc != want {
		t.Fatalf("resumen:\n got %+v\nwant %+v", tc, want)
	}

	// Sin telemetría: resumen vacío pero válido, sin gate y sin retrabajo.
	empty := SummarizeTask(filepath.Join(t.TempDir(), "no-existe.jsonl"), "p", "WI-9.md", StageAborted, 0, now)
	if empty.GateRoute != GateRouteNone || empty.HadRework || empty.CostSource != CostReported || empty.DurationSec != 0 {
		t.Fatalf("resumen sin telemetría: %+v", empty)
	}
}
