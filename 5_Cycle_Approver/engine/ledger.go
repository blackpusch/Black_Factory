package approver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	bfcore "blackfactory/pkg/bfcore"
)

// Resultados de un hallazgo (los registra el autor con cycle outcome).
const (
	OutcomeFixed       = "fixed"       // corregido
	OutcomeFalse       = "false"       // falso positivo
	OutcomeIntentional = "intentional" // comportamiento intencional
	OutcomeIrrelevant  = "irrelevant"  // irrelevante para esta tarea
)

// Estados derivados de un hallazgo en un ciclo.
const (
	StateOpen       = "abierto"
	StateReopened   = "reabierto"    // se dio por corregido y vuelve a aparecer
	StateDisputed   = "disputado"    // se descartó (false/intentional/irrelevant) y el revisor lo vuelve a señalar
	StateClosed     = "cerrado"      // tiene resultado y no reaparece
	StateNotSeen    = "no reaparece" // sin resultado y el panel ya no lo señala
	StatePendingOut = "sin resultado"
)

// Observation es la aparición de un hallazgo en un ciclo.
type Observation struct {
	Cycle     int      `json:"cycle"`
	Severity  string   `json:"severity"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Summary   string   `json:"summary"`
	Reviewers []string `json:"reviewers"`
	Code      string   `json:"code,omitempty"` // huella de la línea de código citada (lineFingerprint)
}

// LedgerItem es un hallazgo con identificador estable entre rondas.
type LedgerItem struct {
	ID           string        `json:"id"`
	Observations []Observation `json:"observations"`
	Outcome      string        `json:"outcome,omitempty"`
	Evidence     string        `json:"evidence,omitempty"`
	OutcomeCycle int           `json:"outcome_cycle,omitempty"` // ciclo decidido en el que se registró el resultado
	OutcomeAt    string        `json:"outcome_at,omitempty"`

	// stash guarda, al repetir un ciclo, su última observación retirada: el
	// hallazgo (con su ID y su resultado) sigue disponible para emparejarlo.
	stash *Observation
}

// Ledger es el registro de hallazgos de la tarea (cycle/ledger.json).
type Ledger struct {
	Next  int          `json:"next"`
	Items []LedgerItem `json:"items"`
}

func (it LedgerItem) last() Observation {
	if len(it.Observations) == 0 && it.stash != nil {
		return *it.stash
	}
	return it.Observations[len(it.Observations)-1]
}

func (it LedgerItem) seenIn(c int) bool {
	for _, o := range it.Observations {
		if o.Cycle == c {
			return true
		}
	}
	return false
}

// State devuelve el estado del hallazgo en el ciclo c.
func (it LedgerItem) State(c int) string {
	seen := it.seenIn(c)
	earlier := it.Outcome != "" && it.OutcomeCycle < c
	switch {
	case seen && earlier && it.Outcome == OutcomeFixed:
		return StateReopened
	case seen && earlier:
		return StateDisputed
	case seen && it.Outcome == "":
		return StateOpen
	case seen:
		return StatePendingOut // resultado registrado en este mismo ciclo: lo verá la siguiente ronda
	case it.Outcome != "":
		return StateClosed
	}
	return StateNotSeen
}

func readLedger(taskDir string) (Ledger, error) {
	var l Ledger
	err := readJSON(filepath.Join(taskDir, "cycle", "ledger.json"), &l)
	if errors.Is(err, os.ErrNotExist) {
		return Ledger{Next: 1}, nil
	}
	if err != nil {
		return l, fmt.Errorf("cycle/ledger.json ilegible: %w", err)
	}
	if l.Next < 1 {
		l.Next = 1
	}
	return l, nil
}

// strip quita las observaciones del ciclo c (al repetir cycle decide sobre el
// mismo ciclo). Los hallazgos que solo existían en él se conservan, con su ID
// y su resultado, para volver a emparejarlos; prune retira los que no
// reaparecen.
func (l Ledger) strip(c int) Ledger {
	out := Ledger{Next: 1}
	for _, it := range l.Items {
		var obs []Observation
		for _, o := range it.Observations {
			if o.Cycle != c {
				obs = append(obs, o)
			}
		}
		if len(obs) == 0 && len(it.Observations) > 0 {
			last := it.Observations[len(it.Observations)-1]
			it.stash = &last
		}
		it.Observations = obs
		out.Items = append(out.Items, it)
		var n int
		if _, err := fmt.Sscanf(it.ID, "F-%d", &n); err == nil && n >= out.Next {
			out.Next = n + 1
		}
	}
	return out
}

// prune retira los hallazgos sin observaciones (solo existían en un ciclo
// repetido y no han reaparecido) y limpia los stash.
func (l Ledger) prune() Ledger {
	out := Ledger{Next: l.Next}
	for _, it := range l.Items {
		if len(it.Observations) == 0 {
			continue
		}
		it.stash = nil
		out.Items = append(out.Items, it)
	}
	return out
}

var (
	reFindingID = regexp.MustCompile(`\bF-(\d{3,})\b`)
	reWord      = regexp.MustCompile(`[\p{L}\p{N}_]{4,}`)
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range reWord.FindAllString(strings.ToLower(s), -1) {
		m[w] = true
	}
	return m
}

func similarity(a, b string) float64 {
	wa, wb := words(a), words(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	inter := 0
	for w := range wa {
		if wb[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(wa)+len(wb)-inter)
}

// MinSimilarity es el parecido mínimo de resúmenes para considerar que un
// hallazgo del mismo archivo es el mismo de una ronda anterior.
const MinSimilarity = 0.5

// MinLineSimilarity es el parecido mínimo exigido cuando coinciden archivo y
// línea: evita fundir un defecto nuevo con otro anterior en la misma línea.
const MinLineSimilarity = 0.2

// MaxEvidence limita la evidencia de un resultado (una sola línea).
const MaxEvidence = 500

// assign da a cada hallazgo consolidado del ciclo c el ID del registro:
// primero el ID que cite el revisor («F-003»), después el hallazgo anterior
// del mismo archivo con el resumen más parecido (aunque haya cambiado la
// línea) o, si coincide, la misma línea; si no, uno nuevo. Devuelve el
// registro actualizado (sin escribirlo).
func assign(prev Ledger, c int, items []*Item) Ledger {
	l := prev.strip(c)
	used := map[string]bool{}
	idx := map[string]int{}
	for i, it := range l.Items {
		idx[it.ID] = i
	}
	sort.SliceStable(items, func(i, j int) bool { return sevRank[items[i].Severity] < sevRank[items[j].Severity] })
	for _, it := range items {
		obs := Observation{Cycle: c, Severity: it.Severity, File: it.File, Line: it.Line, Summary: it.Summary, Reviewers: it.Reviewers, Code: it.Code}
		match := -1
		for _, d := range append([]string{it.Summary}, it.Details...) {
			if m := reFindingID.FindStringSubmatch(d); m != nil {
				// Un ID citado vale aunque el defecto haya cambiado de archivo.
				if i, ok := idx["F-"+m[1]]; ok && !used[l.Items[i].ID] {
					match = i
					break
				}
			}
		}
		if match < 0 {
			best := 0.0
			for i, li := range l.Items {
				if used[li.ID] || li.last().File != it.File {
					continue
				}
				s := similarity(li.last().Summary, it.Summary)
				sameCode := it.Code != "" && li.last().Code == it.Code
				if (li.last().Line == it.Line || sameCode) && s >= MinLineSimilarity && s < MinSimilarity {
					// misma línea, o el mismo código aunque se haya movido, y resumen
					// algo parecido: el mismo defecto salvo mejor candidato
					s = MinSimilarity
				}
				if s >= MinSimilarity && s > best {
					best, match = s, i
				}
			}
		}
		if match < 0 {
			l.Items = append(l.Items, LedgerItem{ID: fmt.Sprintf("F-%03d", l.Next)})
			l.Next++
			match = len(l.Items) - 1
			idx[l.Items[match].ID] = match
		}
		l.Items[match].Observations = append(l.Items[match].Observations, obs)
		used[l.Items[match].ID] = true
		it.ID = l.Items[match].ID
		it.State = l.Items[match].State(c)
	}
	return l.prune()
}

// BCSX-R22: Huella de código de los hallazgos

// lineFingerprint es la huella de la línea citada por un hallazgo: SHA-256 de
// su texto sin espacios, para reconocer el mismo defecto cuando el código se
// movió de línea entre ciclos (idea adaptada de pr-agent, MIT:
// inline_comment_dedup). Las líneas triviales (llaves, vacías, cortas) no
// tienen huella: se repiten demasiado para identificar nada.
func lineFingerprint(worktree, file string, line int) string {
	if strings.TrimSpace(worktree) == "" || line < 1 || !anchored(worktree, file, line) {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(worktree, filepath.Clean(filepath.FromSlash(file))))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if line > len(lines) {
		return ""
	}
	text := strings.Join(strings.Fields(lines[line-1]), "")
	if len(text) < MinFingerprintChars {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// MinFingerprintChars es el largo mínimo (sin espacios) de una línea con huella.
const MinFingerprintChars = 12

func writeLedger(taskDir string, l Ledger) error {
	return writeJSON(filepath.Join(taskDir, "cycle", "ledger.json"), l)
}

// RecordOutcome registra el resultado de un hallazgo señalado en el último
// ciclo decidido, con su evidencia (commit, test o justificación).
func RecordOutcome(taskDir, id, outcome, evidence string, now time.Time) (LedgerItem, error) {
	switch outcome {
	case OutcomeFixed, OutcomeFalse, OutcomeIntentional, OutcomeIrrelevant:
	default:
		return LedgerItem{}, fmt.Errorf("resultado no válido %q (fixed | false | intentional | irrelevant)", outcome)
	}
	evidence = strings.TrimSpace(evidence)
	if evidence == "" {
		return LedgerItem{}, errors.New("falta la evidencia (--evidence): commit y test que lo corrigen, o por qué no es un defecto")
	}
	if strings.ContainsAny(evidence, "\r\n") || len([]rune(evidence)) > MaxEvidence {
		return LedgerItem{}, fmt.Errorf("la evidencia debe ser una sola línea de como máximo %d caracteres", MaxEvidence)
	}
	if g4 := bfcore.ScanG4("evidencia", evidence); len(g4) > 0 {
		return LedgerItem{}, fmt.Errorf("la evidencia contiene datos sensibles (G4): %s", g4[0].Message)
	}
	unlock, err := lockTask(taskDir)
	if err != nil {
		return LedgerItem{}, err
	}
	defer unlock()
	h, err := readHistory(taskDir)
	if err != nil {
		return LedgerItem{}, err
	}
	if len(h) == 0 {
		return LedgerItem{}, errors.New("no hay ciclos decididos")
	}
	last := h[len(h)-1].Cycle
	l, err := readLedger(taskDir)
	if err != nil {
		return LedgerItem{}, err
	}
	for i, it := range l.Items {
		if it.ID != id {
			continue
		}
		if !it.seenIn(last) {
			return it, fmt.Errorf("%s no se señaló en el último ciclo (%d): no está abierto", id, last)
		}
		if it.State(last) == StateDisputed {
			return it, fmt.Errorf("%s está disputado (el autor lo marcó %s y el panel lo volvió a señalar): lo resuelve una persona, no un nuevo resultado", id, it.Outcome)
		}
		l.Items[i].Outcome, l.Items[i].Evidence, l.Items[i].OutcomeCycle, l.Items[i].OutcomeAt = outcome, evidence, last, now.Format(time.RFC3339)
		return l.Items[i], writeLedger(taskDir, l)
	}
	return LedgerItem{}, fmt.Errorf("no existe el hallazgo %s", id)
}
