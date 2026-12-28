// Package approver implementa el equipo 5_Cycle_Approver de Black Factory:
// consolida los informes del panel de 4_Revisores, agrupa los hallazgos
// duplicados y decide entre aprobar (hacia 6_Filtro_de_Riesgo), devolver
// feedback a 3_Builder o escalar a una persona al agotar los ciclos.
package approver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

// Veredictos.
const (
	VerdictApprove  = "APPROVE"  // sin hallazgos bloqueantes: pasa a 6_Filtro_de_Riesgo
	VerdictRework   = "REWORK"   // hay bloqueantes y quedan ciclos: vuelve a 3_Builder
	VerdictEscalate = "ESCALATE" // hay bloqueantes y no quedan ciclos: decide una persona
	// VerdictIncomplete: sin bloqueantes, pero la construcción no terminó con
	// evidencia válida. No consume ciclo ni se registra en el historial.
	VerdictIncomplete = "INCOMPLETE"
)

// DefaultMaxCycles es el número máximo de ciclos de revisión por defecto.
const DefaultMaxCycles = 3

// Item es un hallazgo consolidado: los de varios revisores sobre el mismo
// archivo:línea se agrupan y conservan la severidad más alta.
type Item struct {
	ID        string   `json:"id"` // identificador estable entre rondas (cycle/ledger.json)
	State     string   `json:"-"`  // estado en el registro al decidir (solo para el informe)
	Summary   string   `json:"summary"`
	Severity  string   `json:"severity"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Reviewers []string `json:"reviewers"`
	Details   []string `json:"details"` // «resumen — escenario (revisor)», sin repetir
	Code      string   `json:"-"`       // huella de la línea citada (lineFingerprint)
	// Confianza más alta declarada por los revisores (1-10); 0 si ninguno la
	// declaró o alguno la omitió, y entonces cuenta como plena.
	Confidence int `json:"confidence,omitempty"`
}

// Decision es la decisión de un ciclo (cycle/decision.json).
type Decision struct {
	Verdict   string   `json:"verdict"`
	Reason    string   `json:"reason"`
	Cycle     int      `json:"cycle"`
	MaxCycles int      `json:"max_cycles"`
	Maturity  string   `json:"maturity,omitempty"`
	Tier      int      `json:"tier"`
	Base      string   `json:"base"`
	Head      string   `json:"head"`
	Dirty     string   `json:"dirty"`
	Reviewers []string `json:"reviewers"` // informes vigentes considerados
	Blocking  []Item   `json:"blocking"`
	Notes     []Item   `json:"notes"`
	Missing   []string `json:"missing"`            // lo que falta para dar la construcción por terminada
	Disputed  []string `json:"disputed,omitempty"` // bloqueantes descartados por el autor que el panel vuelve a señalar
	Report    string   `json:"report"`             // cycle/cycle-NN.md
	DecidedAt string   `json:"decided_at"`
}

// Entry es una línea del historial de ciclos (cycle/history.json).
type Entry struct {
	Cycle     int    `json:"cycle"`
	Head      string `json:"head"`
	Dirty     string `json:"dirty"`
	Verdict   string `json:"verdict"`
	MaxCycles int    `json:"max_cycles"` // fijado en la primera decisión de la tarea
	DecidedAt string `json:"decided_at"`
}

var sevRank = map[string]int{"P0": 0, "P1": 1, "P2": 2, "P3": 3}

// Blocking indica si una severidad bloquea la aprobación (perfil prod).
func Blocking(sev string) bool { return BlockingFor(sev, bfcore.MaturityProd) }

// BlockingFor indica si una severidad bloquea la aprobación según la madurez
// ("prod": P0 y P1; "beta": solo P0).
func BlockingFor(sev, maturity string) bool {
	if maturity == bfcore.MaturityBeta {
		return sev == "P0"
	}
	return sev == "P0" || sev == "P1"
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func readHistory(taskDir string) ([]Entry, error) {
	var h []Entry
	err := readJSON(filepath.Join(taskDir, "cycle", "history.json"), &h)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("historial de ciclos ilegible: %w", err)
	}
	return h, nil
}

type config struct {
	MaxCycles int    `json:"max_cycles"`
	Maturity  string `json:"maturity,omitempty"`
}

// fixedConfig devuelve el máximo de ciclos y la madurez fijados en la primera
// decisión (cycle/config.json; o el del historial), o 0/"" si aún no hay ninguna.
func fixedConfig(taskDir string, h []Entry) (int, string, error) {
	var c config
	err := readJSON(filepath.Join(taskDir, "cycle", "config.json"), &c)
	switch {
	case err == nil:
		if c.MaxCycles < 1 {
			return 0, "", fmt.Errorf("cycle/config.json sin máximo de ciclos válido")
		}
		mat := strings.TrimSpace(c.Maturity)
		if mat == "" {
			mat = bfcore.MaturityProd
		}
		if err := bfcore.ValidateMaturity(mat); err != nil {
			return 0, "", fmt.Errorf("cycle/config.json con madurez inválida: %w", err)
		}
		return c.MaxCycles, mat, nil
	case !errors.Is(err, os.ErrNotExist):
		return 0, "", fmt.Errorf("cycle/config.json ilegible: %w", err)
	case len(h) > 0:
		if h[0].MaxCycles < 1 {
			return 0, "", fmt.Errorf("historial de ciclos sin máximo válido")
		}
		return h[0].MaxCycles, "", nil
	}
	return 0, "", nil
}

// cycleFor devuelve el número de ciclo del estado (head, dirty): el ya
// registrado si se decidió antes sobre el mismo código, o el siguiente.
func cycleFor(h []Entry, head, dirty string) int {
	max := 0
	for _, e := range h {
		if e.Head == head && e.Dirty == dirty {
			return e.Cycle
		}
		if e.Cycle > max {
			max = e.Cycle
		}
	}
	return max + 1
}

// Consolidate agrupa los hallazgos por archivo:línea y los separa en
// bloqueantes (P0/P1) y notas (P2/P3), ordenados por severidad y ubicación.
func Consolidate(reports []reviewers.Report) (blocking, notes []Item) {
	return ConsolidateFor(reports, bfcore.MaturityProd)
}

// ConsolidateFor agrupa los hallazgos por archivo:línea y los separa en
// bloqueantes y notas según la madurez ("prod" o "beta").
func ConsolidateFor(reports []reviewers.Report, maturity string) (blocking, notes []Item) {
	byKey := map[string]*Item{}
	var keys []string
	for _, r := range reports {
		for _, f := range r.Findings {
			k := fmt.Sprintf("%s:%d", f.File, f.Line)
			it, ok := byKey[k]
			if !ok {
				it = &Item{Severity: f.Severity, File: f.File, Line: f.Line, Summary: f.Summary, Confidence: f.Confidence}
				byKey[k] = it
				keys = append(keys, k)
			} else if it.Confidence != 0 && (f.Confidence == 0 || f.Confidence > it.Confidence) {
				it.Confidence = f.Confidence
			}
			if sevRank[f.Severity] < sevRank[it.Severity] {
				it.Severity = f.Severity
			}
			if !contains(it.Reviewers, r.Reviewer) {
				it.Reviewers = append(it.Reviewers, r.Reviewer)
			}
			d := fmt.Sprintf("[%s] %s — %s (%s)", f.Severity, f.Summary, f.Scenario, r.Reviewer)
			if !contains(it.Details, d) {
				it.Details = append(it.Details, d)
			}
		}
	}
	for _, k := range keys {
		it := *byKey[k]
		sort.Strings(it.Reviewers)
		if BlockingFor(it.Severity, maturity) {
			blocking = append(blocking, it)
		} else {
			notes = append(notes, it)
		}
	}
	sortItems(blocking)
	sortItems(notes)
	return blocking, notes
}

func sortItems(s []Item) {
	sort.SliceStable(s, func(i, j int) bool {
		if sevRank[s[i].Severity] != sevRank[s[j].Severity] {
			return sevRank[s[i].Severity] < sevRank[s[j].Severity]
		}
		if s[i].File != s[j].File {
			return s[i].File < s[j].File
		}
		return s[i].Line < s[j].Line
	})
}

func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

// Evaluate calcula la decisión del ciclo actual sin escribir nada. Exige un
// panel completo y vigente (review status). 6_Filtro_de_Riesgo puede usarla
// para recalcular la decisión en lugar de fiarse de decision.json.
//
// maxCycles = 0 usa el máximo registrado en el historial (o DefaultMaxCycles
// si es la primera decisión). El máximo queda fijado en la primera decisión:
// pedir otro distinto después es un error.
func Evaluate(taskDir string, maxCycles int) (Decision, error) {
	d, _, err := evaluate(taskDir, maxCycles)
	return d, err
}

func evaluate(taskDir string, maxCycles int) (Decision, Ledger, error) {
	if maxCycles < 0 {
		return Decision{}, Ledger{}, fmt.Errorf("el máximo de ciclos debe ser al menos 1")
	}
	h, err := readHistory(taskDir)
	if err != nil {
		return Decision{}, Ledger{}, err
	}
	fixed, fixedMaturity, err := fixedConfig(taskDir, h)
	if err != nil {
		return Decision{}, Ledger{}, err
	}
	if fixed > 0 {
		if maxCycles != 0 && maxCycles != fixed {
			return Decision{}, Ledger{}, fmt.Errorf("el máximo de ciclos de esta tarea quedó fijado en %d en la primera decisión", fixed)
		}
		maxCycles = fixed
	} else if maxCycles == 0 {
		maxCycles = DefaultMaxCycles
	}
	var p reviewers.PacketInfo
	if err := readJSON(filepath.Join(taskDir, "review", "packet.json"), &p); err != nil {
		return Decision{}, Ledger{}, fmt.Errorf("no hay paquete de revisión legible (ejecuta review packet): %w", err)
	}
	maturity := strings.TrimSpace(p.Maturity)
	var man builder.Manifest
	if err := readJSON(filepath.Join(taskDir, "build.json"), &man); err == nil && strings.TrimSpace(man.Maturity) != "" {
		maturity = strings.TrimSpace(man.Maturity)
	}
	if maturity == "" {
		maturity = bfcore.MaturityProd
	}
	if err := bfcore.ValidateMaturity(maturity); err != nil {
		return Decision{}, Ledger{}, err
	}
	if fixedMaturity != "" && fixedMaturity != maturity {
		return Decision{}, Ledger{}, fmt.Errorf("la madurez de esta tarea quedó fijada en %q en la primera decisión (actual: %q)", fixedMaturity, maturity)
	}
	st, err := reviewers.GetStatus(taskDir)
	if err != nil {
		return Decision{}, Ledger{}, err
	}
	if !st.Current {
		return Decision{}, Ledger{}, fmt.Errorf("el worktree cambió desde el paquete de revisión: repite review packet y el panel")
	}
	if !st.Complete {
		return Decision{}, Ledger{}, fmt.Errorf("panel incompleto: faltan %s", strings.Join(st.Missing, ", "))
	}
	var reports []reviewers.Report
	for _, r := range st.Submitted {
		var rep reviewers.Report
		if err := readJSON(filepath.Join(taskDir, "review", r+".json"), &rep); err != nil {
			return Decision{}, Ledger{}, fmt.Errorf("informe %s ilegible: %w", r, err)
		}
		if rep.PacketHead != p.Head || rep.PacketDirty != p.DirtyHash {
			return Decision{}, Ledger{}, fmt.Errorf("el paquete cambió durante la evaluación: repite cycle decide")
		}
		reports = append(reports, rep)
	}
	d := Decision{
		Cycle: cycleFor(h, p.Head, p.DirtyHash), MaxCycles: maxCycles, Maturity: maturity, Tier: p.Tier,
		Base: p.Base, Head: p.Head, Dirty: p.DirtyHash, Reviewers: st.Submitted,
	}
	d.Blocking, d.Notes = ConsolidateFor(reports, maturity)
	prevLedger, err := readLedger(taskDir)
	if err != nil {
		return Decision{}, Ledger{}, err
	}
	var ptrs []*Item
	for i := range d.Blocking {
		ptrs = append(ptrs, &d.Blocking[i])
	}
	for i := range d.Notes {
		ptrs = append(ptrs, &d.Notes[i])
	}
	for _, it := range ptrs {
		it.Code = lineFingerprint(p.Worktree, it.File, it.Line)
	}
	led := assign(prevLedger, d.Cycle, ptrs)
	if d.Cycle >= 2 {
		applyDeltaGate(&d, prevLedger, h, p)
	}
	applyAnchorGate(&d, p.Worktree)
	applyConfidenceGate(&d)
	for _, it := range d.Blocking {
		if it.State == StateDisputed {
			d.Disputed = append(d.Disputed, it.ID)
		}
	}
	comp, err := builder.Completion(taskDir)
	if err != nil {
		return Decision{}, Ledger{}, err
	}
	d.Missing = comp.Missing
	escalated := 0
	for _, e := range h {
		if e.Verdict == VerdictEscalate && e.Cycle != d.Cycle {
			escalated = e.Cycle
			break
		}
	}
	switch {
	case escalated > 0:
		d.Verdict = VerdictEscalate
		d.Reason = fmt.Sprintf("la tarea se escaló en el ciclo %d: solo una persona puede resolverla; el motor no vuelve a aprobar", escalated)
	case len(d.Disputed) > 0:
		d.Verdict = VerdictEscalate
		d.Reason = fmt.Sprintf("hallazgo(s) bloqueante(s) descartado(s) por el autor y vuelto(s) a señalar por el panel (%s): decide una persona", strings.Join(d.Disputed, ", "))
	case len(d.Blocking) == 0 && !comp.Complete:
		d.Verdict = VerdictIncomplete
		d.Reason = fmt.Sprintf("sin hallazgos bloqueantes, pero la construcción no está completa (%d pendiente(s))", len(d.Missing))
	case len(d.Blocking) == 0:
		d.Verdict = VerdictApprove
		if len(st.Required) == 0 {
			d.Reason = "nivel 0: sin revisores obligatorios"
		} else {
			d.Reason = fmt.Sprintf("sin hallazgos bloqueantes (%d nota(s) P2/P3)", len(d.Notes))
		}
	case d.Cycle < maxCycles:
		d.Verdict = VerdictRework
		d.Reason = fmt.Sprintf("%d hallazgo(s) bloqueante(s) P0/P1; ciclo %d de %d", len(d.Blocking), d.Cycle, maxCycles)
	default:
		d.Verdict = VerdictEscalate
		d.Reason = fmt.Sprintf("%d hallazgo(s) bloqueante(s) P0/P1 tras agotar %d ciclo(s): decide una persona", len(d.Blocking), maxCycles)
	}
	// Una escalada registrada en este mismo ciclo es terminal: repetir la
	// decisión con otros informes sobre el mismo código no la deshace.
	for _, e := range h {
		if e.Cycle == d.Cycle && e.Verdict == VerdictEscalate && d.Verdict != VerdictEscalate {
			d.Verdict = VerdictEscalate
			d.Reason = fmt.Sprintf("el ciclo %d ya se escaló: repetir la decisión no la deshace; decide una persona", d.Cycle)
		}
	}
	d.Report = filepath.ToSlash(filepath.Join("cycle", fmt.Sprintf("cycle-%02d.md", d.Cycle)))
	if d.Verdict == VerdictIncomplete {
		d.Report = "cycle/incomplete.md"
	}
	return d, led, nil
}

// Decide evalúa el ciclo y registra la decisión: cycle/decision.json,
// cycle/cycle-NN.md (con el feedback para 3_Builder si hay que corregir) y
// cycle/history.json. Repetirlo sobre el mismo código no consume otro ciclo.
func Decide(taskDir string, maxCycles int, now time.Time) (Decision, error) {
	unlock, err := lockTask(taskDir)
	if err != nil {
		return Decision{}, err
	}
	defer unlock()
	d, led, err := evaluate(taskDir, maxCycles)
	if err != nil {
		return d, err
	}
	d.DecidedAt = now.Format(time.RFC3339)
	dir := filepath.Join(taskDir, "cycle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return d, err
	}
	// La primera decisión, sea cual sea su veredicto, fija el máximo y la madurez.
	if _, err := os.Stat(filepath.Join(dir, "config.json")); errors.Is(err, os.ErrNotExist) {
		if err := writeJSON(filepath.Join(dir, "config.json"), config{MaxCycles: d.MaxCycles, Maturity: d.Maturity}); err != nil {
			return d, err
		}
	}
	if err := os.WriteFile(filepath.Join(taskDir, filepath.FromSlash(d.Report)), []byte(renderReport(taskDir, d, led)), 0o644); err != nil {
		return d, err
	}
	// El registro se guarda también en INCOMPLETE: sus IDs existen. Si el
	// código cambia, el siguiente estado reutiliza ese número de ciclo y sus
	// observaciones se recalculan.
	if err := writeLedger(taskDir, led); err != nil {
		return d, err
	}
	if d.Verdict == VerdictIncomplete {
		// No es una decisión de ciclo: no consume ciclo.
		return d, writeJSON(filepath.Join(dir, "decision.json"), d)
	}
	h, _ := readHistory(taskDir)
	e := Entry{Cycle: d.Cycle, Head: d.Head, Dirty: d.Dirty, Verdict: d.Verdict, MaxCycles: d.MaxCycles, DecidedAt: d.DecidedAt}
	replaced := false
	for i := range h {
		if h[i].Cycle == d.Cycle {
			h[i], replaced = e, true
		}
	}
	if !replaced {
		h = append(h, e)
	}
	if err := writeJSON(filepath.Join(dir, "history.json"), h); err != nil {
		return d, err
	}
	return d, writeJSON(filepath.Join(dir, "decision.json"), d)
}

func writeJSON(path string, v any) error { return WriteJSONAtomic(path, v) }

// WriteJSONAtomic escribe v como JSON indentado de forma atómica, con un
// temporal único en el mismo directorio (dos escritores no comparten archivo).
// La usa también 6_Filtro_de_Riesgo.
func WriteJSONAtomic(path string, v any) error {
	js, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(append(js, '\n')); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func renderItems(b *strings.Builder, items []Item, checkbox bool) {
	for _, it := range items {
		box := ""
		if checkbox {
			box = "[ ] "
		}
		state := ""
		if it.State != "" && it.State != StateOpen {
			state = " — " + it.State
		}
		fmt.Fprintf(b, "- %s%s [%s] %s:%d (%s)%s\n", box, it.ID, it.Severity, it.File, it.Line, strings.Join(it.Reviewers, ", "), state)
		for _, d := range it.Details {
			fmt.Fprintf(b, "  - %s\n", d)
		}
	}
}

func renderReport(taskDir string, d Decision, led Ledger) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Ciclo %d de %d: %s\n\n", d.Cycle, d.MaxCycles, d.Verdict)
	matLine := ""
	if d.Maturity != "" {
		matLine = fmt.Sprintf("- Madurez: `%s`\n", d.Maturity)
	}
	fmt.Fprintf(&b, "- Tarea: `%s`\n%s- Nivel de riesgo: %d\n- Commit revisado: `%s` (base `%s`)\n- Revisores: %s\n- Motivo: %s\n\n",
		filepath.ToSlash(taskDir), matLine, d.Tier, d.Head, d.Base, orNone(d.Reviewers), d.Reason)
	if len(d.Blocking) > 0 {
		b.WriteString("## Hallazgos bloqueantes (P0/P1)\n\n")
		renderItems(&b, d.Blocking, d.Verdict == VerdictRework)
		b.WriteString("\n")
	}
	if len(d.Notes) > 0 {
		b.WriteString("## Notas no bloqueantes (P2/P3)\n\n")
		renderItems(&b, d.Notes, false)
		b.WriteString("\n")
	}
	if len(d.Missing) > 0 {
		b.WriteString("## Construcción incompleta\n\n")
		for _, m := range d.Missing {
			fmt.Fprintf(&b, "- [ ] %s\n", m)
		}
		b.WriteString("\n")
	}
	if len(led.Items) > 0 {
		b.WriteString("## Registro de hallazgos (todas las rondas)\n\n| ID | Severidad | Ubicación | Estado | Resultado |\n| :--- | :--- | :--- | :--- | :--- |\n")
		for _, it := range led.Items {
			o := it.last()
			res := "—"
			if it.Outcome != "" {
				res = fmt.Sprintf("%s (ciclo %d): %s", it.Outcome, it.OutcomeCycle, strings.ReplaceAll(it.Evidence, "|", "/"))
			}
			fmt.Fprintf(&b, "| %s | %s | %s:%d (ciclo %d) | %s | %s |\n", it.ID, o.Severity, o.File, o.Line, o.Cycle, it.State(d.Cycle), res)
		}
		b.WriteString("\nEl autor registra el resultado de cada hallazgo con `cycle outcome <dir-tarea> <ID> --status fixed|false|intentional|irrelevant --evidence \"…\"`. Un bloqueante descartado que el panel vuelve a señalar se escala a una persona.\n\n")
	}
	b.WriteString("## Siguiente paso\n\n")
	switch d.Verdict {
	case VerdictApprove:
		b.WriteString("Entrega a `6_Filtro_de_Riesgo`. Las notas P2/P3 viajan como información, no bloquean.\n")
	case VerdictRework:
		b.WriteString(`Para ` + "`3_Builder`" + `:

1. Ejecuta ` + "`build rework`" + `: abre en el anillo de gengis un chunk de corrección con estos hallazgos. El Chef corrige **solo** los bloqueantes, dentro del alcance, y siguen ` + "`gengis check`" + `, ` + "`gengis decide`" + ` y ` + "`build evidence`" + `.
2. (Si se corrigió fuera de gengis: commit y ` + "`build reverify`" + ` con el worktree limpio; sin esa reverificación en 0 no se aprueba.)
3. Regenera el paquete (` + "`review packet`" + `), lanza de nuevo el panel completo y ejecuta ` + "`cycle decide`" + `.

Si un hallazgo te parece incorrecto, no lo ignores: déjalo sin corregir y explícalo en el commit; el siguiente panel o la persona que reciba la escalada lo valorará.
`)
	case VerdictIncomplete:
		b.WriteString("Completa lo pendiente: cierra los chunks con gengis (check/decide), ejecuta `build evidence`, regenera el paquete (`review packet`), repite el panel si el nivel lo exige y vuelve a `cycle decide`. Esta decisión no consume ciclo.\n")
	case VerdictEscalate:
		b.WriteString("Se agotaron los ciclos automáticos. Una persona debe decidir: corregir a mano, aceptar el riesgo de forma explícita o descartar la tarea. El agente no puede aprobar en su nombre.\n")
	}
	return b.String()
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "ninguno"
	}
	return strings.Join(s, ", ")
}

