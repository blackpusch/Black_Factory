package orchestrator

// Métrica de defectos post-integración, determinista y sin LLM: para cada
// commit integrado de una tarea (trailer Work-Item, o los commits anteriores al
// trailer con «Integrado por Black Factory … Tarea: <slug>»), cuenta los commits
// posteriores de tipo fix:/hotfix:/revert: dentro de una ventana de días.
//
// Atribución principal, por líneas: un fix cuenta si alguna línea de la
// vecindad (±DefectLineNeighborhood) de sus hunks, vista con git blame en el
// padre del fix, pertenece a la tarea; así no se atribuyen fixes de otra parte
// del mismo archivo, y sí una guarda añadida junto a lo que hizo la tarea. Un
// revert que cita «This reverts commit <sha>» se atribuye directo por SHA. La
// atribución por archivo (cualquier fix que toque un archivo de la tarea) se
// conserva como apoyo (--by-file). Sigue siendo una estimación: un defecto
// arreglado sin prefijo fix: no cuenta.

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

// DefectLineNeighborhood: líneas alrededor de cada hunk de un fix que cuentan
// como «tocar» el código de la tarea.
const DefectLineNeighborhood = 3

var (
	reFixSubject   = regexp.MustCompile(`(?i)^(fix|hotfix|revert)(\([^)]*\))?!?:\s|^Revert "`)
	reRevertSubj   = regexp.MustCompile(`(?i)^revert(\([^)]*\))?!?:\s|^Revert "`)
	reRevertsSHA   = regexp.MustCompile(`(?i)This reverts commit ([0-9a-f]{7,40})`)
	reHunk         = regexp.MustCompile(`(?m)^@@ -(\d+)(?:,(\d+))? \+\d+(?:,\d+)? @@`)
	reBlameHeader  = regexp.MustCompile(`^([0-9a-f]{40}) \d+ (\d+)(?: \d+)?$`)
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
	Defects    []string  `json:"defects"`      // fix/hotfix/revert atribuidos por líneas (o revert por SHA)
	FileFixes  []string  `json:"file_defects"` // fix/hotfix/revert que tocan algún archivo de la tarea
	WindowOpen bool      `json:"window_open"`
}

// DefectReport resume la métrica.
type DefectReport struct {
	WindowDays  int              `json:"window_days"`
	Tasks       []IntegratedTask `json:"tasks"`
	Closed      int              `json:"closed"`       // tareas con la ventana cerrada
	Defective   int              `json:"defective"`    // de ellas, con al menos un defecto (por líneas)
	FileFlagged int              `json:"file_flagged"` // de ellas, con algún fix en sus archivos (por archivo)
	OpenWindows int              `json:"open_windows"` // tareas aún dentro de la ventana
	Errors      []string         `json:"errors,omitempty"`
}

type gitCommit struct {
	sha, subject, body, workItem string
	parents                      []string
	at                           time.Time
	files                        []string
}

