package orchestrator

// Evento de cierre por tarea (task_closed): un resumen determinista, sin LLM,
// de todo el ciclo de vida de un WorkItem. Se calcula releyendo la telemetría de
// la factoría, así abarca también las corridas anteriores de bf resume (aunque
// fueran otros procesos u otros días).
//
// Una tarea abortada o escalada puede reabrirse con bf resume y volver a
// cerrarse: entonces hay más de un task_closed para el mismo WorkItem y vale el
// último.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	riskgate "blackfactory/riskgate"
)

// EventTaskClosed es el valor de «event» (y de «stage») del evento de cierre.
const EventTaskClosed = "task_closed"

// Etapas finales que cierran una tarea. StageAbandoned no la produce la
// tubería: la asigna quien da por abandonada una corrida detenida.
const StageAbandoned = "abandoned"

// closingStages: etapas en las que Run/Resume emiten task_closed.
var closingStages = map[string]bool{StageIntegrated: true, StageAborted: true, StageEscalated: true, StageShortPR: true}

// Valores de gate_route.
const (
	GateRouteFast  = "fast_track"
	GateRouteHuman = "human_review"
	GateRouteNone  = "none" // la tarea no llegó al filtro de riesgo
)

// Valores de cost_source.
const (
	CostReported = "reported" // todas las llamadas informaron su coste
	CostPartial  = "partial"  // hubo llamadas sin coste informado (unpriced_calls)
)

// TaskTokens suma los tokens de todas las llamadas a agentes de la tarea.
// Input incluye la caché leída y escrita (en Claude casi toda la entrada va por
// caché); Output es la salida informada por el proveedor.
type TaskTokens struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
}

// TaskClosed es el evento de cierre por tarea.
type TaskClosed struct {
	Event            string     `json:"event"`
	Timestamp        string     `json:"timestamp"`
	WorkItemID       string     `json:"work_item_id"`
	TargetRepo       string     `json:"target_repo"`
	FinalStage       string     `json:"final_stage"`
	GateRoute        string     `json:"gate_route"`
	DurationSec      int64      `json:"duration_sec"`
	QAAttempts       int        `json:"qa_attempts"`
	ReviewCycles     int        `json:"review_cycles"`
	HadRework        bool       `json:"had_rework"`
	TotalTokens      TaskTokens `json:"total_tokens"`
	CostUSD          float64    `json:"cost_usd"`
	CostEstimatedUSD float64    `json:"cost_estimated_usd,omitempty"`
	CostSource       string     `json:"cost_source"`
	UnpricedCalls    int        `json:"unpriced_calls"`
	// Campos comunes al resto de la telemetría (filtros por proyecto y tarea).
	TS       string `json:"ts"`
	Project  string `json:"project"`
	WorkItem string `json:"work_item"`
	Stage    string `json:"stage"`
}

// SummarizeTask calcula el resumen de cierre de workItem (nombre del archivo
// WI-….md) en project leyendo la telemetría. cycles es el número de ciclos que
// conoce la corrida (se usa si la telemetría registra menos).
func SummarizeTask(telemetry, project, workItem, finalStage string, cycles int, now time.Time) TaskClosed {
	wi := filepath.Base(workItem)
	tc := TaskClosed{
		Event: EventTaskClosed, Timestamp: now.UTC().Format(time.RFC3339),
		WorkItemID: strings.TrimSuffix(wi, ".md"), TargetRepo: project, FinalStage: finalStage,
		GateRoute: GateRouteNone, ReviewCycles: cycles, CostSource: CostReported,
		TS: now.Format(time.RFC3339), Project: project, WorkItem: wi, Stage: EventTaskClosed,
	}
	var first time.Time
	qaFailed := false
	if f, err := os.Open(telemetry); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)
		for sc.Scan() {
			var ev map[string]any
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			if evStr(ev, "work_item") != wi || evStr(ev, "project") != project || evStr(ev, "stage") == EventTaskClosed {
				continue
			}
			if t, err := time.Parse(time.RFC3339, evStr(ev, "ts")); err == nil && (first.IsZero() || t.Before(first)) {
				first = t
			}
			switch evStr(ev, "stage") {
			case "GengiSWAP":
				if qa, ok := ev["qa_passed"].(bool); ok {
					tc.QAAttempts++
					qaFailed = qaFailed || !qa
				}
			case "5_Cycle_Approver":
				if c := int(evNum(ev, "cycle")); c > tc.ReviewCycles {
					tc.ReviewCycles = c
				}
			case "6_Filtro_de_Riesgo":
				if evStr(ev, "actor") == "gate" {
					switch evStr(ev, "outcome") {
					case riskgate.RouteFast:
						tc.GateRoute = GateRouteFast
					case riskgate.RouteHITL:
						tc.GateRoute = GateRouteHuman
					}
				}
			}
			if _, isAgent := ev["model"]; isAgent {
				tc.TotalTokens.Input += int64(evNum(ev, "tokens_in") + evNum(ev, "tokens_cache_read") + evNum(ev, "tokens_cache_write"))
				tc.TotalTokens.Output += int64(evNum(ev, "tokens_out"))
				cost := evNum(ev, "cost_usd")
				tc.CostUSD += cost
				tc.CostEstimatedUSD += evNum(ev, "cost_estimated_usd")
				if cost == 0 && evStr(ev, "outcome") == "ok" {
					tc.UnpricedCalls++
				}
			}
		}
	}
	if tc.UnpricedCalls > 0 {
		tc.CostSource = CostPartial
	}
	tc.CostUSD = roundCostUSD(tc.CostUSD)
	tc.CostEstimatedUSD = roundCostUSD(tc.CostEstimatedUSD)
	if !first.IsZero() && now.After(first) {
		tc.DurationSec = int64(now.Sub(first).Seconds())
	}
	tc.HadRework = qaFailed || tc.ReviewCycles > 1
	return tc
}

func roundCostUSD(cost float64) float64 {
	return float64(int64(cost*10000+0.5)) / 10000
}

// EmitTaskClosed añade el evento de cierre a la telemetría (nunca falla la tubería).
func EmitTaskClosed(telemetry string, tc TaskClosed) {
	js, err := json.Marshal(tc)
	if err != nil {
		return
	}
	var ev map[string]any
	if json.Unmarshal(js, &ev) != nil {
		return
	}
	appendEvent(telemetry, ev)
}

// closeTask emite task_closed si la corrida terminó en una etapa de cierre.
func (r *run) closeTask() {
	if r == nil || !closingStages[r.res.Stage] || strings.TrimSpace(r.res.WorkItem) == "" {
		return
	}
	EmitTaskClosed(r.o.Telemetry, SummarizeTask(r.o.Telemetry, r.o.Project, r.res.WorkItem, r.res.Stage, r.res.Cycles, r.o.Now()))
}

func evStr(ev map[string]any, k string) string { v, _ := ev[k].(string); return v }

func evNum(ev map[string]any, k string) float64 { v, _ := ev[k].(float64); return v }