// Verify comprueba que la última decisión registrada sigue valiendo: el
// worktree no cambió y recalcularla (con el máximo del historial) da la misma
// decisión completa. Devuelve la recalculada, no la del archivo.
func Verify(taskDir string) (Decision, error) {
	var d Decision
	if err := readJSON(filepath.Join(taskDir, "cycle", "decision.json"), &d); err != nil {
		return d, fmt.Errorf("no hay decisión registrada (ejecuta cycle decide): %w", err)
	}
	now, err := Evaluate(taskDir, 0)
	if err != nil {
		return d, fmt.Errorf("la decisión ya no vale: %w", err)
	}
	if now.Head != d.Head || now.Dirty != d.Dirty || now.Cycle != d.Cycle {
		return d, fmt.Errorf("la decisión es de otro estado del worktree: ejecuta cycle decide")
	}
	if now.Verdict != d.Verdict {
		return d, fmt.Errorf("la decisión registrada (%s) no coincide con la recalculada (%s)", d.Verdict, now.Verdict)
	}
	now.DecidedAt = d.DecidedAt
	if d.Maturity == "" && now.Maturity == bfcore.MaturityProd {
		now.Maturity = ""
	}
	if legacyDecision(d) {
		// decision.json anterior al registro de hallazgos: sin IDs ni resúmenes.
		clearIDs(now.Blocking)
		clearIDs(now.Notes)
	}
	a, _ := json.Marshal(now)
	b, _ := json.Marshal(d)
	if string(a) != string(b) {
		return d, fmt.Errorf("la decisión registrada no coincide con la recalculada (nivel, revisores, hallazgos o máximo de ciclos editados)")
	}
	return now, nil
}

