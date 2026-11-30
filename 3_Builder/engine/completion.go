package builder

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

// CompletionReport indica si la construcción de una tarea terminó con
// evidencia válida. Missing enumera, una por línea, cada cosa que falta.
type CompletionReport struct {
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing"`
}

// Completion comprueba, sin escribir nada, que la construcción terminó:
//   - el documento sigue pasando su gate (y, en un plan, su spec);
//   - .ring/state.json existe, se lee y la tarea gengis está DONE;
//   - cada chunk del manifiesto (o sus subchunks tras un RESPLIT) está DONE,
//     con QA superado, al menos una evidencia y todas con código de salida 0,
//     y su commit pertenece a la rama del worktree;
//   - cada tarea del documento está marcada [x] y su evidencia está en el
//     documento (build evidence);
//   - el worktree está limpio y, si HEAD va por delante del último commit de
//     gengis (p. ej., correcciones de un REWORK), hay una reverificación
//     (build reverify) de ese HEAD con todas las comprobaciones en 0.
func Completion(taskDir string) (CompletionReport, error) {
	var man Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return CompletionReport{}, fmt.Errorf("leyendo build.json (¿la tarea la creó build task?): %w", err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		return CompletionReport{}, err
	}
	var miss []string
	add := func(f string, a ...any) { miss = append(miss, fmt.Sprintf(f, a...)) }

	if _, err := gateOK(man.Doc); err != nil {
		add("el documento no supera su gate: %v", err)
	} else if man.DocType == specwriter.TypePlan {
		if err := checkPlanSpec(man.Doc); err != nil {
			add("la spec del plan: %v", err)
		}
	}
	docRaw, docErr := os.ReadFile(man.Doc)
	if docErr != nil {
		add("no se puede leer el documento %s: %v", man.Doc, docErr)
	}

	var st ring.State
	raw, err = os.ReadFile(filepath.Join(taskDir, ".ring", "state.json"))
	switch {
	case err != nil:
		add("falta .ring/state.json: la tarea no se ha construido con gengis (gengis plan/check/decide)")
	case json.Unmarshal(raw, &st) != nil:
		add(".ring/state.json es ilegible")
	default:
		if st.Status != "DONE" {
			add("la tarea gengis está en estado %s (debe estar DONE)", orDash(st.Status))
		}
		groups, err := resolveChunks(man, st)
		if err != nil {
			add("%v", err)
		}
		checkHead(taskDir, man, st, add)
		for _, g := range groups {
			label := chunkLabel(g.mc)
			for _, c := range g.chunks {
				if c.Status != ring.StatusDone || len(c.Attempts) == 0 {
					add("%s: chunk %s en estado %s, sin cerrar", label, c.ID, c.Status)
					continue
				}
				att := c.Attempts[len(c.Attempts)-1]
				switch {
				case !att.QAPassed:
					add("%s: chunk %s sin QA superado en su último intento", label, c.ID)
				case len(att.Evidence) == 0:
					add("%s: chunk %s sin evidencia de verificación", label, c.ID)
				}
				for _, ev := range att.Evidence {
					if ev.ExitCode != 0 {
						add("%s: chunk %s, `%s` salió con código %d", label, c.ID, oneLine(ev.Command), ev.ExitCode)
					}
				}
				if att.CommitRef == "" || !isAncestor(man.Worktree, att.CommitRef) {
					add("%s: el commit del chunk %s (%s) no está en la rama del worktree", label, c.ID, orDash(att.CommitRef))
				}
			}
			if docErr == nil && g.done() && !strings.Contains(string(docRaw), "(gengis "+g.chunks[0].ID+", intento ") {
				add("%s: su evidencia no está en el documento (ejecuta build evidence)", label)
			}
		}
	}
	if docErr == nil {
		for _, t := range specwriter.ListTasks(string(docRaw), headingFor(man.DocType)) {
			if !t.Done {
				text := t.Text
				if t.Check != "" {
					text += " — " + t.Check
				}
				add("tarea sin completar en el documento: «%s»", text)
			}
		}
	}
	return CompletionReport{Complete: len(miss) == 0, Missing: miss}, nil
}

func chunkLabel(mc ManifestChunk) string {
	if mc.Kind == ChunkKindRework {
		return "Corrección REWORK (" + mc.ID + ")"
	}
	if mc.TaskText == "" {
		return "Integración (" + mc.ID + ")"
	}
	if mc.Check != "" {
		return "«" + mc.TaskText + " — " + mc.Check + "» (" + mc.ID + ")"
	}
	return "«" + mc.TaskText + "» (" + mc.ID + ")"
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func isAncestor(worktree, commit string) bool {
	return exec.Command("git", "-C", worktree, "merge-base", "--is-ancestor", commit, "HEAD").Run() == nil
}

// checkHead exige worktree limpio y evidencia que cubra el HEAD actual.
func checkHead(taskDir string, man Manifest, st ring.State, add func(string, ...any)) {
	if s, err := gitOut(man.Worktree, "status", "--porcelain"); err != nil {
		add("no se puede leer el estado del worktree %s: %v", man.Worktree, err)
		return
	} else if s != "" {
		add("el worktree tiene cambios sin commitear, sin evidencia: commitéalos y ejecuta build reverify")
	}
	head, err := gitOut(man.Worktree, "rev-parse", "HEAD")
	if err != nil {
		add("no se puede leer el HEAD del worktree: %v", err)
		return
	}
	last := ""
	for _, c := range st.Chunks {
		if n := len(c.Attempts); n > 0 && c.Attempts[n-1].CommitRef != "" {
			last = c.Attempts[n-1].CommitRef
		}
	}
	if last == "" || head == last {
		return
	}
	var rv Reverification
	raw, err := os.ReadFile(filepath.Join(taskDir, "reverify.json"))
	switch {
	case err != nil || json.Unmarshal(raw, &rv) != nil:
		add("hay commits posteriores al último de gengis (HEAD %s) sin reverificar: ejecuta build reverify", short(head))
	case rv.Head != head:
		add("la reverificación es de otro commit (%s; HEAD %s): ejecuta build reverify", short(rv.Head), short(head))
	case !rv.Passed:
		for _, r := range rv.Results {
			if r.ExitCode != 0 {
				add("reverificación de %s: `%s` salió con código %d", short(head), oneLine(r.Command), r.ExitCode)
			}
		}
	default:
		want, err := VerifyCommands(taskDir)
		if err != nil || len(want) != len(rv.Results) {
			add("la reverificación no cubre los comandos actuales de la tarea: ejecuta build reverify")
			return
		}
		for i := range want {
			if want[i].Command != rv.Results[i].Command || want[i].Chunk != rv.Results[i].Chunk {
				add("la reverificación no cubre los comandos actuales de la tarea: ejecuta build reverify")
				return
			}
		}
	}
}

func short(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}
