package reviewers

import (
	"fmt"
	"sort"
	"strings"
)

// BCSX-R25: Revisión por trozos de un diff grande

// Revisión por trozos (idea adaptada de pr-agent, MIT: get_pr_multi_diffs y
// review_merge): un diff que no cabe en packet.md se reparte por archivos en
// trozos; cada revisor hace una pasada por trozo y sus respuestas se funden
// en un solo informe con MergeChunkReports.
const (
	MaxChunkBytes = 120 * 1024 // tamaño máximo de un trozo
	MaxChunks     = 8          // por encima, no se trocea: se revisa en el worktree
)

// SplitDiff reparte un diff por archivos («diff --git …») en trozos de hasta
// max bytes, en orden. Un archivo más grande que max va solo en su trozo.
func SplitDiff(diff string, max int) []string {
	var files []string
	rest := diff
	for rest != "" {
		i := strings.Index(rest[1:], "\ndiff --git ")
		if i < 0 {
			files = append(files, rest)
			break
		}
		files = append(files, rest[:i+1])
		rest = rest[i+2:]
	}
	var out []string
	var cur strings.Builder
	for _, f := range files {
		f = strings.TrimRight(f, "\n")
		if cur.Len() > 0 && cur.Len()+1+len(f) > max {
			out = append(out, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(f)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// MergeChunkReports funde las respuestas de un revisor a cada trozo en un
// informe con el formato de _formato.md. Reglas: si todas son LGTM, el
// informe es LGTM; si no, los hallazgos de todas (sin repetir, de más a menos
// grave, con sus líneas de detalle) y ningún LGTM. Los bloques «Para la
// persona» se unen respetando sus límites. Cada respuesta debe ser válida.
func MergeChunkReports(parts []string) (string, error) {
	type block struct {
		sev  int
		text string
	}
	var blocks []block
	seen := map[string]bool{}
	var humans []Report
	for i, p := range parts {
		verdict, _, human, err := ParseReportFull(p)
		if err != nil {
			return "", fmt.Errorf("trozo %d: %w", i+1, err)
		}
		if human != nil {
			humans = append(humans, Report{Reviewer: fmt.Sprint(i), Human: human})
		}
		if verdict == VerdictLGTM {
			continue
		}
		var cur []string
		flush := func() {
			if len(cur) == 0 {
				return
			}
			if !seen[cur[0]] {
				seen[cur[0]] = true
				m := reFinding.FindStringSubmatch(strings.TrimRight(cur[0], " "))
				blocks = append(blocks, block{sev: int(m[1][1] - '0'), text: strings.Join(cur, "\n")})
			}
			cur = nil
		}
		for _, l := range strings.Split(strings.ReplaceAll(p, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(l) == HumanHeading {
				break
			}
			switch {
			case strings.TrimSpace(l) == "":
			case strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t"):
				cur = append(cur, l)
			default:
				flush()
				cur = []string{l}
			}
		}
		flush()
	}
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].sev < blocks[j].sev })
	var b strings.Builder
	if len(blocks) == 0 {
		b.WriteString(lgtmLine + "\n")
	}
	for _, bl := range blocks {
		b.WriteString(bl.text + "\n")
	}
	if h := mergeHuman(humans); h != nil {
		b.WriteString("\n" + h.Text())
	}
	return b.String(), nil
}

func mergeHuman(reps []Report) *Human {
	if len(reps) == 0 {
		return nil
	}
	m := MergeBrief(reps)
	// Dropped no se propaga: Text() no lo escribe y Submit vuelve a leer el
	// informe fundido. Los descartes de cada trozo se pierden al fundir (son
	// solo un recuento informativo); sin entradas válidas no hay bloque.
	h := &Human{Effort: m.Effort, Priority: m.Priority, Failures: m.Failures, FTD: m.FTD}
	if h.empty() {
		return nil
	}
	if len(h.Priority) > MaxPriorityFiles {
		h.Priority = h.Priority[:MaxPriorityFiles]
	}
	if len(h.Failures) > MaxFailureModes {
		h.Failures = h.Failures[:MaxFailureModes]
	}
	// Un punto del documento juzgado en varios trozos: gana el estado más
	// grave (no cumple > persona > cumple).
	rank := map[string]int{FTDNotMet: 0, FTDNeedsHum: 1, FTDMet: 2}
	var ftd []FTDItem
	idx := map[string]int{}
	for _, f := range h.FTD {
		if i, ok := idx[f.Item]; ok {
			if rank[f.Status] < rank[ftd[i].Status] {
				ftd[i].Status = f.Status
			}
			continue
		}
		idx[f.Item] = len(ftd)
		ftd = append(ftd, f)
	}
	if len(ftd) > MaxFTDItems {
		ftd = ftd[:MaxFTDItems]
	}
	h.FTD = ftd
	return h
}

// Text devuelve el bloque «Para la persona» en el formato del informe.
func (h *Human) Text() string {
	var b strings.Builder
	b.WriteString(HumanHeading + "\n")
	if len(h.Priority) > 0 {
		fmt.Fprintf(&b, "- prioridad: %s\n", strings.Join(h.Priority, ", "))
	}
	if h.Effort > 0 {
		fmt.Fprintf(&b, "- esfuerzo: %d\n", h.Effort)
	}
	for _, f := range h.Failures {
		fmt.Fprintf(&b, "- fallo: %s — %s — %s — %s\n", f.What, f.Where, f.Trigger, f.Detected)
	}
	for _, f := range h.FTD {
		fmt.Fprintf(&b, "- ftd: %s — %s\n", f.Status, f.Item)
	}
	return b.String()
}
