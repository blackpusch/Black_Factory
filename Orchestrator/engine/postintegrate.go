package orchestrator

// Métrica de defectos post-integración, determinista y sin LLM: para cada
// commit integrado de una tarea (trailer Work-Item, o los commits anteriores al
// trailer con «Integrado por Black Factory … Tarea: <slug>»), cuenta los commits
// posteriores de tipo fix:/hotfix:/revert: que tocan alguno de sus archivos
// dentro de una ventana de días. Es una estimación: un fix puede corregir otra
// cosa en el mismo archivo, y un defecto arreglado sin prefijo no cuenta.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultDefectWindowDays es la ventana por defecto de --window-days.
const DefaultDefectWindowDays = 14

var (
	reFixSubject   = regexp.MustCompile(`(?i)^(fix|hotfix|revert)(\([^)]*\))?!?:\s|^Revert "`)
	reLegacyTarea  = regexp.MustCompile(`(?m)^Tarea:\s*(\S+)\s*$`)
	legacyBFMarker = "Integrado por Black Factory"
)

// IntegratedTask es un commit integrado de una tarea y sus defectos posteriores.
type IntegratedTask struct {
	Repo       string    `json:"repo"`
	WorkItem   string    `json:"work_item"` // WI-… o tarea:<slug> (legado, sin trailer)
	Legacy     bool      `json:"legacy"`
	Commit     string    `json:"commit"`
	Integrated time.Time `json:"integrated"`
	Files      []string  `json:"files"`
	Defects    []string  `json:"defects"` // commits fix/hotfix/revert en la ventana
	WindowOpen bool      `json:"window_open"`
}

// DefectReport resume la métrica.
type DefectReport struct {
	WindowDays  int              `json:"window_days"`
	Tasks       []IntegratedTask `json:"tasks"`
	Closed      int              `json:"closed"`       // tareas con la ventana cerrada
	Defective   int              `json:"defective"`    // de ellas, con al menos un defecto
	OpenWindows int              `json:"open_windows"` // tareas aún dentro de la ventana
	Errors      []string         `json:"errors,omitempty"`
}

type gitCommit struct {
	sha, subject, body, workItem string
	parents                      []string
	at                           time.Time
	files                        []string
}

