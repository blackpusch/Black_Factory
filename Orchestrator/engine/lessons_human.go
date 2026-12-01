package orchestrator

// Correcciones humanas al integrar: lo que una persona cambió de lo revisado
// al llevar la tarea a la rama destino. Es la señal más fuerte de que el chef o
// el plan se equivocaron, y bf no la veía porque ocurre fuera de la tubería.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ObsHumanFix: una persona corrigió lo revisado al integrarlo.
const ObsHumanFix = "human_fix"

func gitLines(dir string, args ...string) ([]string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// humanCorrection compara el commit revisado de la tarea con el commit que la
// llevó a la rama destino (el primero de la rama, desde la base común, que toca
// sus archivos). Si integró bf, ese commit tiene exactamente lo revisado; si una
// persona lo integró corrigiendo algo, devuelve un resumen. "" si no hay nada
// que observar (sin integración, sin repositorio o sin diferencias).
func humanCorrection(taskDir string) string {
	var man struct {
		Repo string `json:"repo"`
	}
	var in struct {
		Target       string `json:"target"`
		ReviewedHead string `json:"reviewed_head"`
		MergeBase    string `json:"merge_base"`
	}
	if raw, err := os.ReadFile(filepath.Join(taskDir, "build.json")); err != nil || json.Unmarshal(raw, &man) != nil || man.Repo == "" {
		return ""
	}
	if raw, err := os.ReadFile(filepath.Join(taskDir, "gate", "integration.json")); err != nil || json.Unmarshal(raw, &in) != nil || in.ReviewedHead == "" || in.MergeBase == "" {
		return ""
	}
	files, err := gitLines(man.Repo, "diff", "--name-only", "--no-renames", in.MergeBase, in.ReviewedHead)
	if err != nil || len(files) == 0 {
		return ""
	}
	// La rama destino puede haberse borrado tras fusionarla: se usa la rama actual.
	target := "refs/heads/" + in.Target
	if _, err := gitLines(man.Repo, "rev-parse", "--verify", "-q", target); in.Target == "" || err != nil {
		target = "HEAD"
	}
	args := append([]string{"rev-list", "--reverse", in.MergeBase + ".." + target, "--"}, files...)
	commits, err := gitLines(man.Repo, args...)
	if err != nil || len(commits) == 0 {
		return ""
	}
	integration := commits[0]
	if integration == in.ReviewedHead {
		return "" // fusión que conserva el commit revisado tal cual
	}
	stat, err := gitLines(man.Repo, append([]string{"diff", "--numstat", in.ReviewedHead, integration, "--"}, files...)...)
	if err != nil || len(stat) == 0 {
		return ""
	}
	var parts []string
	for _, s := range stat {
		f := strings.Fields(s)
		if len(f) == 3 {
			parts = append(parts, fmt.Sprintf("%s (+%s −%s)", f[2], f[0], f[1]))
		}
	}
	// Las primeras líneas cambiadas dicen qué se corrigió, no solo cuánto.
	diff, _ := gitLines(man.Repo, append([]string{"diff", "-U0", in.ReviewedHead, integration, "--"}, files...)...)
	var changed []string
	for _, l := range diff {
		if (strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-")) && !strings.HasPrefix(l, "+++") && !strings.HasPrefix(l, "---") {
			if t := strings.TrimSpace(l[1:]); len(t) > 3 {
				changed = append(changed, l[:1]+" "+t)
			}
		}
		if len(changed) == 6 {
			break
		}
	}
	short := integration
	if len(short) > 10 {
		short = short[:10]
	}
	txt := fmt.Sprintf("Al integrar (commit %s), una persona cambió lo revisado: %s.", short, strings.Join(parts, ", "))
	if len(changed) > 0 {
		txt += " Cambios: " + strings.Join(changed, " | ")
	}
	return txt
}
