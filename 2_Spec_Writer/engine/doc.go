// Package specwriter implementa el equipo 2_Spec_Writer de Black Factory:
// a partir de un WorkItem triado genera el documento del carril (FTD o spec
// ASDD, formato rsc-harness) en la bóveda de 0_Brain, comprueba su gate de
// forma determinista y registra la aprobación humana de las specs ASDD.
package specwriter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	intake "blackfactory/intake"
)

// Tipos de documento (campo `type` del frontmatter OKF).
const (
	TypeFTD  = "ftd"
	TypeSpec = "spec"
	TypePlan = "plan" // plan ASDD (lo genera 3_Builder)

	StatusInProgress = "in-progress" // FTD
	StatusDone       = "done"        // FTD
	StatusDraft      = "draft"       // spec
	StatusApproved   = "approved"    // spec
)

// Encabezados obligatorios (inglés, compatibles con rsc-harness).
var (
	FTDSections  = []string{"## Intent", "## Scope", "## Checklist", "## Evidence", "## Next"}
	SpecSections = []string{"## What the user can do", "## Expected result", "## What it must respect",
		"## How it proves it", "## Out of scope", "## Open decisions"}
	PlanSections = []string{"## Approach", "## Tasks", "## Evidence"}
)

// ErrLane se devuelve cuando el WorkItem no está en un carril que se especifique.
var ErrLane = errors.New("el WorkItem no está triado en FTD ni ASDD")

// NewOptions describe la generación de un documento.
type NewOptions struct {
	WorkItemPath string
	Vault        string // raíz de la bóveda de 0_Brain
	Project      string // carpeta projects/<project>/ dentro de la bóveda
	Author       string
	Branch       string
	Now          time.Time
}

// New genera el esqueleto FTD o spec ASDD de un WorkItem triado y devuelve su ruta.
func New(o NewOptions) (string, error) {
	wi, err := intake.Load(o.WorkItemPath)
	if err != nil {
		return "", err
	}
	if issues := intake.Validate(wi); len(issues) > 0 {
		return "", fmt.Errorf("%w: %s", intake.ErrInvalid, issues[0])
	}
	if wi.Status != intake.StatusTriaged || (wi.Lane != intake.LaneFTD && wi.Lane != intake.LaneASDD) {
		return "", fmt.Errorf("%w (status=%s, lane=%s)", ErrLane, wi.Status, wi.Lane)
	}
	if strings.TrimSpace(o.Project) == "" || !reSlug.MatchString(o.Project) {
		return "", fmt.Errorf("proyecto no válido: %q (minúsculas, dígitos y guiones)", o.Project)
	}
	if info, err := os.Stat(o.Vault); err != nil || !info.IsDir() {
		return "", fmt.Errorf("la bóveda %q no existe", o.Vault)
	}
	slug := Slugify(wi.Title)
	if slug == "" {
		return "", fmt.Errorf("no se pudo derivar un slug del título %q", wi.Title)
	}

	kind, sub, body := TypeFTD, "ftd", ftdBody(wi)
	status := StatusInProgress
	if wi.Lane == intake.LaneASDD {
		kind, sub, body, status = TypeSpec, "specs", specBody(wi), StatusDraft
	}
	dir := filepath.Join(o.Vault, "projects", o.Project, sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, slug+".md")

	fm := []string{
		"---",
		"id: " + kind + "-" + o.Project + "-" + slug,
		"title: " + intake.Quote(wi.Title),
		"type: " + kind,
		"project: " + o.Project,
		"status: " + status,
		"tags: [" + kind + "]",
		"covers_paths: " + intake.InlineList(wi.AffectedPaths),
		`verified_head: ""`,
		"updated_at: " + intake.Quote(o.Now.Format("2006-01-02")),
		"author: " + intake.Quote(o.Author),
		"branch: " + intake.Quote(o.Branch),
		"work_item: " + wi.ID,
	}
	if kind == TypeSpec {
		fm = append(fm, fmt.Sprintf("decisions_seeded: %d", len(wi.OpenDecisions)), `approved_by: ""`, `approved_at: ""`, `approval_hash: ""`)
	}
	fm = append(fm, "---", "")
	content := strings.Join(fm, "\n") + "# " + noLinks(strings.Join(strings.Fields(wi.Title), " ")) + "\n\n" + body

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("ya existe %s (otro WorkItem con el mismo título)", path)
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		return "", err
	}
	return path, nil
}

