package builder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

// EvidenceResult resume lo aplicado al documento.
type EvidenceResult struct {
	Doc        string   `json:"doc"`
	Marked     []string `json:"marked"`      // tareas marcadas [x] en esta ejecución
	Pending    []string `json:"pending"`     // chunks del manifiesto aún no DONE
	TaskStatus string   `json:"task_status"` // estado global de la tarea gengis
}

// resolved agrupa los chunks de gengis que realizan un chunk del manifiesto:
// él mismo o, tras un RESPLIT_CHUNK, los subchunks que lo sustituyeron.
type resolved struct {
	mc     ManifestChunk
	chunks []ring.Chunk
}

var reReplan = regexp.MustCompile(`^Chunks afectados: (\S+) → ([^|]+?)\s*(\||$)`)

// replanLineage reconstruye, desde los eventos REPLAN que registra gengis en
// cada RESPLIT_CHUNK, qué subchunks sustituyeron a cada chunk.
func replanLineage(st ring.State) map[string][]string {
	lin := map[string][]string{}
	for _, ev := range st.Events {
		if ev.Kind != "REPLAN" {
			continue
		}
		m := reReplan.FindStringSubmatch(ev.Detail)
		if m == nil {
			continue
		}
		for _, id := range strings.Split(m[2], ",") {
			if id = strings.TrimSpace(id); id != "" {
				lin[m[1]] = append(lin[m[1]], id)
			}
		}
	}
	return lin
}

// resolveChunks agrupa, para cada chunk del manifiesto, los chunks de gengis
// que lo realizan: él mismo o, tras uno o varios RESPLIT_CHUNK (también
// anidados o contiguos), sus subchunks según el linaje de los eventos REPLAN.
// Sin eventos (estados antiguos), usa los subchunks cuyo ID empieza por el
// del chunk sustituido.
func resolveChunks(man Manifest, st ring.State) ([]resolved, error) {
	byID := map[string]ring.Chunk{}
	pos := map[string]int{}
	for i, c := range st.Chunks {
		byID[c.ID] = c
		pos[c.ID] = i
	}
	lastUsed := -1
	replaced := map[string]bool{}
	for _, c := range st.Replaced {
		replaced[c.ID] = true
	}
	inMan := map[string]bool{}
	for _, mc := range man.Chunks {
		inMan[mc.ID] = true
	}
	lin := replanLineage(st)
	used := map[string]bool{}
	var expand func(id string, depth int) ([]string, error)
	expand = func(id string, depth int) ([]string, error) {
		if depth > 32 {
			return nil, fmt.Errorf("linaje de RESPLIT demasiado profundo o cíclico en %s", id)
		}
		if _, ok := byID[id]; ok && !replaced[id] {
			return []string{id}, nil
		}
		if !replaced[id] {
			return nil, fmt.Errorf("el chunk %s no está en .ring/state.json", id)
		}
		kids := lin[id]
		if len(kids) == 0 {
			for _, c := range st.Chunks {
				if !inMan[c.ID] && !used[c.ID] && strings.HasPrefix(c.ID, id) {
					kids = append(kids, c.ID)
				}
			}
		}
		if len(kids) == 0 {
			// Último recurso: el bloque contiguo de subchunks tras lo ya agrupado.
			for i := lastUsed + 1; i < len(st.Chunks); i++ {
				c := st.Chunks[i]
				if inMan[c.ID] || used[c.ID] {
					if len(kids) > 0 {
						break
					}
					continue
				}
				kids = append(kids, c.ID)
			}
		}
		if len(kids) == 0 {
			return nil, fmt.Errorf("%s fue sustituido (RESPLIT) pero no se encuentran sus subchunks en state.json", id)
		}
		var out []string
		for _, k := range kids {
			ids, err := expand(k, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, ids...)
		}
		return out, nil
	}
	var out []resolved
	for _, mc := range man.Chunks {
		if _, ok := byID[mc.ID]; !ok && !replaced[mc.ID] {
			return nil, fmt.Errorf("el chunk %s de build.json no está en .ring/state.json: la tarea no corresponde a este manifiesto", mc.ID)
		}
		ids, err := expand(mc.ID, 0)
		if err != nil {
			return nil, err
		}
		r := resolved{mc: mc}
		for _, id := range ids {
			if used[id] {
				return nil, fmt.Errorf("el subchunk %s aparece en el linaje de dos chunks", id)
			}
			used[id] = true
			if pos[id] > lastUsed {
				lastUsed = pos[id]
			}
			r.chunks = append(r.chunks, byID[id])
		}
		out = append(out, r)
	}
	return out, nil
}

func (r resolved) done() bool {
	for _, c := range r.chunks {
		if c.Status != ring.StatusDone || len(c.Attempts) == 0 {
			return false
		}
	}
	return true
}

