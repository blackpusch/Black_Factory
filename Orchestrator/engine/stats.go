package orchestrator

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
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

// openEvents abre, solo para leer, la telemetría y los archivos de --also. Se
// abren todos antes de leer ninguno: si falta uno, no hay un resumen a medias.
func openEvents(path string, also []string) (files []*os.File, closeAll func(), err error) {
	closeAll = func() {
		for _, f := range files {
			f.Close()
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, closeAll, err
	}
	files = append(files, f)
	for _, p := range also {
		st, err := os.Stat(p)
		if err == nil && st.IsDir() {
			err = errors.New("es un directorio, no un events.jsonl")
		}
		if err == nil {
			f, err = os.Open(p)
		}
		if err != nil {
			closeAll()
			return nil, func() {}, fmt.Errorf("--also %s: %w", p, err)
		}
		files = append(files, f)
	}
	return files, closeAll, nil
}

// scanEvents pasa a fn los eventos del proyecto (todos si está vacío). Con más
// de un archivo, las líneas idénticas se cuentan una sola vez. Una línea que no
// es JSON se salta.
func scanEvents(files []*os.File, project string, fn func(ev map[string]any)) error {
	seen := map[string]bool{}
	for i, f := range files {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for sc.Scan() {
			if len(files) > 1 {
				if seen[sc.Text()] {
					continue
				}
				seen[sc.Text()] = true
			}
			var ev map[string]any
			if json.Unmarshal(sc.Bytes(), &ev) != nil || (project != "" && evStr(ev, "project") != project) {
				continue
			}
			fn(ev)
		}
		if err := sc.Err(); err != nil {
			if i > 0 {
				err = fmt.Errorf("--also %s: %w", f.Name(), err)
			}
			return err
		}
	}
	return nil
}

// agentRole es el rol de un evento de agente, o "" si es de los motores.
func agentRole(ev map[string]any) string {
	if role := evStr(ev, "role"); role != "" {
		return role
	}
	// Eventos anteriores al registro de tokens: el rol iba en «stage».
	if st := evStr(ev, "stage"); isRole(st) {
		return st
	}
	return ""
}

// Stats resume el consumo de los agentes registrado en events.jsonl: por
// proveedor/modelo y por rol. Con project, solo los eventos de ese proyecto. Con
// also, suma otros events.jsonl sin repetir las líneas idénticas.
func Stats(path, project string, w io.Writer, also ...string) error {
	files, closeAll, err := openEvents(path, also)
	if err != nil {
		return err
	}
	defer closeAll()
	byAgent, byRole := map[string]*statRow{}, map[string]*statRow{}
	var total statRow
	scanErr := scanEvents(files, project, func(ev map[string]any) {
		role := agentRole(ev)
		if role == "" {
			return // eventos de los motores, no de agentes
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
	})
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
	return scanErr
}

func isRole(s string) bool {
	for _, r := range RequiredRoles {
		if r == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- bf stats --times

// noData es lo que se muestra de una duración que no se midió: nunca un 0.
const noData = "sin dato"

// timesNote acompaña a la salida de --times, también en JSON.
const timesNote = "Es tiempo de trabajo, no de reloj: los tiempos de los revisores en paralelo se suman."

// topCommands es cuántos comandos lista --times.
const topCommands = 10

// TimeTotal suma duraciones. DurationMs es nil (null en JSON) si no se midió ninguna.
type TimeTotal struct {
	DurationMs *int64 `json:"duration_ms"`
	Events     int    `json:"events"`
	Unmeasured int    `json:"unmeasured"` // de ellos, sin duración medida
}

func (t *TimeTotal) add(ms int64, measured bool) {
	t.Events++
	if !measured {
		t.Unmeasured++
		return
	}
	if t.DurationMs == nil {
		t.DurationMs = new(int64)
	}
	*t.DurationMs += ms
}

// NamedTime es el tiempo de una fase o de un motivo de espera.
type NamedTime struct {
	Name string `json:"name"`
	TimeTotal
}

// TimeGroup es un total con su desglose.
type TimeGroup struct {
	Total TimeTotal   `json:"total"`
	By    []NamedTime `json:"by"`
}

// CommandTime es el tiempo acumulado de un comando. Solo cuenta ejecuciones, no
// resultados reutilizados.
type CommandTime struct {
	Hash       string `json:"hash"`
	Text       string `json:"text"`
	Runs       int    `json:"runs"`
	DurationMs *int64 `json:"duration_ms"`
	MedianMs   *int64 `json:"median_ms"`
}

// RepeatedCommand es un comando ejecutado más de una vez en la misma tarea.
// Repeats y DurationMs no cuentan la primera ejecución.
type RepeatedCommand struct {
	Hash       string `json:"hash"`
	Text       string `json:"text"`
	Runs       int    `json:"runs"`
	Repeats    int    `json:"repeats"`
	DurationMs *int64 `json:"duration_ms"`
}

// TaskRepeats son las repeticiones de una tarea.
type TaskRepeats struct {
	Project    string            `json:"project"`
	WorkItem   string            `json:"work_item"`
	Repeats    int               `json:"repeats"`
	DurationMs *int64            `json:"duration_ms"`
	Commands   []RepeatedCommand `json:"commands"`
}

// ProjectTimes es el resumen de un proyecto, o el de todos (sin Project).
type ProjectTimes struct {
	Project  string        `json:"project,omitempty"`
	Agents   TimeTotal     `json:"agents"`
	Checks   TimeGroup     `json:"checks"`
	Waits    TimeGroup     `json:"waits"`
	Commands []CommandTime `json:"commands"`
	Repeats  []TaskRepeats `json:"repeats"`
}

// TimesReport es el informe de bf stats --times.
type TimesReport struct {
	Note     string         `json:"note"`
	Projects []ProjectTimes `json:"projects"`
	Total    ProjectTimes   `json:"total"`
}

// commandRun es una ejecución de un comando.
type commandRun struct {
	hash, text string
	ms         int64
	measured   bool
	at         time.Time
}

type taskKey struct{ project, workItem string }

// timesAcc acumula los eventos de un proyecto, o los de todos.
type timesAcc struct {
	agents        TimeTotal
	checks, waits map[string]*TimeTotal
	runs          []commandRun
	tasks         map[taskKey][]commandRun
}

func newTimesAcc() *timesAcc {
	return &timesAcc{checks: map[string]*TimeTotal{}, waits: map[string]*TimeTotal{}, tasks: map[taskKey][]commandRun{}}
}

// evDuration lee duration_ms; no está medida si falta o no es válida.
func evDuration(ev map[string]any) (ms int64, measured bool) {
	d, ok := ev["duration_ms"].(float64)
	return int64(d), ok && d >= 0
}

func addTime(m map[string]*TimeTotal, name string, ms int64, measured bool) {
	if name == "" {
		name = waitOther
	}
	if m[name] == nil {
		m[name] = &TimeTotal{}
	}
	m[name].add(ms, measured)
}

// add reparte un evento. Devuelve false si no aporta nada a los tiempos.
func (a *timesAcc) add(ev map[string]any) bool {
	ms, measured := evDuration(ev)
	stage, actor := evStr(ev, "stage"), evStr(ev, "actor")
	switch {
	case agentRole(ev) != "":
		a.agents.add(ms, measured && ms > 0) // una llamada a un agente nunca dura 0
	case stage == stageChecks:
		// Aquí 0 es un dato: todo el grupo se reutilizó.
		addTime(a.checks, actor, ms, measured)
		a.addCommands(ev)
	case stage == stageWait:
		addTime(a.waits, evStr(ev, "motivo"), ms, measured)
	case ms == 0 && (stage == "3_Builder" && actor == checksReverify || stage == "6_Filtro_de_Riesgo" && actor == checksIntegrate):
		// Eventos antiguos: hubo comprobaciones en esa fase, pero no se midieron.
		// Los actuales llevan su duración real y sus comprobaciones van aparte.
		addTime(a.checks, actor, 0, false)
	default:
		return false
	}
	return true
}

func (a *timesAcc) addCommands(ev map[string]any) {
	at, _ := time.Parse(time.RFC3339, evStr(ev, "ts"))
	key := taskKey{evStr(ev, "project"), evStr(ev, "work_item")}
	list, _ := ev["comandos"].([]any)
	for _, x := range list {
		c, _ := x.(map[string]any)
		if reused, _ := c["reutilizado"].(bool); c == nil || reused {
			continue
		}
		run := commandRun{hash: evStr(c, "hash"), text: evStr(c, "texto"), at: at}
		if run.hash == "" {
			run.hash = run.text
		}
		run.ms, run.measured = evDuration(c)
		a.runs = append(a.runs, run)
		if key.workItem != "" && key.workItem != "." {
			a.tasks[key] = append(a.tasks[key], run)
		}
	}
}

// runsByCommand agrupa las ejecuciones por huella, cada grupo en orden de fecha.
func runsByCommand(runs []commandRun) map[string][]commandRun {
	out := map[string][]commandRun{}
	for _, r := range runs {
		out[r.hash] = append(out[r.hash], r)
	}
	for _, g := range out {
		sort.SliceStable(g, func(i, j int) bool { return g[i].at.Before(g[j].at) })
	}
	return out
}

// sumRuns suma lo medido y da su mediana; nil si no se midió nada.
func sumRuns(runs []commandRun) (total, median *int64) {
	var ms []int64
	var sum int64
	for _, r := range runs {
		if r.measured {
			ms = append(ms, r.ms)
			sum += r.ms
		}
	}
	if len(ms) == 0 {
		return nil, nil
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	mid := ms[len(ms)/2]
	if len(ms)%2 == 0 {
		mid = (ms[len(ms)/2-1] + mid) / 2
	}
	return &sum, &mid
}

// compareTimes ordena de más a menos tiempo; lo que no se midió va al final.
func compareTimes(a, b *int64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*b, *a)
}

func timeGroup(m map[string]*TimeTotal) TimeGroup {
	g := TimeGroup{By: []NamedTime{}}
	for name, t := range m {
		g.By = append(g.By, NamedTime{name, *t})
		g.Total.Events += t.Events
		g.Total.Unmeasured += t.Unmeasured
		if t.DurationMs != nil {
			if g.Total.DurationMs == nil {
				g.Total.DurationMs = new(int64)
			}
			*g.Total.DurationMs += *t.DurationMs
		}
	}
	slices.SortFunc(g.By, func(a, b NamedTime) int {
		return cmp.Or(compareTimes(a.DurationMs, b.DurationMs), cmp.Compare(a.Name, b.Name))
	})
	return g
}

func (a *timesAcc) report(project string) ProjectTimes {
	p := ProjectTimes{Project: project, Agents: a.agents, Checks: timeGroup(a.checks), Waits: timeGroup(a.waits),
		Commands: []CommandTime{}, Repeats: []TaskRepeats{}}
	for hash, runs := range runsByCommand(a.runs) {
		total, median := sumRuns(runs)
		p.Commands = append(p.Commands, CommandTime{Hash: hash, Text: runs[0].text, Runs: len(runs), DurationMs: total, MedianMs: median})
	}
	slices.SortFunc(p.Commands, func(a, b CommandTime) int {
		return cmp.Or(compareTimes(a.DurationMs, b.DurationMs), cmp.Compare(b.Runs, a.Runs), cmp.Compare(a.Hash, b.Hash))
	})
	p.Commands = p.Commands[:min(len(p.Commands), topCommands)]
	for key, all := range a.tasks {
		t := TaskRepeats{Project: key.project, WorkItem: key.workItem}
		var repeated []commandRun
		for hash, runs := range runsByCommand(all) {
			if len(runs) < 2 {
				continue
			}
			repeated = append(repeated, runs[1:]...)
			ms, _ := sumRuns(runs[1:])
			t.Commands = append(t.Commands, RepeatedCommand{Hash: hash, Text: runs[0].text, Runs: len(runs), Repeats: len(runs) - 1, DurationMs: ms})
		}
		if len(repeated) == 0 {
			continue
		}
		t.Repeats = len(repeated)
		t.DurationMs, _ = sumRuns(repeated)
		slices.SortFunc(t.Commands, func(a, b RepeatedCommand) int {
			return cmp.Or(compareTimes(a.DurationMs, b.DurationMs), cmp.Compare(b.Repeats, a.Repeats), cmp.Compare(a.Hash, b.Hash))
		})
		p.Repeats = append(p.Repeats, t)
	}
	slices.SortFunc(p.Repeats, func(a, b TaskRepeats) int {
		return cmp.Or(compareTimes(a.DurationMs, b.DurationMs), cmp.Compare(b.Repeats, a.Repeats),
			cmp.Compare(a.Project, b.Project), cmp.Compare(a.WorkItem, b.WorkItem))
	})
	return p
}

// TimeStats resume los tiempos de la telemetría y de los archivos de also, por
// proyecto y en total. Con project, solo los de ese proyecto. No escribe nada.
func TimeStats(path, project string, also ...string) (TimesReport, error) {
	rep := TimesReport{Note: timesNote, Projects: []ProjectTimes{}}
	files, closeAll, err := openEvents(path, also)
	if err != nil {
		return rep, err
	}
	defer closeAll()
	total, byProject := newTimesAcc(), map[string]*timesAcc{}
	err = scanEvents(files, project, func(ev map[string]any) {
		if !total.add(ev) {
			return
		}
		p := evStr(ev, "project")
		if byProject[p] == nil {
			byProject[p] = newTimesAcc()
		}
		byProject[p].add(ev)
	})
	if err != nil {
		return rep, err
	}
	for name, acc := range byProject {
		if name == "" {
			name = "(sin proyecto)"
		}
		rep.Projects = append(rep.Projects, acc.report(name))
	}
	slices.SortFunc(rep.Projects, func(a, b ProjectTimes) int { return cmp.Compare(a.Project, b.Project) })
	rep.Total = total.report("")
	return rep, nil
}

func minutesText(ms *int64) string {
	switch {
	case ms == nil:
		return noData
	case *ms > 0 && *ms < 6000:
		return "<0.1"
	}
	return fmt.Sprintf("%.1f", float64(*ms)/60000)
}

func (t TimeTotal) String() string {
	s := minutesText(t.DurationMs)
	if t.DurationMs != nil && t.Unmeasured > 0 {
		s += fmt.Sprintf(" (+%d %s)", t.Unmeasured, noData)
	}
	return s
}

func secondsText(ms *int64) string {
	if ms == nil {
		return noData
	}
	return fmt.Sprintf("%.1f", float64(*ms)/1000)
}

// tableText deja un texto en una línea y sin caracteres de control: el archivo
// puede venir de otra copia, y un tabulador rompería la tabla.
func tableText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// PrintTimesReport escribe el informe: cada proyecto y el total. Con onlyProject
// (--project) no repite el total, que sería igual.
func PrintTimesReport(w io.Writer, rep TimesReport, onlyProject bool) {
	fmt.Fprintf(w, "%s\n«%s»: esa duración no se midió.\n", rep.Note, noData)
	for _, p := range rep.Projects {
		fmt.Fprintf(w, "\n== PROYECTO %s ==\n", tableText(p.Project))
		printProjectTimes(w, p)
	}
	if !onlyProject || len(rep.Projects) == 0 {
		fmt.Fprintf(w, "\n== TOTAL ==\n")
		printProjectTimes(w, rep.Total)
	}
}

func printProjectTimes(w io.Writer, p ProjectTimes) {
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TIEMPO\tminutos\teventos")
	row := func(name string, t TimeTotal) { fmt.Fprintf(tw, "%s\t%s\t%d\n", tableText(name), t, t.Events) }
	row("agentes", p.Agents)
	row("comprobaciones", p.Checks.Total)
	for _, n := range p.Checks.By {
		row("· "+n.Name, n.TimeTotal)
	}
	row("espera", p.Waits.Total)
	for _, n := range p.Waits.By {
		row("· "+n.Name, n.TimeTotal)
	}
	tw.Flush()
	if len(p.Commands) > 0 {
		fmt.Fprintf(w, "\nComandos con más tiempo (máximo %d):\n", topCommands)
		fmt.Fprintln(tw, "HUELLA\tminutos\tejecuciones\tmediana (s)\tcomando")
		for _, c := range p.Commands {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", tableText(c.Hash), minutesText(c.DurationMs), c.Runs, secondsText(c.MedianMs), tableText(c.Text))
		}
		tw.Flush()
	}
	if len(p.Repeats) > 0 {
		fmt.Fprintln(w, "\nComandos repetidos en una misma tarea (sin contar la primera ejecución):")
		fmt.Fprintln(tw, "PROYECTO\tTAREA\trepeticiones\tminutos\tHUELLA\tcomando")
		for _, t := range p.Repeats {
			for _, c := range t.Commands {
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", tableText(t.Project), tableText(t.WorkItem), c.Repeats, minutesText(c.DurationMs), tableText(c.Hash), tableText(c.Text))
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t\t(toda la tarea)\n", tableText(t.Project), tableText(t.WorkItem), t.Repeats, minutesText(t.DurationMs))
		}
		tw.Flush()
	}
}
