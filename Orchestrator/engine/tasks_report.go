package orchestrator

// bf stats --tasks: lee los eventos task_closed de la telemetría (el último de
// cada WorkItem, porque una tarea reabierta con bf resume puede cerrarse otra
// vez) y resume retrabajo, etapa final, ruta del gate, duración y coste.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"text/tabwriter"
)

// TasksReport resume las tareas cerradas.
type TasksReport struct {
	Tasks            []TaskClosed   `json:"tasks"`
	ByStage          map[string]int `json:"by_stage"`
	Finished         int            `json:"finished"`      // tareas no abandonadas (integradas, abortadas, escaladas)
	WithRework       int            `json:"with_rework"`   // de ellas, con retrabajo
	CostReported     float64        `json:"cost_reported"` // suma de cost_usd (solo lo informado)
	CostEstimatedUSD float64        `json:"cost_estimated_usd,omitempty"`
	Partial          int            `json:"partial"` // tareas con llamadas sin coste informado
}

// TaskStats lee los task_closed de la telemetría (filtrando por proyecto si se da).
func TaskStats(telemetry, project string) (TasksReport, error) {
	rep := TasksReport{ByStage: map[string]int{}}
	f, err := os.Open(telemetry)
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil
		}
		return rep, err
	}
	defer f.Close()
	last := map[string]TaskClosed{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)
	for sc.Scan() {
		var tc TaskClosed
		if json.Unmarshal(sc.Bytes(), &tc) != nil || tc.Event != EventTaskClosed {
			continue
		}
		if project != "" && tc.TargetRepo != project {
			continue
		}
		k := tc.TargetRepo + "/" + tc.WorkItemID
		if _, seen := last[k]; !seen {
			order = append(order, k)
		}
		last[k] = tc
	}
	if err := sc.Err(); err != nil {
		return rep, err
	}
	for _, k := range order {
		tc := last[k]
		rep.Tasks = append(rep.Tasks, tc)
		rep.ByStage[tc.FinalStage]++
		rep.CostReported += tc.CostUSD
		rep.CostEstimatedUSD += tc.CostEstimatedUSD
		if tc.CostSource != CostReported {
			rep.Partial++
		}
		if tc.FinalStage != StageAbandoned {
			rep.Finished++
			if tc.HadRework {
				rep.WithRework++
			}
		}
	}
	sort.SliceStable(rep.Tasks, func(i, j int) bool { return rep.Tasks[i].Timestamp < rep.Tasks[j].Timestamp })
	return rep, nil
}

// PrintTasksReport escribe el informe como tabla.
func PrintTasksReport(w io.Writer, rep TasksReport) {
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROYECTO\tWORK-ITEM\tETAPA FINAL\tGATE\tHORAS\tQA\tCICLOS\tRETRABAJO\tCOSTE USD")
	for _, t := range rep.Tasks {
		rework := "no"
		if t.HadRework {
			rework = "sí"
		}
		cost := fmt.Sprintf("%.2f", t.CostUSD) + estimatedCostSuffix(t.CostEstimatedUSD)
		if t.CostSource != CostReported {
			cost += fmt.Sprintf(" (+%d sin coste)", t.UnpricedCalls)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.1f\t%d\t%d\t%s\t%s\n", t.TargetRepo, t.WorkItemID, t.FinalStage, t.GateRoute,
			float64(t.DurationSec)/3600, t.QAAttempts, t.ReviewCycles, rework, cost)
	}
	tw.Flush()
	stages := make([]string, 0, len(rep.ByStage))
	for s := range rep.ByStage {
		stages = append(stages, s)
	}
	sort.Strings(stages)
	fmt.Fprintf(w, "\nTOTAL: %d tarea(s) cerradas ·", len(rep.Tasks))
	for _, s := range stages {
		fmt.Fprintf(w, " %s %d", s, rep.ByStage[s])
	}
	rate := "—"
	if rep.Finished > 0 {
		rate = fmt.Sprintf("%.0f %%", 100*float64(rep.WithRework)/float64(rep.Finished))
	}
	fmt.Fprintf(w, "\nRETRABAJO: %d de %d terminadas (%s; sin contar abandonadas) · COSTE informado: %.2f USD%s",
		rep.WithRework, rep.Finished, rate, rep.CostReported, estimatedCostSuffix(rep.CostEstimatedUSD))
	if rep.Partial > 0 {
		fmt.Fprintf(w, " (%d tarea(s) con llamadas sin coste informado)", rep.Partial)
	}
	fmt.Fprintln(w)
}
