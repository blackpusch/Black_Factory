// Package intake implementa el equipo 1_Intake de Black Factory: normaliza
// peticiones en WorkItems (Markdown + frontmatter OKF) y les asigna carril de
// forma determinista a partir de campos estructurados.
package intake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	brain "blackfactory/brain"
	bfcore "blackfactory/pkg/bfcore"
)

// Valores permitidos de los campos que rellena el agente.
const (
	AuthYes     = "yes"
	AuthNo      = "no"
	AuthUnclear = "unclear"

	ScopeBounded = "bounded"
	ScopeLarge   = "large"

	TypeWorkItem    = "work_item"
	StatusDraft     = "draft"
	StatusTriaged   = "triaged"
	SectionDecision = "## Decisiones abiertas"
	SectionRequest  = "## Petición"
)

// WorkItem es la vista tipada de un archivo WorkItem.
type WorkItem struct {
	Path                    string   `json:"path"`
	ID                      string   `json:"id"`
	Title                   string   `json:"title"`
	Status                  string   `json:"status"`
	Source                  string   `json:"source"`
	Project                 string   `json:"project,omitempty"`
	Maturity                string   `json:"maturity,omitempty"`
	CreatedAt               string   `json:"created_at"`
	AuthorizesChange        string   `json:"authorizes_change"`
	ScopeSize               string   `json:"scope_size"`
	DecisionsInterdependent string   `json:"decisions_interdependent"`
	ClarificationQuestion   string   `json:"clarification_question,omitempty"`
	AffectedPaths           []string `json:"affected_paths,omitempty"`
	OpenDecisions           []string `json:"open_decisions,omitempty"`
	Request                 string   `json:"request"`
	Lane                    string   `json:"lane,omitempty"`
	LaneReason              string   `json:"lane_reason,omitempty"`
	TriagedAt               string   `json:"triaged_at,omitempty"`
	Raw                     string   `json:"-"`
}

// Issue describe un incumplimiento del esquema WorkItem.
type Issue struct {
	Field   string `json:"field,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	if i.Line > 0 {
		return fmt.Sprintf("línea %d: %s", i.Line, i.Message)
	}
	if i.Field != "" {
		return fmt.Sprintf("%s: %s", i.Field, i.Message)
	}
	return i.Message
}

// ErrInvalid se devuelve cuando un WorkItem no supera la validación.
var ErrInvalid = errors.New("WorkItem inválido")

var (
	reBullet = regexp.MustCompile(`^\s*[-*]\s+(.+?)\s*$`)
	reFence  = regexp.MustCompile("^(`{3,}|~{3,})")
	reID     = regexp.MustCompile(`^WI-\d{8}-\d{3}$`)
)

// Load lee y parsea un WorkItem desde disco.
func Load(path string) (WorkItem, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return WorkItem{}, err
	}
	return Parse(path, string(raw))
}

// Parse convierte el contenido de un WorkItem en su vista tipada.
func Parse(path, content string) (WorkItem, error) {
	doc, err := brain.ParseDocument(filepath.Base(path), content)
	if err != nil {
		return WorkItem{}, err
	}
	if !doc.HasFrontmatter {
		return WorkItem{}, fmt.Errorf("%s no tiene frontmatter OKF", path)
	}
	ex := doc.Meta.Extra
	get := func(k string) string { return strings.TrimSpace(ex[k]) }
	wi := WorkItem{
		Path:                    path,
		ID:                      doc.Meta.ID,
		Title:                   doc.Meta.Title,
		Status:                  doc.Meta.Status,
		Source:                  get("source"),
		Project:                 strings.TrimSpace(doc.Meta.Project),
		Maturity:                get("maturity"),
		CreatedAt:               get("created_at"),
		AuthorizesChange:        strings.ToLower(get("authorizes_change")),
		ScopeSize:               strings.ToLower(get("scope_size")),
		DecisionsInterdependent: strings.ToLower(get("decisions_interdependent")),
		ClarificationQuestion:   get("clarification_question"),
		AffectedPaths:           listField(doc.Meta, "affected_paths"),
		OpenDecisions:           sectionBullets(doc.Body, SectionDecision),
		Request:                 sectionText(doc.Body, SectionRequest),
		Lane:                    get("lane"),
		LaneReason:              get("lane_reason"),
		TriagedAt:               get("triaged_at"),
		Raw:                     doc.Raw,
	}
	if doc.Meta.Type != TypeWorkItem {
		return WorkItem{}, fmt.Errorf("%s: type=%q, se esperaba %q", path, doc.Meta.Type, TypeWorkItem)
	}
	return wi, nil
}

