package specwriter

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

// Issue es un incumplimiento del gate.
type Issue struct {
	Section string `json:"section,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	switch {
	case i.Line > 0:
		return fmt.Sprintf("línea %d: %s", i.Line, i.Message)
	case i.Section != "":
		return i.Section + ": " + i.Message
	}
	return i.Message
}

// Report es el resultado de Gate.
type Report struct {
	Path   string  `json:"path"`
	Type   string  `json:"type"`
	Status string  `json:"status"`
	OK     bool    `json:"ok"`
	Issues []Issue `json:"issues"`
}

var (
	reFence     = regexp.MustCompile("^(`{3,}|~{3,})")
	reTask      = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+\S`)
	reTaskCheck = regexp.MustCompile(`^\s*[-*]\s+\[[ xX]\]\s+\S.*?\s(—|--)\s+\S`)
	reReference = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?\**reference\**\s*:\s*\S`)
)

// Gate comprueba un documento FTD o spec. Con contentOnly, una spec se evalúa
// solo por contenido (lista para aprobar); sin él, además debe estar aprobada.
func Gate(path string, contentOnly bool) (Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	doc, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return Report{}, err
	}
	r := Report{Path: path, Type: doc.Meta.Type, Status: doc.Meta.Status}
	add := func(sec, msg string) { r.Issues = append(r.Issues, Issue{Section: sec, Message: msg}) }

	for _, v := range bfcore.ValidateDocumentMeta(doc) {
		r.Issues = append(r.Issues, Issue{Line: v.Line, Message: v.Message})
	}
	for _, g := range bfcore.ScanG4(filepath.Base(path), doc.Raw) {
		r.Issues = append(r.Issues, Issue{Line: g.Line, Message: g.Message})
	}
	for _, l := range doc.Links {
		if l.Path == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.FromSlash(l.Path))); err != nil {
			r.Issues = append(r.Issues, Issue{Line: l.Line, Message: "enlace relativo roto: " + l.Target + " (brain verify fallaría)"})
		}
	}
	secs := parseSections(doc.Body)

	switch doc.Meta.Type {
	case TypeFTD:
		requireSections(secs, FTDSections, add)
		if doc.Meta.Status == StatusPromoted {
			add("status", "FTD promovido a spec ASDD ("+strings.Trim(doc.Meta.Extra["promoted_to"], `"`)+"): se construye desde la spec y su plan")
		} else if doc.Meta.Status != StatusInProgress && doc.Meta.Status != StatusDone {
			add("status", "valor no permitido (in-progress | done): "+doc.Meta.Status)
		}
		for _, h := range []string{"## Intent", "## Scope", "## Next"} {
			if s, ok := secs[h]; ok && !s.hasOwnContent() {
				add(h, "sin contenido propio")
			}
		}
		open, done, bad := s(secs, "## Checklist").tasks()
		if open+done == 0 {
			add("## Checklist", "sin tareas («- [ ] tarea — comprobación»)")
		}
		if dOpen, _, dBad := s(secs, "## Scope").tasks(); dOpen > 0 || dBad > 0 {
			add("## Scope", fmt.Sprintf("%d decisión(es) heredadas sin resolver («- [x] Decisión: … — resolución»)", dOpen+dBad))
		}
		if bad > 0 {
			add("## Checklist", fmt.Sprintf("%d tarea(s) sin «— comprobación que la demuestra»", bad))
		}
		if done > 0 && !s(secs, "## Evidence").hasOwnContent() {
			add("## Evidence", fmt.Sprintf("%d tarea(s) marcadas como hechas sin evidencia registrada", done))
		}
		if doc.Meta.Status == StatusDone && open > 0 {
			add("## Checklist", fmt.Sprintf("status done con %d tarea(s) sin completar", open))
		}
	case TypeSpec:
		requireSections(secs, SpecSections, add)
		for _, h := range SpecSections[:5] {
			if sec, ok := secs[h]; ok && !sec.hasOwnContent() {
				add(h, "sin contenido propio")
			}
		}
		if sec, ok := secs["## Expected result"]; ok && !sec.hasReference() {
			add("## Expected result", "falta la línea «Reference: …» con la referencia aprobada por el humano")
		}
		open, resolved, bad := s(secs, "## Open decisions").tasks()
		if n := s(secs, "## Open decisions").unresolvedDependencies(); n > 0 {
			bad += n
			resolved -= n
		}
		if open > 0 {
			add("## Open decisions", fmt.Sprintf("%d decisión(es) sin resolver", open))
		}
		if bad > 0 {
			add("## Open decisions", fmt.Sprintf("%d decisión(es) sin «— resolución»", bad))
		}
		if seeded, err := strconv.Atoi(strings.TrimSpace(doc.Meta.Extra["decisions_seeded"])); err != nil {
			add("decisions_seeded", "falta o no es un número (lo escribe spec new)")
		} else if resolved < seeded {
			add("## Open decisions", fmt.Sprintf("el WorkItem dejó %d decisión(es) y solo hay %d resuelta(s): no se pueden borrar", seeded, resolved))
		}
		switch doc.Meta.Status {
		case StatusDraft, StatusApproved:
		default:
			add("status", "valor no permitido (draft | approved): "+doc.Meta.Status)
		}
		if !contentOnly {
			ex := doc.Meta.Extra
			if doc.Meta.Status != StatusApproved || strings.TrimSpace(ex["approved_by"]) == "" || strings.TrimSpace(ex["approved_at"]) == "" {
				add("status", "la spec no está aprobada por una persona (spec approve)")
			} else if strings.TrimSpace(ex["approval_hash"]) != BodyHash(doc.Body) {
				add("status", "el contenido cambió después de la aprobación (o approval_hash no coincide): vuelve a aprobar con spec approve")
			}
		}
	case TypePlan:
		requireSections(secs, PlanSections, add)
		if doc.Meta.Status != StatusInProgress && doc.Meta.Status != StatusDone {
			add("status", "valor no permitido (in-progress | done): "+doc.Meta.Status)
		}
		if strings.TrimSpace(doc.Meta.Extra["spec"]) == "" {
			add("spec", "falta el id de la spec aprobada de la que sale el plan")
		}
		if sec, ok := secs["## Approach"]; ok && !sec.hasOwnContent() {
			add("## Approach", "sin contenido propio")
		}
		open, done, bad := s(secs, "## Tasks").tasks()
		if open+done == 0 {
			add("## Tasks", "sin tareas («- [ ] tarea — comprobación»)")
		}
		if bad > 0 {
			add("## Tasks", fmt.Sprintf("%d tarea(s) sin «— comprobación que la demuestra»", bad))
		}
		if done > 0 && !s(secs, "## Evidence").hasOwnContent() {
			add("## Evidence", fmt.Sprintf("%d tarea(s) marcadas como hechas sin evidencia registrada", done))
		}
		if doc.Meta.Status == StatusDone && open > 0 {
			add("## Tasks", fmt.Sprintf("status done con %d tarea(s) sin completar", open))
		}
	default:
		add("type", fmt.Sprintf("type=%q; se esperaba %s, %s o %s", doc.Meta.Type, TypeFTD, TypeSpec, TypePlan))
	}
	r.OK = len(r.Issues) == 0
	return r, nil
}

