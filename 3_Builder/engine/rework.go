package builder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ring "gengiswap/ring"
)

// ChunkKindRework marca en el manifiesto un chunk de corrección de un REWORK.
const ChunkKindRework = "rework"

// Rework lleva la corrección de un REWORK de 5_Cycle_Approver dentro del
// anillo de gengis, en lugar de corregir a mano fuera de él: añade un chunk
// con los hallazgos bloqueantes del ciclo, reabre la tarea en .ring/state.json
// (base = HEAD actual del worktree) y lo registra en build.json para que
// build evidence y Completion lo cubran. Devuelve el ID del chunk. Repetirlo
// sobre el mismo ciclo devuelve el chunk ya creado si sigue pendiente.
func Rework(taskDir string, now time.Time) (string, error) {
	var dec struct {
		Verdict  string `json:"verdict"`
		Cycle    int    `json:"cycle"`
		Head     string `json:"head"`
		Blocking []struct {
			ID       string `json:"id"`
			Severity string `json:"severity"`
			File     string `json:"file"`
			Line     int    `json:"line"`
			Summary  string `json:"summary"`
		} `json:"blocking"`
	}
	raw, err := os.ReadFile(filepath.Join(taskDir, "cycle", "decision.json"))
	if err != nil {
		return "", fmt.Errorf("no hay decisión de 5_Cycle_Approver (cycle decide): %w", err)
	}
	if err := json.Unmarshal(raw, &dec); err != nil {
		return "", err
	}
	if dec.Verdict != "REWORK" || len(dec.Blocking) == 0 {
		return "", fmt.Errorf("la última decisión es %s: build rework solo aplica a un REWORK con hallazgos bloqueantes", dec.Verdict)
	}
	man, err := readManifestFile(taskDir)
	if err != nil {
		return "", err
	}
	statePath := filepath.Join(taskDir, ".ring", "state.json")
	var st ring.State
	raw, err = os.ReadFile(statePath)
	if err != nil {
		return "", fmt.Errorf("leyendo .ring/state.json: %w", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return "", err
	}
	suffix := fmt.Sprintf("_rework_c%02d", dec.Cycle)
	for _, c := range st.Chunks {
		if strings.HasSuffix(c.ID, suffix) {
			if c.Status == ring.StatusDone {
				return "", fmt.Errorf("el chunk %s de este ciclo ya está cerrado: regenera el paquete y vuelve a decidir", c.ID)
			}
			return c.ID, nil // idempotente
		}
	}
	if st.Status != "DONE" {
		return "", fmt.Errorf("la tarea gengis está en estado %s: cierra el anillo antes de abrir una corrección", st.Status)
	}
	head, err := gitOut(man.Worktree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if s, err := gitOut(man.Worktree, "status", "--porcelain"); err != nil || s != "" {
		return "", errors.New("el worktree tiene cambios sin commitear: la corrección debe partir de un estado limpio")
	}

	// Verificación: todos los comandos de la tarea (sin duplicados).
	var verify []string
	seen := map[string]bool{}
	for _, c := range st.Chunks {
		for _, v := range c.VerifyCommands {
			if !seen[v] {
				seen[v] = true
				verify = append(verify, v)
			}
		}
	}
	if len(verify) == 0 {
		return "", errors.New("la tarea no tiene comandos de verificación")
	}
	var ids, lines []string
	for _, b := range dec.Blocking {
		ids = append(ids, b.ID)
		lines = append(lines, fmt.Sprintf("%s [%s] %s:%d — %s", b.ID, b.Severity, b.File, b.Line, oneLine(b.Summary)))
	}
	n := len(st.Chunks) + 1
	id := fmt.Sprintf("%0*d%s", idWidth(n), n, suffix)
	spec := fmt.Sprintf("Corregir los hallazgos bloqueantes del ciclo %d (informe cycle/cycle-%02d.md): %s", dec.Cycle, dec.Cycle, strings.Join(lines, "; "))
	acceptance := fmt.Sprintf("Los hallazgos %s quedan corregidos sin romper la verificación de la tarea", strings.Join(ids, ", "))
	quoted := make([]string, len(verify))
	for i, v := range verify {
		quoted[i] = "`" + v + "`"
	}
	md := fmt.Sprintf("# Chunk %s: Corrección REWORK del ciclo %d\n\n- *Descripción:* %s\n- *Criterio de aceptación:* %s\n- *Verificación:* %s\n- *Comprobación roja:* ninguna — corrección de hallazgos de revisión; se repite toda la verificación\n- *Prueba de que puede fallar:* si la corrección rompe el comportamiento verificado, alguno de los comandos sale con código distinto de 0\n",
		id, dec.Cycle, spec, acceptance, strings.Join(quoted, " ; "))
	if err := os.WriteFile(filepath.Join(taskDir, "chunks", id+".md"), []byte(md), 0o644); err != nil {
		return "", err
	}
	st.Chunks = append(st.Chunks, ring.Chunk{ID: id, Spec: spec, Acceptance: []string{acceptance}, VerifyCommands: verify,
		FailureProof: "si la corrección rompe el comportamiento verificado, alguno de los comandos falla",
		RedSkip:      "ninguna — corrección de hallazgos de revisión", Status: ring.StatusPending})
	st.Status = "RUNNING"
	st.Index = len(st.Chunks) - 1
	st.NextBase = head
	st.Events = append(st.Events, ring.Event{At: now, Role: "MOTOR", Kind: "REOPEN", ChunkID: id,
		Detail: fmt.Sprintf("REWORK del ciclo %d: %s", dec.Cycle, strings.Join(ids, ", "))})
	js, _ := json.MarshalIndent(st, "", "  ")
	if err := writeFile(statePath, string(js)+"\n"); err != nil {
		return "", err
	}
	man.Chunks = append(man.Chunks, ManifestChunk{ID: id, Ordinal: -1, Kind: ChunkKindRework})
	mj, _ := json.MarshalIndent(man, "", "  ")
	return id, writeFile(filepath.Join(taskDir, "build.json"), string(mj)+"\n")
}

func readManifestFile(taskDir string) (Manifest, error) {
	var man Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return man, fmt.Errorf("leyendo build.json: %w", err)
	}
	return man, json.Unmarshal(raw, &man)
}