// Validate comprueba un WorkItem completo: los campos del agente
// (ValidateInput) y la coherencia de los campos que escribe el motor.
func Validate(wi WorkItem) []Issue {
	out := ValidateInput(wi)
	switch wi.Status {
	case StatusDraft:
	case StatusTriaged:
		if wi.LaneReason == "" || wi.TriagedAt == "" {
			out = append(out, Issue{Field: "status", Message: "triaged exige lane_reason y triaged_at (re-ejecuta intake triage)"})
		}
	default:
		out = append(out, Issue{Field: "status", Message: "valor no permitido (draft | triaged): " + wi.Status})
	}
	if wi.Lane != "" && !isLane(wi.Lane) {
		out = append(out, Issue{Field: "lane", Message: "valor no permitido (FTD | ASDD | CONSULTA | ACLARAR): " + wi.Lane})
	}
	if wi.Status == StatusTriaged && len(out) == 0 {
		if want := Classify(wi).Lane; wi.Lane != want {
			out = append(out, Issue{Field: "lane", Message: "carril obsoleto: los campos actuales dan " + want + " (re-ejecuta intake triage)"})
		}
	}
	return out
}

// ValidateInput comprueba lo necesario para triar: campos obligatorios, formato
// del id, valores permitidos, coherencia de los campos del agente y G4.
func ValidateInput(wi WorkItem) []Issue {
	var out []Issue
	req := func(field, val string) {
		if strings.TrimSpace(val) == "" {
			out = append(out, Issue{Field: field, Message: "campo obligatorio vacío"})
		}
	}
	req("id", wi.ID)
	req("title", wi.Title)
	req("source", wi.Source)
	req("created_at", wi.CreatedAt)
	if wi.ID != "" {
		if !reID.MatchString(wi.ID) {
			out = append(out, Issue{Field: "id", Message: "formato no válido (WI-AAAAMMDD-NNN): " + wi.ID})
		} else if base := strings.TrimSuffix(filepath.Base(wi.Path), ".md"); base != wi.ID {
			out = append(out, Issue{Field: "id", Message: "no coincide con el nombre del archivo (" + base + ")"})
		}
	}
	if strings.TrimSpace(wi.Request) == "" {
		out = append(out, Issue{Field: "request", Message: "la sección «" + SectionRequest + "» está vacía"})
	}
	if wi.Source != "" && wi.Source != "cli" && wi.Source != "file" {
		out = append(out, Issue{Field: "source", Message: "valor no permitido (cli | file): " + wi.Source})
	}
	if wi.Maturity != "" {
		if err := bfcore.ValidateMaturity(wi.Maturity); err != nil {
			out = append(out, Issue{Field: "maturity", Message: err.Error()})
		}
	}
	if wi.ScopeSize != "" && wi.ScopeSize != ScopeBounded && wi.ScopeSize != ScopeLarge {
		out = append(out, Issue{Field: "scope_size", Message: "valor no permitido (bounded | large): " + wi.ScopeSize})
	}
	if wi.DecisionsInterdependent != "" && wi.DecisionsInterdependent != "true" && wi.DecisionsInterdependent != "false" {
		out = append(out, Issue{Field: "decisions_interdependent", Message: "valor no permitido (true | false): " + wi.DecisionsInterdependent})
	}

	switch wi.AuthorizesChange {
	case AuthYes:
		if wi.ScopeSize == "" {
			out = append(out, Issue{Field: "scope_size", Message: "obligatorio con authorizes_change=yes (bounded | large)"})
		}
		if wi.DecisionsInterdependent == "" {
			out = append(out, Issue{Field: "decisions_interdependent", Message: "obligatorio con authorizes_change=yes (true | false)"})
		}
		for _, d := range wi.OpenDecisions {
			if _, _, ok := ParseDecision(d); !ok && MentionsDependency(d) {
				out = append(out, Issue{Field: "open_decisions", Message: "decisión con «condiciona» mal formada (se espera «<decisión> — condiciona: <qué depende de ella>»): " + d})
			}
		}
		if wi.DecisionsInterdependent == "true" {
			if len(wi.OpenDecisions) < 2 {
				out = append(out, Issue{Field: "decisions_interdependent", Message: "true exige al menos 2 decisiones en «" + SectionDecision + "»"})
			}
			for _, d := range wi.OpenDecisions {
				if _, _, ok := ParseDecision(d); !ok {
					out = append(out, Issue{Field: "decisions_interdependent", Message: "con true, cada decisión debe decir qué condiciona («<decisión> — condiciona: <implementación o criterio de aceptación>»): " + d})
				}
			}
		}
	case AuthUnclear:
		if wi.ClarificationQuestion == "" {
			out = append(out, Issue{Field: "clarification_question", Message: "obligatorio con authorizes_change=unclear"})
		}
	case AuthNo:
	default:
		out = append(out, Issue{Field: "authorizes_change", Message: "valor no permitido o vacío (yes | no | unclear): " + wi.AuthorizesChange})
	}

	for _, g := range brain.ScanG4(filepath.Base(wi.Path), wi.Raw) {
		out = append(out, Issue{Line: g.Line, Message: g.Message})
	}
	return out
}