// Approve registra la aprobación humana de una spec que supera el gate de contenido.
func Approve(path, by string, now time.Time) error {
	if strings.TrimSpace(by) == "" {
		return fmt.Errorf("--by es obligatorio (nombre de la persona que aprueba)")
	}
	r, err := Gate(path, true)
	if err != nil {
		return err
	}
	if r.Type != TypeSpec {
		return fmt.Errorf("solo se aprueban specs ASDD (type=%s)", r.Type)
	}
	if !r.OK {
		return fmt.Errorf("la spec no supera el gate de contenido: %s", r.Issues[0])
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	doc, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return err
	}
	out, err := intake.SetFrontmatter(string(raw), []string{"status", "approved_by", "approved_at", "approval_hash", "updated_at"}, map[string]string{
		"status":        StatusApproved,
		"approval_hash": intake.Quote(BodyHash(doc.Body)),
		"approved_by":   intake.Quote(by),
		"approved_at":   intake.Quote(now.Format(time.RFC3339)),
		"updated_at":    intake.Quote(now.Format("2006-01-02")),
	})
	if err != nil {
		return err
	}
	return intake.WriteAtomic(path, out)
}

// fenceOpener devuelve el delimitador si la línea abre un bloque fenced según
// CommonMark: tres o más ` o ~; en un fence de backticks, la info string no
// puede contener backticks (```json``` en una línea es código inline).
func fenceOpener(t string) string {
	m := reFence.FindString(t)
	if m == "" || (m[0] == '`' && strings.Contains(t[len(m):], "`")) {
		return ""
	}
	return m
}

// BodyHash es el hash SHA-256 del cuerpo (sin frontmatter) con finales de
// línea normalizados: liga una aprobación al contenido aprobado.
func BodyHash(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.Join(lines, "\n"))))
	return hex.EncodeToString(sum[:])
}

// section guarda las líneas de una sección y si cada una está en un bloque fenced.
type section struct {
	lines  []string
	fenced []bool
}

func s(m map[string]section, h string) section { return m[h] }

func requireSections(secs map[string]section, want []string, add func(string, string)) {
	for _, h := range want {
		if _, ok := secs[h]; !ok {
			add(h, "falta la sección")
		}
	}
}