func legacyDecision(d Decision) bool {
	for _, it := range append(append([]Item{}, d.Blocking...), d.Notes...) {
		if it.ID == "" {
			return true
		}
	}
	return false
}

func clearIDs(items []Item) {
	for i := range items {
		items[i].ID, items[i].Summary = "", ""
	}
}

// ErrBusy indica que otro proceso está escribiendo el ciclo de la misma tarea.
var ErrBusy = errors.New("otra decisión o resultado se está registrando en esta tarea: reintenta en unos segundos")

// lockStale es la antigüedad a partir de la cual un bloqueo se considera
// abandonado (proceso interrumpido).
const lockStale = 10 * time.Minute

// lockTask serializa las escrituras de cycle/ de una tarea (decisión,
// historial y registro de hallazgos) entre procesos.
func lockTask(taskDir string) (func(), error) {
	dir := filepath.Join(taskDir, "cycle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lock := filepath.Join(dir, ".lock")
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(lock) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, serr := os.Stat(lock); serr == nil && time.Since(info.ModTime()) > lockStale {
			os.Remove(lock)
			continue
		}
		return nil, ErrBusy
	}
	return nil, ErrBusy
}

const deltaMarginLines = 15

func applyDeltaGate(d *Decision, prevLedger Ledger, h []Entry, p reviewers.PacketInfo) {
	prevIDs := make(map[string]bool, len(prevLedger.Items))
	for _, it := range prevLedger.Items {
		for _, o := range it.Observations {
			if o.Cycle < d.Cycle {
				prevIDs[it.ID] = true
				break
			}
		}
	}
	reworkRanges := p.ReworkRanges
	if len(reworkRanges) == 0 {
		prevHead := strings.TrimSpace(p.PrevCycleHead)
		if prevHead == "" {
			prevCycle := 0
			for _, e := range h {
				if e.Cycle < d.Cycle && e.Cycle > prevCycle {
					prevCycle = e.Cycle
					prevHead = strings.TrimSpace(e.Head)
				}
			}
		}
		if prevHead != "" && strings.TrimSpace(p.Worktree) != "" {
			r, _, err := reviewers.DiffRanges(p.Worktree, prevHead)
			if errors.Is(err, reviewers.ErrMergeInRange) {
				// La rama destino se fusionó en el ciclo: la ronda es completa
				// y ningún hallazgo se degrada por estar fuera de delta.
				return
			}
			if err == nil {
				reworkRanges = r
			}
		}
	}
	tag := fmt.Sprintf("[fuera-de-delta-ciclo-%d]", d.Cycle)
	var kept []Item
	degraded := false
	for _, it := range d.Blocking {
		if prevIDs[it.ID] || it.Severity == "P0" || inDeltaRanges(reworkRanges, it.File, it.Line, deltaMarginLines) {
			kept = append(kept, it)
			continue
		}
		if !strings.Contains(it.Summary, tag) {
			it.Summary += " " + tag
		}
		if !contains(it.Details, tag) {
			it.Details = append(it.Details, tag)
		}
		d.Notes = append(d.Notes, it)
		degraded = true
	}
	if degraded {
		d.Blocking = kept
		sortItems(d.Notes)
	}
}

