package orchestrator

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestEstimatedCostAcrossTaskClosures(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	r := run{
		o: Options{
			Project: "demo", Telemetry: tel, Now: time.Now, Log: &bytes.Buffer{},
			Pricing: map[string]ModelPricing{"demo-*": {InputPerM: 2}},
		},
		res: Result{WorkItem: "WI-1.md", Stage: StageAborted},
	}
	// La primera llamada queda en el cierre inicial y en el de la tarea reabierta.
	estimated := usageAgent{MockAgent: MockAgent{ID: "codex"}, usage: Usage{Model: "DEMO-A", Input: 125_000}}
	if _, err := r.invoke(t.Context(), "chef", estimated, AgentRequest{}); err != nil {
		t.Fatal(err)
	}
	r.closeTask()

	r.res.Stage = StageIntegrated
	reported := usageAgent{MockAgent: MockAgent{ID: "claude"}, usage: Usage{Model: "demo-b", Input: 100_000, CostUSD: 1.5}}
	if _, err := r.invoke(t.Context(), "spec", reported, AgentRequest{}); err != nil {
		t.Fatal(err)
	}
	r.closeTask()

	var stats, tasks bytes.Buffer
	if err := Stats(tel, r.o.Project, &stats); err != nil {
		t.Fatal(err)
	}
	checkCostLine(t, stats.String(), "TOTAL:", "1.5000 USD informados (+ ~0.2500 USD estimados)")
	rep, err := TaskStats(tel, r.o.Project)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tasks) != 1 || rep.Tasks[0].FinalStage != StageIntegrated || rep.Partial != 1 {
		t.Fatalf("cierre tras reabrir la tarea: %+v", rep)
	}
	PrintTasksReport(&tasks, rep)
	checkCostLine(t, tasks.String(), "demo", "1.50 (+ ~0.2500 USD estimados) (+1 sin coste)")
	checkCostLine(t, tasks.String(), "RETRABAJO:", "COSTE informado: 1.50 USD (+ ~0.2500 USD estimados)")
}

func TestReportsWithoutEstimatedCost(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	appendEvent(tel, map[string]any{"role": "chef", "actor": "claude", "cost_usd": 1.25})
	EmitTaskClosed(tel, TaskClosed{Event: EventTaskClosed, TargetRepo: "p", WorkItemID: "WI-1",
		FinalStage: StageIntegrated, GateRoute: GateRouteFast, CostUSD: 1.25, CostSource: CostReported})
	var stats, tasks bytes.Buffer
	if err := Stats(tel, "", &stats); err != nil {
		t.Fatal(err)
	}
	rep, err := TaskStats(tel, "")
	if err != nil {
		t.Fatal(err)
	}
	PrintTasksReport(&tasks, rep)
	const wantStats = `AGENTE  llamadas  entrada  salida  caché leída  razonamiento  coste USD  minutos  cuota/errores
claude  1         0        0       0            0             1.2500     0.0      0/0

ROL   llamadas  entrada  salida  caché leída  razonamiento  coste USD  minutos  cuota/errores
chef  1         0        0       0            0             1.2500     0.0      0/0

TOTAL: 1 llamadas · 0 tokens de entrada · 0 de salida · 0 de caché leída · 1.2500 USD informados (solo claude informa coste)
`
	const wantTasks = `PROYECTO  WORK-ITEM  ETAPA FINAL  GATE        HORAS  QA  CICLOS  RETRABAJO  COSTE USD
p         WI-1       integrated   fast_track  0.0    0   0       no         1.25

TOTAL: 1 tarea(s) cerradas · integrated 1
RETRABAJO: 0 de 1 terminadas (0 %; sin contar abandonadas) · COSTE informado: 1.25 USD
`
	if stats.String() != wantStats || tasks.String() != wantTasks {
		t.Fatalf("cambió la salida sin estimaciones:\n%s\n%s", stats.String(), tasks.String())
	}
}

func TestStatsEstimatedCost(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	appendEvent(tel, map[string]any{"role": "chef", "actor": "codex", "cost_estimated_usd": 0.125})
	appendEvent(tel, map[string]any{"role": "chef", "actor": "codex", "cost_estimated_usd": 0.25})
	appendEvent(tel, map[string]any{"role": "chef", "actor": "agy", "cost_estimated_usd": 0.5})
	appendEvent(tel, map[string]any{"role": "spec", "actor": "claude", "cost_usd": 1.25})
	var buf bytes.Buffer
	if err := Stats(tel, "", &buf); err != nil {
		t.Fatal(err)
	}
	checkCostLine(t, buf.String(), "codex", "0.0000 (+ ~0.3750 USD estimados)")
	checkCostLine(t, buf.String(), "agy", "0.0000 (+ ~0.5000 USD estimados)")
	checkCostLine(t, buf.String(), "chef", "0.0000 (+ ~0.8750 USD estimados)")
	checkCostLine(t, buf.String(), "TOTAL:", "1.2500 USD informados (+ ~0.8750 USD estimados)")
	if strings.Count(buf.String(), "estimad") != 4 {
		t.Errorf("estimaciones inesperadas en stats:\n%s", buf.String())
	}
}

func TestPrintTasksReportEstimatedCost(t *testing.T) {
	t.Parallel()
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	lines := []string{
		`{"event":"task_closed","work_item_id":"WI-1","cost_estimated_usd":9}`,
		`{"event":"task_closed","work_item_id":"WI-1","cost_usd":1.25,"cost_estimated_usd":0.125,"cost_source":"partial","unpriced_calls":1}`,
		`{"event":"task_closed","work_item_id":"WI-2","cost_estimated_usd":0.25,"cost_source":"partial","unpriced_calls":2}`,
		`{"event":"task_closed","work_item_id":"WI-3","cost_usd":2,"cost_source":"reported"}`,
	}
	if err := os.WriteFile(tel, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := TaskStats(tel, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.CostReported != 3.25 || rep.CostEstimatedUSD != 0.375 || rep.Partial != 2 {
		t.Fatalf("totales del último cierre de cada tarea: %+v", rep)
	}
	var buf bytes.Buffer
	PrintTasksReport(&buf, rep)
	checkCostLine(t, buf.String(), "WI-1", "1.25 (+ ~0.1250 USD estimados) (+1 sin coste)")
	checkCostLine(t, buf.String(), "WI-2", "0.00 (+ ~0.2500 USD estimados) (+2 sin coste)")
	checkCostLine(t, buf.String(), "RETRABAJO:", "COSTE informado: 3.25 USD (+ ~0.3750 USD estimados)")
	if strings.Count(buf.String(), "estimad") != 3 {
		t.Errorf("estimaciones inesperadas por tarea:\n%s", buf.String())
	}
}

func checkCostLine(t *testing.T, report, prefix, want string) {
	t.Helper()
	for line := range strings.Lines(report) {
		if strings.HasPrefix(strings.TrimSpace(line), prefix+" ") && strings.Contains(line, want) {
			return
		}
	}
	t.Errorf("falta %q en la fila %q:\n%s", want, prefix, report)
}