func isLane(l string) bool {
	return l == LaneFTD || l == LaneASDD || l == LaneConsulta || l == LaneAclarar
}

// listField devuelve una lista del frontmatter con sus elementos intactos
// (una ruta puede contener comas); si el valor no era una lista, lo separa.
func listField(fm brain.Frontmatter, key string) []string {
	if items, ok := fm.ExtraLists[key]; ok {
		var out []string
		for _, it := range items {
			if it = strings.TrimSpace(it); it != "" {
				out = append(out, it)
			}
		}
		return out
	}
	return splitList(strings.TrimSpace(fm.Extra[key]))
}

// splitList separa la representación «a,b,c» que usa el parser OKF para listas.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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

// fencedLine indica, para cada línea del cuerpo, si está dentro (o es el
// delimitador) de un bloque fenced ``` o ~~~.
func fencedLines(lines []string) []bool {
	out := make([]bool, len(lines))
	open := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		m := reFence.FindString(t)
		switch {
		case open == "" && fenceOpener(t) != "":
			m = fenceOpener(t)
			open = m
			out[i] = true
		case open != "":
			out[i] = true
			if m != "" && m[0] == open[0] && len(m) >= len(open) && strings.TrimSpace(t[len(m):]) == "" {
				open = ""
			}
		}
	}
	return out
}

// sectionLines devuelve las líneas de la sección `heading`. Los encabezados
// dentro de bloques fenced (p. ej. la petición literal) no cierran la sección.
// Cada línea va acompañada de si está dentro de un fence.
func sectionLines(body, heading string) ([]string, []bool) {
	lines := strings.Split(body, "\n")
	fenced := fencedLines(lines)
	var out []string
	var outFenced []bool
	in := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !fenced[i] && strings.HasPrefix(t, "## ") {
			in = strings.EqualFold(t, heading)
			continue
		}
		if in {
			out = append(out, l)
			outFenced = append(outFenced, fenced[i])
		}
	}
	return out, outFenced
}

func sectionBullets(body, heading string) []string {
	var out []string
	lines, fenced := sectionLines(body, heading)
	for i, l := range lines {
		if fenced[i] {
			continue
		}
		if m := reBullet.FindStringSubmatch(l); m != nil && !strings.HasPrefix(m[1], "<") {
			out = append(out, m[1])
		}
	}
	return out
}

// sectionText devuelve el texto de la sección. Si su primer contenido es un
// bloque fenced (así escribe New la petición), devuelve su interior literal.
func sectionText(body, heading string) string {
	lines, fenced := sectionLines(body, heading)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || (!fenced[i] && strings.HasPrefix(t, "<!--")) {
			continue
		}
		if fenced[i] && reFence.MatchString(t) {
			end := i + 1
			for end < len(lines) && fenced[end] {
				end++
			}
			// lines[end-1] es el delimitador de cierre si el bloque está cerrado.
			last := end - 1
			if last > i && reFence.MatchString(strings.TrimSpace(lines[last])) && strings.TrimSpace(lines[last]) == strings.Repeat(string(t[0]), len(reFence.FindString(t))) {
				return strings.Join(lines[i+1:last], "\n")
			}
			return strings.Join(lines[i+1:end], "\n")
		}
		break
	}
	var parts []string
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && (fenced[i] || !strings.HasPrefix(t, "<!--")) {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}