// repoCommits lee el historial de todas las ramas con sus archivos. Excluye las
// referencias internas refs/blackfactory/* (intentos de integración detenidos
// por 6_Filtro_de_Riesgo), cuyos commits repiten el trailer Work-Item del commit
// integrado de verdad; el resto de ramas y referencias se sigue leyendo.
func repoCommits(repo string) ([]gitCommit, error) {
	cmd := exec.Command("git", "-C", repo, "log", "--exclude=refs/blackfactory/*", "--all",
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
		for _, g := range groupTaskCommits(commits) {
			c := g.oldest
			var files []string
			touched := map[string]bool{}
			own := map[string]bool{}
			mine := map[string]bool{}
			for _, gc := range g.commits {
				mine[gc.sha] = true
				gf := gc.files
				if len(gc.parents) > 1 {
					gf = mergeFiles(repo, gc)
				}
				for _, f := range gf {
					if !touched[f] {
						touched[f] = true
						files = append(files, f)
					}
				}
				for s := range taskCommits(repo, gc) {
					own[s] = true
				}
			}
			t := IntegratedTask{Repo: repo, WorkItem: g.id, Legacy: g.legacy, Commit: c.sha, Integrated: c.at, Files: files,
				WindowOpen: now.Sub(c.at) < window}
			for _, fx := range fixes {
				if mine[fx.sha] || !fx.at.After(c.at) || fx.at.Sub(c.at) > window {
					continue
				}
				var shared []string
				for _, f := range fx.files {
					if touched[f] {
						shared = append(shared, f)
					}
				}
				// Un revert que cita el SHA revertido se atribuye directo, toque o no
				// los mismos archivos que vio git log.
				if reRevertSubj.MatchString(fx.subject) {
					if m := reRevertsSHA.FindStringSubmatch(fx.body); m != nil {
						if ownsPrefix(own, m[1]) {
							t.Defects = append(t.Defects, fx.sha)
						}
						if len(shared) > 0 {
							t.FileFixes = append(t.FileFixes, fx.sha)
						}
						continue
					}
				}
				if len(shared) == 0 {
					continue
				}
				t.FileFixes = append(t.FileFixes, fx.sha)
				if len(fx.parents) > 0 && fixTouchesTaskLines(repo, fx, shared, own) {
					t.Defects = append(t.Defects, fx.sha)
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
		if len(t.FileFixes) > 0 {
			rep.FileFlagged++
		}
	}
	return rep
}

// taskGroup son los commits de un repo que cuentan como una sola tarea.
type taskGroup struct {
	id      string
	legacy  bool
	oldest  gitCommit
	commits []gitCommit
}

// groupTaskCommits agrupa los commits integrados de un repo por Work-Item: si
// varios commits llevan el mismo trailer, son una sola tarea cuya fecha de
// integración es la del commit más antiguo; todos siguen sirviendo para
// atribuir líneas. Los commits de legado (sin trailer) cuentan uno a uno, como
// antes. Conserva el orden de la primera aparición.
func groupTaskCommits(commits []gitCommit) []*taskGroup {
	var groups []*taskGroup
	byID := map[string]*taskGroup{}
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
		if g := byID[id]; g != nil && !legacy {
			g.commits = append(g.commits, c)
			// git log lista primero lo más reciente: ante empate, gana el posterior.
			if !c.at.After(g.oldest.at) {
				g.oldest = c
			}
			continue
		}
		g := &taskGroup{id: id, legacy: legacy, oldest: c, commits: []gitCommit{c}}
		if !legacy {
			byID[id] = g
		}
		groups = append(groups, g)
	}
	return groups
}

// taskCommits: commits cuyas líneas son de la tarea. Un squash es él mismo; un
// merge (--keep-history) aporta además los commits de la rama fusionada.
func taskCommits(repo string, c gitCommit) map[string]bool {
	own := map[string]bool{c.sha: true}
	if len(c.parents) > 1 {
		if out, err := exec.Command("git", "-C", repo, "rev-list", c.parents[0]+".."+c.sha).Output(); err == nil {
			for _, s := range strings.Fields(string(out)) {
				own[s] = true
			}
		}
	}
	return own
}

func ownsPrefix(own map[string]bool, prefix string) bool {
	for s := range own {
		if strings.HasPrefix(s, strings.ToLower(prefix)) {
			return true
		}
	}
	return false
}

// fixTouchesTaskLines: alguna línea de la vecindad de los hunks del fix en los
// archivos compartidos pertenece, según git blame en el padre del fix, a la tarea.
func fixTouchesTaskLines(repo string, fx gitCommit, files []string, own map[string]bool) bool {
	parent := fx.parents[0]
	for _, f := range files {
		diff, err := exec.Command("git", "-C", repo, "diff", "-U0", "--no-color", parent, fx.sha, "--", f).Output()
		if err != nil {
			continue
		}
		hunks := reHunk.FindAllStringSubmatch(string(diff), -1)
		if len(hunks) == 0 {
			continue
		}
		blame, err := exec.Command("git", "-C", repo, "blame", "--porcelain", parent, "--", f).Output()
		if err != nil {
			continue // el archivo no existía en el padre (lo creó el fix)
		}
		owner := map[int]string{}
		for _, l := range strings.Split(string(blame), "\n") {
			if m := reBlameHeader.FindStringSubmatch(l); m != nil {
				n, _ := strconv.Atoi(m[2])
				owner[n] = m[1]
			}
		}
		for _, h := range hunks {
			start, _ := strconv.Atoi(h[1])
			count := 1
			if h[2] != "" {
				count, _ = strconv.Atoi(h[2])
			}
			// Líneas del padre que el hunk cambia o borra; si solo añade (count 0),
			// el punto de inserción va justo después de la línea start.
			lo, hi := start, start+count-1
			if count == 0 {
				lo, hi = start, start+1
			}
			for n := lo - DefectLineNeighborhood; n <= hi+DefectLineNeighborhood; n++ {
				if own[owner[n]] {
					return true
				}
			}
		}
	}
	return false
}

// ReposFromWorkdirs lee el repositorio destino de las corridas de los workdirs.
// Las corridas anteriores a v1.1 no guardan el repo: para ellas se usa la
// convención del workdir por defecto, <repo>.blackfactory junto al repositorio.
func ReposFromWorkdirs(workdirs []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(repo string) {
		if repo != "" && !seen[repo] {
			seen[repo] = true
			out = append(out, repo)
		}
	}
	for _, wd := range workdirs {
		files, _ := filepath.Glob(filepath.Join(wd, "runs", "*.json"))
		found := false
		for _, f := range files {
			var rec struct {
				Repo string `json:"repo"`
			}
			if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &rec) == nil && rec.Repo != "" {
				add(rec.Repo)
				found = true
			}
		}
		if !found {
			if repo, ok := strings.CutSuffix(filepath.Clean(wd), ".blackfactory"); ok {
				if st, err := os.Stat(filepath.Join(repo, ".git")); err == nil && st != nil {
					add(repo)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// DedupRepos normaliza cada ruta (filepath.Abs, filepath.Clean y, si la ruta
// existe, filepath.EvalSymlinks) y quita duplicados conservando el orden de la
// primera aparición. Así un repo escrito con barra final, relativo o a través de
// un enlace simbólico se analiza una sola vez. Las rutas vacías se descartan.
func DedupRepos(repos []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range repos {
		if strings.TrimSpace(r) == "" {
			continue
		}
		p := filepath.Clean(r)
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = filepath.Clean(resolved)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// PrintDefectReport escribe el informe como tabla.
func PrintDefectReport(w io.Writer, rep DefectReport, byFile bool) {
	fmt.Fprintf(w, "DEFECTOS POST-INTEGRACIÓN (fix:/hotfix:/revert: sobre líneas de la tarea ±%d, en %d días)\n\n", DefectLineNeighborhood, rep.WindowDays)
	extra := ""
	if byFile {
		extra = fmt.Sprintf(" %11s", "POR ARCHIVO")
	}
	fmt.Fprintf(w, "%-22s %-36s %-10s %8s %8s%s  %s\n", "REPO", "TAREA", "INTEGRADA", "ARCHIVOS", "DEFECTOS", extra, "VENTANA")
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
		col := ""
		if byFile {
			col = fmt.Sprintf(" %11d", len(t.FileFixes))
		}
		fmt.Fprintf(w, "%-22s %-36s %-10s %8d %8d%s  %s\n", filepath.Base(t.Repo), id, t.Integrated.Format("2006-01-02"), len(t.Files), len(t.Defects), col, state)
	}
	rate := "—"
	if rep.Closed > 0 {
		rate = fmt.Sprintf("%.0f %%", 100*float64(rep.Defective)/float64(rep.Closed))
	}
	fmt.Fprintf(w, "\nTOTAL: %d tarea(s) integradas · ventana cerrada: %d, con defectos: %d (%s) · ventana abierta: %d\n",
		len(rep.Tasks), rep.Closed, rep.Defective, rate, rep.OpenWindows)
	if byFile {
		fileRate := "—"
		if rep.Closed > 0 {
			fileRate = fmt.Sprintf("%.0f %%", 100*float64(rep.FileFlagged)/float64(rep.Closed))
		}
		fmt.Fprintf(w, "POR ARCHIVO (apoyo): con algún fix en sus archivos: %d (%s) de las %d con ventana cerrada\n", rep.FileFlagged, fileRate, rep.Closed)
	}
	for _, e := range rep.Errors {
		fmt.Fprintln(w, "aviso:", e)
	}
}