// repoCommits lee el historial de todas las ramas con sus archivos.
func repoCommits(repo string) ([]gitCommit, error) {
	cmd := exec.Command("git", "-C", repo, "log", "--all",
		"--format=%x1e%H%x1f%P%x1f%ct%x1f%s%x1f%(trailers:key=Work-Item,valueonly,separator=%x2C)%x1f%b%x1d", "--name-only")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log en %s: %w", repo, err)
	}
	var commits []gitCommit
	for _, rec := range strings.Split(string(out), "\x1e") {
		head, files, ok := strings.Cut(rec, "\x1d")
		if !ok {
			continue
		}
		f := strings.SplitN(head, "\x1f", 6)
		if len(f) != 6 {
			continue
		}
		secs, _ := strconv.ParseInt(f[2], 10, 64)
		c := gitCommit{sha: f[0], parents: strings.Fields(f[1]), at: time.Unix(secs, 0), subject: f[3], body: f[5]}
		if wi := strings.TrimSpace(strings.Split(f[4], ",")[0]); wi != "" {
			c.workItem = wi
		}
		for _, l := range strings.Split(files, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				c.files = append(c.files, l)
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// mergeFiles: archivos de un merge respecto de su primer padre (git log no los lista).
func mergeFiles(repo string, c gitCommit) []string {
	out, err := exec.Command("git", "-C", repo, "diff", "--name-only", c.parents[0], c.sha).Output()
	if err != nil {
		return nil
	}
	var files []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files
}

// PostIntegrationDefects calcula la métrica sobre los repositorios dados.
func PostIntegrationDefects(repos []string, windowDays int, now time.Time) DefectReport {
	if windowDays <= 0 {
		windowDays = DefaultDefectWindowDays
	}
	window := time.Duration(windowDays) * 24 * time.Hour
	rep := DefectReport{WindowDays: windowDays}
	for _, repo := range repos {
		commits, err := repoCommits(repo)
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			continue
		}
		var fixes []gitCommit
		for _, c := range commits {
			if reFixSubject.MatchString(c.subject) {
				fixes = append(fixes, c)
			}
		}
		for _, c := range commits {
			id, legacy := c.workItem, false
			if id == "" && strings.Contains(c.body, legacyBFMarker) {
				if m := reLegacyTarea.FindStringSubmatch(c.body); m != nil {
					id, legacy = "tarea:"+m[1], true
				}
			}
			if id == "" {
				continue
			}
			files := c.files
			if len(c.parents) > 1 {
				files = mergeFiles(repo, c)
			}
			touched := map[string]bool{}
			for _, f := range files {
				touched[f] = true
			}
			t := IntegratedTask{Repo: repo, WorkItem: id, Legacy: legacy, Commit: c.sha, Integrated: c.at, Files: files,
				WindowOpen: now.Sub(c.at) < window}
			for _, fx := range fixes {
				if fx.sha == c.sha || !fx.at.After(c.at) || fx.at.Sub(c.at) > window {
					continue
				}
				for _, f := range fx.files {
					if touched[f] {
						t.Defects = append(t.Defects, fx.sha)
						break
					}
				}
			}
			rep.Tasks = append(rep.Tasks, t)
		}
	}
	sort.Slice(rep.Tasks, func(i, j int) bool { return rep.Tasks[i].Integrated.Before(rep.Tasks[j].Integrated) })
	for _, t := range rep.Tasks {
		if t.WindowOpen {
			rep.OpenWindows++
			continue
		}
		rep.Closed++
		if len(t.Defects) > 0 {
			rep.Defective++
		}
	}
	return rep
}

// ReposFromWorkdirs lee el repositorio destino de las corridas de los workdirs.
func ReposFromWorkdirs(workdirs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, wd := range workdirs {
		files, _ := filepath.Glob(filepath.Join(wd, "runs", "*.json"))
		for _, f := range files {
			var rec struct {
				Repo string `json:"repo"`
			}
			if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &rec) == nil && rec.Repo != "" && !seen[rec.Repo] {
				seen[rec.Repo] = true
				out = append(out, rec.Repo)
			}
		}
	}
	sort.Strings(out)
	return out
}

// PrintDefectReport escribe el informe como tabla.
func PrintDefectReport(w io.Writer, rep DefectReport) {
	fmt.Fprintf(w, "DEFECTOS POST-INTEGRACIÓN (fix:/hotfix:/revert: sobre los mismos archivos en %d días)\n\n", rep.WindowDays)
	fmt.Fprintf(w, "%-22s %-36s %-10s %8s %8s  %s\n", "REPO", "TAREA", "INTEGRADA", "ARCHIVOS", "DEFECTOS", "VENTANA")
	for _, t := range rep.Tasks {
		state := "cerrada"
		if t.WindowOpen {
			state = "abierta"
		}
		id := t.WorkItem
		if t.Legacy {
			id += " (legado)"
		}
		if len(id) > 36 {
			id = id[:33] + "..."
		}
		fmt.Fprintf(w, "%-22s %-36s %-10s %8d %8d  %s\n", filepath.Base(t.Repo), id, t.Integrated.Format("2006-01-02"), len(t.Files), len(t.Defects), state)
	}
	rate := "—"
	if rep.Closed > 0 {
		rate = fmt.Sprintf("%.0f %%", 100*float64(rep.Defective)/float64(rep.Closed))
	}
	fmt.Fprintf(w, "\nTOTAL: %d tarea(s) integradas · ventana cerrada: %d, con defectos: %d (%s) · ventana abierta: %d\n",
		len(rep.Tasks), rep.Closed, rep.Defective, rate, rep.OpenWindows)
	for _, e := range rep.Errors {
		fmt.Fprintln(w, "aviso:", e)
	}
}