func inDeltaRanges(ranges map[string][]reviewers.LineRange, file string, line, margin int) bool {
	for _, r := range ranges[file] {
		start := r.Start - margin
		if start < 1 {
			start = 1
		}
		end := r.End + margin
		if line >= start && line <= end {
			return true
		}
	}
	return false
}

// anchorTag marca un hallazgo cuya ubicación no existe en el worktree.
const anchorTag = "[sin-anclaje]"

// BCSX-R21: Anclaje de hallazgos

// applyAnchorGate degrada a nota un hallazgo bloqueante (salvo P0) cuya
// ubicación es imposible: la línea supera el largo del archivo, el archivo no
// existe y la línea es mayor que 1 (un archivo que falta se cita en la 1), o
// la ruta sale del worktree. Un hallazgo en un archivo que no cambió sigue
// valiendo: solo se descartan ubicaciones inventadas (idea adaptada de
// pr-agent, MIT: suggestion_checks).
func applyAnchorGate(d *Decision, worktree string) {
	if strings.TrimSpace(worktree) == "" {
		return
	}
	var kept []Item
	moved := false
	for _, it := range d.Blocking {
		if it.Severity == "P0" || anchored(worktree, it.File, it.Line) {
			kept = append(kept, it)
			continue
		}
		if !strings.Contains(it.Summary, anchorTag) {
			it.Summary += " " + anchorTag
		}
		if !contains(it.Details, anchorTag) {
			it.Details = append(it.Details, anchorTag)
		}
		d.Notes = append(d.Notes, it)
		moved = true
	}
	if moved {
		d.Blocking = kept
		sortItems(d.Notes)
	}
}