// quoteRequest cita la petición original en un bloque fenced: así sus
// encabezados no abren secciones y sus enlaces no los valida brain verify.
func quoteRequest(wi intake.WorkItem) string {
	n := 3
	for _, l := range strings.Split(wi.Request, "\n") {
		t := strings.TrimSpace(l)
		if run := len(t) - len(strings.TrimLeft(t, "~")); run >= n {
			n = run + 1
		}
	}
	f := strings.Repeat("~", n)
	return "Petición original (" + wi.ID + "):\n\n" + f + "text\n" + wi.Request + "\n" + f + "\n"
}

func ftdBody(wi intake.WorkItem) string {
	var dec strings.Builder
	for _, d := range wi.OpenDecisions {
		dec.WriteString("- [ ] Decisión: " + noLinks(d) + "\n")
	}
	if dec.Len() > 0 {
		dec.WriteString("\n<!-- Decisiones independientes heredadas del WorkItem: resuélvelas antes de construir, «- [x] Decisión: … — resolución». -->\n")
	}
	return "## Intent\n\n" + quoteRequest(wi) +
		"\n<!-- Qué cambia y por qué merece la pena hacerlo. -->\n\n" +
		"## Scope\n\n<!-- Qué entra y qué queda explícitamente fuera. -->\n\n" + dec.String() +
		"## Checklist\n\n<!-- Una línea por tarea: «- [ ] tarea — comprobación que la demuestra». Marca [x] solo con la comprobación observada. -->\n\n" +
		"## Evidence\n\n<!-- Salida observada de cada tarea completada; lo no ejecutado se escribe como «not executed». -->\n\n" +
		"## Next\n\n<!-- El siguiente paso único. -->\n"
}

func specBody(wi intake.WorkItem) string {
	var dec strings.Builder
	for _, d := range wi.OpenDecisions {
		// La dependencia va entre paréntesis: así la línea sembrada no tiene
		// «— …» y no pasa por resuelta hasta que se añade «— resolución».
		if what, dep, ok := intake.ParseDecision(d); ok {
			d = what + " (condiciona: " + dep + ")"
		}
		dec.WriteString("- [ ] " + noLinks(d) + "\n")
	}
	if dec.Len() == 0 {
		dec.WriteString("<!-- Ninguna heredada del WorkItem. -->\n")
	}
	return "## What the user can do\n\n" + quoteRequest(wi) +
		"\n<!-- Capacidades concretas que obtiene el usuario. -->\n\n" +
		"## Expected result\n\n<!-- Resultado verificable. Incluye una línea «Reference: …» con la referencia que aprueba el humano (captura, boceto o respuesta de API esperada). -->\n\n" +
		"## What it must respect\n\n<!-- Decisiones previas, specs y comportamiento existente que no se pueden romper (consulta 0_Brain). -->\n\n" +
		"## How it proves it\n\n<!-- Pruebas de aceptación y evidencia que quedará. -->\n\n" +
		"## Out of scope\n\n<!-- Lo que esta spec no cubre. -->\n\n" +
		"## Open decisions\n\n<!-- Cada decisión se resuelve antes de aprobar: «- [x] decisión — resolución». -->\n" + dec.String()
}

// noLinks desactiva enlaces Markdown en texto copiado del WorkItem («](» →
// «] (»): brain verify valida los enlaces relativos del cuerpo.
func noLinks(s string) string { return strings.ReplaceAll(s, "](", "] (") }

var (
	reSlug    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	reNonSlug = regexp.MustCompile(`[^a-z0-9]+`)
	accents   = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
		"à", "a", "è", "e", "ì", "i", "ò", "o", "ù", "u", "ç", "c")
)

// Slugify convierte un título en un slug ASCII de como máximo 60 caracteres.
func Slugify(title string) string {
	s := reNonSlug.ReplaceAllString(accents.Replace(strings.ToLower(title)), "-")
	s = strings.Trim(s, "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	return s
}
