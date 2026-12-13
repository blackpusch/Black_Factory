package orchestrator

// Corridas abandonadas: una corrida detenida en una etapa intermedia de máquina
// (sin esperar a una persona) y sin actividad durante más de stale_after_days se
// marca como abandoned en su runs/<WI>.json y emite su task_closed. Sin esto,
// las corridas que nadie retomó cuentan como «en curso» para siempre y
// contaminan las métricas de estado real.
//
// La marca es reversible: la etapa anterior queda en resume_stage y bf resume
// la retoma (como una pausa por cuota).

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultStaleAfterDays es el valor por defecto de stale_after_days.
const DefaultStaleAfterDays = 3

// staleStages: etapas intermedias de máquina. Las que esperan a una persona
// (hitl, spec-approval, aclarar, needs-action, ready) no se abandonan solas.
var staleStages = map[string]bool{
	StageIntake: true, StageDocDraft: true, StagePlanDraft: true,
	StageBuilding: true, StageIncomplete: true, StagePaused: true,
}

// StaleAfter devuelve el plazo de abandono de la configuración (0 = desactivado).
func (c Config) StaleAfter() time.Duration {
	switch {
	case c.StaleAfterDays < 0:
		return 0
	case c.StaleAfterDays == 0:
		return DefaultStaleAfterDays * 24 * time.Hour
	}
	return time.Duration(c.StaleAfterDays) * 24 * time.Hour
}

// Abandoned describe una corrida marcada como abandonada.
type Abandoned struct {
	Record       string    `json:"record"`
	WorkItem     string    `json:"work_item"`
	Project      string    `json:"project"`
	FromStage    string    `json:"from_stage"`
	LastActivity time.Time `json:"last_activity"`
}

// workdirsRegistry es el registro de workdirs de la factoría, junto a la telemetría.
func workdirsRegistry(telemetry string) string {
	return filepath.Join(filepath.Dir(telemetry), "workdirs.txt")
}

// RegisterWorkdir añade el workdir al registro (idempotente; nunca falla la tubería).
func RegisterWorkdir(telemetry, workdir string) {
	if telemetry == "" || workdir == "" {
		return
	}
	abs, err := filepath.Abs(workdir)
	if err != nil {
		return
	}
	for _, w := range RegisteredWorkdirs(telemetry) {
		if w == abs {
			return
		}
	}
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	lock, err := lockTelemetry(telemetry)
	if err != nil {
		return
	}
	defer lock.Unlock()
	f, err := os.OpenFile(workdirsRegistry(telemetry), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(abs + "\n")
}

// RegisteredWorkdirs lee el registro (sin duplicados ni líneas vacías).
func RegisteredWorkdirs(telemetry string) []string {
	raw, err := os.ReadFile(workdirsRegistry(telemetry))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// lastActivityByWorkItem: último evento de telemetría por proyecto/WorkItem.
func lastActivityByWorkItem(telemetry string) map[string]time.Time {
	out := map[string]time.Time{}
	f, err := os.Open(telemetry)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)
	for sc.Scan() {
		var ev map[string]any
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		t, err := time.Parse(time.RFC3339, evStr(ev, "ts"))
		if err != nil {
			continue
		}
		k := evStr(ev, "project") + "/" + evStr(ev, "work_item")
		if t.After(out[k]) {
			out[k] = t
		}
	}
	return out
}

// SweepAbandoned marca como abandoned las corridas de los workdirs que llevan
// más de staleAfter sin actividad en una etapa intermedia, y emite su
// task_closed. Devuelve las corridas marcadas (ordenadas por record).
func SweepAbandoned(telemetry string, workdirs []string, staleAfter time.Duration, now time.Time) ([]Abandoned, error) {
	if staleAfter <= 0 {
		return nil, nil
	}
	last := lastActivityByWorkItem(telemetry)
	var marked []Abandoned
	for _, wd := range workdirs {
		files, _ := filepath.Glob(filepath.Join(wd, "runs", "*.json"))
		sort.Strings(files)
		for _, path := range files {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			// Mapa genérico: se conservan todos los campos del record, también
			// los que esta versión no conoce.
			var rec map[string]any
			if json.Unmarshal(raw, &rec) != nil {
				continue
			}
			stage := evStr(rec, "stage")
			if !staleStages[stage] {
				continue
			}
			project, wi := evStr(rec, "project"), filepath.Base(evStr(rec, "work_item"))
			activity := last[project+"/"+wi]
			if st, err := os.Stat(path); err == nil && st.ModTime().After(activity) {
				activity = st.ModTime()
			}
			if now.Sub(activity) <= staleAfter {
				continue
			}
			from := stage
			if stage == StagePaused && evStr(rec, "resume_stage") != "" {
				from = evStr(rec, "resume_stage")
			}
			rec["stage"] = StageAbandoned
			rec["resume_stage"] = from
			rec["message"] = "abandonada: sin actividad desde " + activity.Format(time.RFC3339) + " en la etapa " + stage + " — bf resume " + path + " la retoma"
			js, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				return marked, err
			}
			if err := os.WriteFile(path, append(js, '\n'), 0o644); err != nil {
				return marked, err
			}
			if wi != "" && wi != "." {
				// La duración es la de la tarea hasta su última actividad.
				tc := SummarizeTask(telemetry, project, wi, StageAbandoned, int(evNum(rec, "cycles")), activity)
				tc.Timestamp, tc.TS = now.UTC().Format(time.RFC3339), now.Format(time.RFC3339)
				EmitTaskClosed(telemetry, tc)
			}
			marked = append(marked, Abandoned{Record: path, WorkItem: wi, Project: project, FromStage: from, LastActivity: activity})
		}
	}
	return marked, nil
}