func anchored(worktree, file string, line int) bool {
	clean := filepath.Clean(filepath.FromSlash(file))
	// IsLocal rechaza rutas absolutas, con raíz («\etc» en Windows), con
	// unidad o que suben con «..».
	if !filepath.IsLocal(clean) || strings.HasPrefix(file, "/") || strings.HasPrefix(file, "\\") {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(worktree, clean))
	if err != nil {
		return line <= 1
	}
	n := strings.Count(string(raw), "\n")
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		n++
	}
	return line <= max(n, 1)
}

// MinBlockingConfidence es la confianza mínima (1-10) con la que un hallazgo
// P1 bloquea. Un hallazgo sin confianza declarada cuenta como plena.
const MinBlockingConfidence = 7

// BCSX-R23: Confianza mínima para bloquear

// FindingBlocks es la regla de qué hallazgo bloquea la aprobación según su
// severidad, su confianza declarada (0 = sin declarar) y la madurez: la
// severidad debe bloquear según BlockingFor y, salvo P0, la confianza debe
// faltar o ser al menos MinBlockingConfidence.
func FindingBlocks(severity string, confidence int, maturity string) bool {
	if !BlockingFor(severity, maturity) {
		return false
	}
	return severity == "P0" || confidence == 0 || confidence >= MinBlockingConfidence
}

// applyConfidenceGate degrada a nota un bloqueante (salvo P0) cuya confianza
// declarada más alta es menor que MinBlockingConfidence: un defecto que ningún
// revisor da por probable no frena la aprobación (idea adaptada de pr-agent,
// MIT: confidence de key_issues_to_review).
func applyConfidenceGate(d *Decision) {
	var kept []Item
	moved := false
	for _, it := range d.Blocking {
		// d.Blocking solo contiene severidades que ya bloquean según la madurez
		// (ConsolidateFor), así que aquí la regla solo decide por la confianza.
		if FindingBlocks(it.Severity, it.Confidence, d.Maturity) {
			kept = append(kept, it)
			continue
		}
		tag := fmt.Sprintf("[confianza-%d]", it.Confidence)
		if !strings.Contains(it.Summary, tag) {
			it.Summary += " " + tag
		}
		if !contains(it.Details, tag) {
			it.Details = append(it.Details, tag)
		}
		d.Notes = append(d.Notes, it)
		moved = true
	}
	if moved {
		d.Blocking = kept
		sortItems(d.Notes)
	}
}