// parseSections divide el cuerpo por encabezados «## » (los de bloques fenced no cuentan).
func parseSections(body string) map[string]section {
	out := map[string]section{}
	cur := ""
	open := ""
	inComment := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		// Los comentarios HTML (también multilínea) fuera de fences se descartan
		// antes que nada: un «## » o un fence dentro de un comentario no cuentan
		// (mismas reglas que ListTasks).
		if open == "" {
			if inComment {
				inComment = !strings.Contains(t, "-->")
				continue
			}
			if strings.HasPrefix(t, "<!--") {
				inComment = !strings.Contains(t, "-->")
				continue
			}
		}
		m := reFence.FindString(t)
		isFenced := open != ""
		if open == "" && fenceOpener(t) != "" {
			open, isFenced = fenceOpener(t), true
		} else if open != "" && m != "" && m[0] == open[0] && len(m) >= len(open) && strings.TrimSpace(t[len(m):]) == "" {
			open = ""
		}
		if !isFenced && strings.HasPrefix(t, "## ") {
			cur = t
			// Un encabezado repetido acumula: reiniciar ocultaría al gate las
			// tareas de la primera copia (ListTasks las ve todas).
			if _, ok := out[cur]; !ok {
				out[cur] = section{}
			}
			continue
		}
		if cur == "" {
			continue
		}
		sec := out[cur]
		sec.lines = append(sec.lines, l)
		sec.fenced = append(sec.fenced, isFenced)
		out[cur] = sec
	}
	return out
}

// hasOwnContent: alguna línea no vacía fuera de bloques fenced y distinta del
// rótulo «Petición original (…):» que genera New.
func (sec section) hasOwnContent() bool {
	for i, l := range sec.lines {
		t := strings.TrimSpace(l)
		if t == "" || sec.fenced[i] || strings.HasPrefix(t, "Petición original (") {
			continue
		}
		return true
	}
	return false
}

func (sec section) hasReference() bool {
	for i, l := range sec.lines {
		if !sec.fenced[i] && reReference.MatchString(l) {
			return true
		}
	}
	return false
}

// tasks cuenta tareas abiertas («- [ ]») y hechas («- [x]») fuera de fences,
// y las que no siguen el formato «- [ ] texto — comprobación/resolución».
func (sec section) tasks() (open, done, malformed int) {
	for i, l := range sec.lines {
		if sec.fenced[i] {
			continue
		}
		if m := reTask.FindStringSubmatch(l); m != nil {
			if m[1] == " " {
				open++
			} else {
				done++
			}
			if !reTaskCheck.MatchString(l) {
				malformed++
			}
		}
	}
	return open, done, malformed
}

var reDependency = regexp.MustCompile(`(?i)(—|–|--)\s*condiciona\s*:`)
var reResolution = regexp.MustCompile(`\s(—|--)\s+\S`)

// unresolvedDependencies cuenta decisiones marcadas [x] cuyo único «— …» es
// la dependencia («— condiciona: …»): falta la resolución.
func (sec section) unresolvedDependencies() int {
	n := 0
	for i, l := range sec.lines {
		if sec.fenced[i] {
			continue
		}
		if m := reTask.FindStringSubmatch(l); m == nil || m[1] == " " {
			continue
		}
		loc := reDependency.FindStringIndex(l)
		if loc == nil {
			continue
		}
		if !reResolution.MatchString(l[loc[1]:]) {
			n++
		}
	}
	return n
}

// Task es una línea de tarea («- [ ] texto — comprobación») de un documento.
type Task struct {
	Line  int    `json:"line"` // índice (0-based) de la línea en el archivo completo
	Done  bool   `json:"done"`
	Text  string `json:"text"`
	Check string `json:"check"`
}

var reTaskParts = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+(\S.*?)\s+(?:—|--)\s+(\S.*?)\s*$`)

// ListTasks devuelve las tareas bien formadas de la sección `heading` (p. ej.
// «## Checklist» o «## Tasks»), ignorando bloques fenced y comentarios.
func ListTasks(content, heading string) []Task {
	lines := strings.Split(content, "\n")
	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
				start = i + 1
				break
			}
		}
	}
	var out []Task
	in, open, inComment := false, "", false
	for i := start; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		// Comentarios HTML fuera de fences: mismas reglas que parseSections, para
		// que el Builder no vea tareas que el gate no cuenta.
		if open == "" {
			if inComment {
				inComment = !strings.Contains(t, "-->")
				continue
			}
			if strings.HasPrefix(t, "<!--") {
				inComment = !strings.Contains(t, "-->")
				continue
			}
		}
		if open == "" {
			if m := fenceOpener(t); m != "" {
				open = m
				continue
			}
		} else {
			if m := reFence.FindString(t); m != "" && m[0] == open[0] && len(m) >= len(open) && strings.TrimSpace(t[len(m):]) == "" {
				open = ""
			}
			continue
		}
		if strings.HasPrefix(t, "## ") {
			in = t == heading
			continue
		}
		if !in {
			continue
		}
		if m := reTaskParts.FindStringSubmatch(lines[i]); m != nil {
			out = append(out, Task{Line: i, Done: m[1] != " ", Text: m[2], Check: m[3]})
		}
	}
	return out
}