// evidenceWithHome sustituye la carpeta personal en las líneas ya formateadas.
func evidenceWithHome(lines []string, home string) []string {
	home = strings.TrimRight(home, `/\`)
	if home == "" || filepath.Dir(home) == home || (len(home) == 2 && home[1] == ':') {
		return lines
	}
	// La comilla invertida delimita el comando en Markdown. Comprueba también
	// el inicio para no ocultar a G4 parte de una ruta ajena.
	const delimiters = " \t\r\n\"'`|;&<>"
	for i, line := range lines {
		var out strings.Builder
		for {
			before, after, found := strings.Cut(line, home)
			if !found {
				break
			}
			start := out.Len() == 0
			if before != "" {
				start = strings.IndexByte(delimiters+"(=:", before[len(before)-1]) >= 0
			}
			end := after == "" || strings.IndexByte(delimiters+")/\\", after[0]) >= 0
			out.WriteString(before)
			if start && end {
				out.WriteString("$HOME")
			} else {
				out.WriteString(home)
			}
			line = after
		}
		if out.Len() > 0 {
			out.WriteString(line)
			lines[i] = out.String()
		}
	}
	return lines
}

// Evidence lleva al documento la evidencia registrada por gengis en
// .ring/state.json: marca [x] las tareas cuyos chunks están todos DONE (QA PASS
// + GO_NEXT del [AUTOR]) y añade a «## Evidence» comando, código de salida,
// intento y commit. Exige que el documento (y, en un plan, su spec) siga
// pasando su gate; rechaza evidencia con datos sensibles (G4); es idempotente.
func Evidence(taskDir string) (EvidenceResult, error) {
	var man Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return EvidenceResult{}, fmt.Errorf("leyendo build.json (¿la tarea la creó build task?): %w", err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		return EvidenceResult{}, err
	}
	var st ring.State
	raw, err = os.ReadFile(filepath.Join(taskDir, ".ring", "state.json"))
	if err != nil {
		return EvidenceResult{}, fmt.Errorf("leyendo .ring/state.json (¿se ejecutó gengis plan?): %w", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return EvidenceResult{}, err
	}
	if _, err := gateOK(man.Doc); err != nil {
		return EvidenceResult{}, fmt.Errorf("el documento ya no supera su gate; corrígelo antes de registrar evidencia: %w", err)
	}
	if man.DocType == specwriter.TypePlan {
		if err := checkPlanSpec(man.Doc); err != nil {
			return EvidenceResult{}, err
		}
	}
	groups, err := resolveChunks(man, st)
	if err != nil {
		return EvidenceResult{}, err
	}

	docRaw, err := os.ReadFile(man.Doc)
	if err != nil {
		return EvidenceResult{}, err
	}
	lines := strings.Split(string(docRaw), "\n")
	tasks := specwriter.ListTasks(string(docRaw), headingFor(man.DocType))
	res := EvidenceResult{Doc: man.Doc, TaskStatus: st.Status}
	var evidence, unmatched []string
	for _, g := range groups {
		if !g.done() {
			res.Pending = append(res.Pending, g.mc.ID)
			continue
		}
		if strings.Contains(string(docRaw), "(gengis "+g.chunks[0].ID+", intento ") {
			continue // evidencia ya registrada (idempotencia)
		}
		label := chunkLabel(g.mc)
		if g.mc.TaskText == "" && g.mc.Kind == "" {
			label = "Integración (" + g.mc.ID + ")"
		}
		if g.mc.TaskText != "" {
			idx := matchTask(tasks, g.mc)
			if idx < 0 {
				unmatched = append(unmatched, g.mc.ID+" ← «"+g.mc.TaskText+"»")
				continue
			}
			lines[tasks[idx].Line] = strings.Replace(lines[tasks[idx].Line], "[ ]", "[x]", 1)
			res.Marked = append(res.Marked, g.mc.TaskText)
			label = g.mc.TaskText
		}
		for _, c := range g.chunks {
			att := c.Attempts[len(c.Attempts)-1]
			commit := att.CommitRef
			if len(commit) > 10 {
				commit = commit[:10]
			}
			for _, ev := range att.Evidence {
				evidence = append(evidence, fmt.Sprintf("- %s: `%s` → código de salida %d (gengis %s, intento %d, commit %s)",
					oneLine(label), strings.ReplaceAll(oneLine(ev.Command), "`", "'"), ev.ExitCode, c.ID, att.N, commit))
			}
		}
	}
	if len(unmatched) > 0 {
		return res, fmt.Errorf("chunks DONE sin tarea pendiente que les corresponda en el documento (¿se editó la tarea o se marcó a mano?): %s", strings.Join(unmatched, "; "))
	}
	if len(evidence) == 0 {
		return res, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		evidence = evidenceWithHome(evidence, home)
	}
	if g4 := bfcore.ScanG4("evidencia", strings.Join(evidence, "\n")); len(g4) > 0 {
		return res, fmt.Errorf("la evidencia contiene datos sensibles (G4: %s); revisa los comandos de verificación de los chunks", g4[0].Message)
	}
	out := insertIntoSection(lines, "## Evidence", evidence)
	if err := intake.WriteAtomic(man.Doc, strings.Join(out, "\n")); err != nil {
		return res, err
	}
	return res, nil
}

// matchTask busca la tarea pendiente del chunk: mismo texto y comprobación; si
// hay varias iguales, la del mismo ordinal que tenía al crear la tarea.
func matchTask(tasks []specwriter.Task, mc ManifestChunk) int {
	var cands []int
	for i, t := range tasks {
		if !t.Done && t.Text == mc.TaskText && t.Check == mc.Check {
			cands = append(cands, i)
		}
	}
	for _, i := range cands {
		if i == mc.Ordinal {
			return i
		}
	}
	if len(cands) == 1 {
		return cands[0]
	}
	return -1
}

// insertIntoSection añade líneas al final de la sección `heading` (antes del siguiente «## »).
func insertIntoSection(lines []string, heading string, add []string) []string {
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == heading {
			start = i
			break
		}
	}
	if start < 0 {
		lines = append(lines, "", heading, "")
		return append(lines, add...)
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
			end = i
			break
		}
	}
	ins := end
	for ins > start+1 && strings.TrimSpace(lines[ins-1]) == "" {
		ins--
	}
	out := append([]string{}, lines[:ins]...)
	if ins == start+1 {
		out = append(out, "")
	}
	out = append(out, add...)
	if ins < len(lines) {
		out = append(out, "")
	}
	return append(out, lines[ins:]...)
}
