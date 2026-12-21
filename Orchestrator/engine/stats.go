package orchestrator

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"text/tabwriter"
)

type statRow struct {
	Calls, In, Out, CacheRead, CacheWrite, Reasoning, Quota, Errors int
	Cost, CostEstimatedUSD                                          float64
	DurationMs                                                      int64
}

func (s *statRow) add(ev map[string]any) {
	num := func(k string) int { f, _ := ev[k].(float64); return int(f) }
	s.Calls++
	s.In += num("tokens_in")
	s.Out += num("tokens_out")
	s.CacheRead += num("tokens_cache_read")
	s.CacheWrite += num("tokens_cache_write")
	s.Reasoning += num("tokens_reasoning")
	s.Cost += evNum(ev, "cost_usd")
	s.CostEstimatedUSD += evNum(ev, "cost_estimated_usd")
	if d, ok := ev["duration_ms"].(float64); ok {
		s.DurationMs += int64(d)
	}
	switch ev["outcome"] {
	case "quota":
		s.Quota++
	case "error":
		s.Errors++
	}
}

func estimatedCostSuffix(usd float64) string {
	if usd > 0 {
		return fmt.Sprintf(" (+ ~%.4f USD estimados)", usd)
	}
	return ""
}

// Stats resume el consumo de los agentes registrado en events.jsonl: por
// proveedor/modelo y por rol. Con project, solo los eventos de ese proyecto.
func Stats(path, project string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	byAgent, byRole := map[string]*statRow{}, map[string]*statRow{}
	var total statRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		var ev map[string]any
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if p, _ := ev["project"].(string); project != "" && p != project {
			continue
		}
		role, _ := ev["role"].(string)
		if role == "" {
			// Eventos anteriores al registro de tokens: el rol iba en «stage».
			if st, _ := ev["stage"].(string); isRole(st) {
				role = st
			} else {
				continue // eventos de los motores, no de agentes
			}
		}
		actor, _ := ev["actor"].(string)
		if m, _ := ev["model"].(string); m != "" {
			actor += " (" + m + ")"
		}
		for _, x := range []struct {
			m map[string]*statRow
			k string
		}{{byAgent, actor}, {byRole, role}} {
			if x.m[x.k] == nil {
				x.m[x.k] = &statRow{}
			}
			x.m[x.k].add(ev)
		}
		total.add(ev)
	}
	print := func(title string, m map[string]*statRow) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return m[keys[i]].In+m[keys[i]].Out > m[keys[j]].In+m[keys[j]].Out })
		tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
		fmt.Fprintf(tw, "%s\tllamadas\tentrada\tsalida\tcaché leída\trazonamiento\tcoste USD\tminutos\tcuota/errores\n", title)
		for _, k := range keys {
			r := m[k]
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%.4f%s\t%.1f\t%d/%d\n", k, r.Calls, r.In, r.Out, r.CacheRead, r.Reasoning,
				r.Cost, estimatedCostSuffix(r.CostEstimatedUSD), float64(r.DurationMs)/60000, r.Quota, r.Errors)
		}
		tw.Flush()
		fmt.Fprintln(w)
	}
	print("AGENTE", byAgent)
	print("ROL", byRole)
	fmt.Fprintf(w, "TOTAL: %d llamadas · %d tokens de entrada · %d de salida · %d de caché leída · %.4f USD informados%s (solo claude informa coste)\n",
		total.Calls, total.In, total.Out, total.CacheRead, total.Cost, estimatedCostSuffix(total.CostEstimatedUSD))
	return sc.Err()
}

func isRole(s string) bool {
	for _, r := range RequiredRoles {
		if r == s {
			return true
		}
	}
	return false
}
