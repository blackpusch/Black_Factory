package builder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	brain "blackfactory/brain"
	intake "blackfactory/intake"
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

// resolveChunks recorre st.Chunks en orden: gengis inserta los subchunks de un
// RESPLIT en la posición del chunk sustituido (que pasa a st.Replaced).
func resolveChunks(man Manifest, st ring.State) ([]resolved, error) {
	inMan := map[string]bool{}
	for _, mc := range man.Chunks {
		inMan[mc.ID] = true
	}
	replaced := map[string]bool{}
	for _, c := range st.Replaced {
		replaced[c.ID] = true
	}
	var out []resolved
	p := 0
	for _, mc := range man.Chunks {
		r := resolved{mc: mc}
		switch {
		case p < len(st.Chunks) && st.Chunks[p].ID == mc.ID:
			r.chunks = []ring.Chunk{st.Chunks[p]}
			p++
		case replaced[mc.ID]:
			for p < len(st.Chunks) && !inMan[st.Chunks[p].ID] {
				r.chunks = append(r.chunks, st.Chunks[p])
				p++
			}
			if len(r.chunks) == 0 {
				return nil, fmt.Errorf("%s fue sustituido (RESPLIT) pero no se encuentran sus subchunks en state.json", mc.ID)
			}
		default:
			return nil, fmt.Errorf("el chunk %s de build.json no está en .ring/state.json: la tarea no corresponde a este manifiesto", mc.ID)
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

// Evidence lleva al documento la evidencia literal registrada por gengis en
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
		label := "Integración (" + g.mc.ID + ")"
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
	if g4 := brain.ScanG4("evidencia", strings.Join(evidence, "\n")); len(g4) > 0 {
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
