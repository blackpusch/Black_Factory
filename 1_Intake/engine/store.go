package intake

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	bfcore "blackfactory/pkg/bfcore"
)

// Template es el esqueleto de un WorkItem nuevo. Debe coincidir con
// 1_Intake/schemas/workitem.template.md (lo comprueba TestTemplateMatchesSchemaFile).
const Template = `---
id: "{{ID}}"
title: "{{TITLE}}"
type: work_item
project: "{{PROJECT}}"
maturity: "{{MATURITY}}"
status: draft
source: {{SOURCE}}
created_at: "{{CREATED_AT}}"
authorizes_change: ""
scope_size: ""
decisions_interdependent: ""
clarification_question: ""
affected_paths: []
lane: ""
lane_reason: ""
risk_zones: []
triaged_at: ""
---

# {{TITLE_H1}}

## Petición

<!-- Texto literal de la petición, dentro de un bloque fenced: sus encabezados y viñetas no son secciones del WorkItem. -->

{{REQUEST}}

## Decisiones abiertas

<!-- Una viñeta por decisión que el usuario todavía debe tomar. Si de ella depende la implementación o un criterio de aceptación: «- <decisión> — condiciona: <qué depende de ella>» (abre ASDD). Vacío si no hay ninguna. -->

## Notas de triaje

<!-- Contexto consultado en 0_Brain (brain query / context) y supuestos del agente. -->
`

var reWIID = regexp.MustCompile(`^WI-(\d{8})-(\d{3})\.md$`)

// NewOptions describe un WorkItem nuevo.
type NewOptions struct {
	Dir     string // carpeta de WorkItems (se crea si no existe)
	Title   string
	Request string
	Source  string // cli | file
	// Project es la identidad del proyecto destino: decide qué zonas de riesgo de
	// 0_Brain aplican. Vacío = desconocido (aplican todas: conservador).
	Project  string
	Maturity string // opcional: beta | prod
	Now      time.Time
}

// New crea un WorkItem en borrador con el siguiente ID libre del día y devuelve su ruta.
func New(o NewOptions) (string, error) {
	if strings.TrimSpace(o.Title) == "" {
		return "", fmt.Errorf("el título es obligatorio")
	}
	if strings.TrimSpace(o.Request) == "" {
		return "", fmt.Errorf("la petición está vacía")
	}
	maturity := strings.TrimSpace(o.Maturity)
	if maturity != "" {
		if err := bfcore.ValidateMaturity(maturity); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		return "", err
	}
	day := o.Now.Format("20060102")
	next := 1
	entries, err := os.ReadDir(o.Dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if m := reWIID.FindStringSubmatch(e.Name()); m != nil && m[1] == day {
			var n int
			fmt.Sscanf(m[2], "%d", &n)
			if n >= next {
				next = n + 1
			}
		}
	}
	if next > 999 {
		return "", fmt.Errorf("más de 999 WorkItems en %s", day)
	}
	id := fmt.Sprintf("WI-%s-%03d", day, next)
	r := strings.NewReplacer(
		"{{ID}}", id,
		"{{TITLE}}", escapeQuoted(strings.TrimSpace(o.Title)),
		"{{SOURCE}}", o.Source,
		"{{PROJECT}}", escapeQuoted(strings.TrimSpace(o.Project)),
		"{{MATURITY}}", escapeQuoted(maturity),
		"{{TITLE_H1}}", strings.Join(strings.Fields(o.Title), " "),
		"{{CREATED_AT}}", o.Now.Format(time.RFC3339),
		"{{REQUEST}}", fenceLiteral(strings.TrimSpace(o.Request)),
	)
	path := filepath.Join(o.Dir, id+".md")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(r.Replace(Template)); err != nil {
		return "", err
	}
	return path, nil
}

// fenceLiteral envuelve texto en un bloque ~~~ más largo que cualquier
// delimitador ~~~ que contenga, para que se conserve literal.
func fenceLiteral(text string) string {
	n := 3
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		run := len(t) - len(strings.TrimLeft(t, "~"))
		if run >= n {
			n = run + 1
		}
	}
	f := strings.Repeat("~", n)
	return f + "text\n" + text + "\n" + f
}

// SetFrontmatter reemplaza (o añade antes del cierre) claves de primer nivel
// del frontmatter, preservando el resto del archivo. Los valores ya vienen
// formateados como YAML.
func SetFrontmatter(content string, keys []string, values map[string]string) (string, error) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", fmt.Errorf("sin frontmatter")
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return "", fmt.Errorf("frontmatter sin cierre")
	}
	done := map[string]bool{}
	for i := 1; i < end; i++ {
		for _, k := range keys {
			if strings.HasPrefix(lines[i], k+":") {
				lines[i] = k + ": " + values[k]
				done[k] = true
				// Elimina los elementos de una lista de bloque que siguiera a la clave.
				j := i + 1
				for j < end && strings.HasPrefix(strings.TrimLeft(lines[j], " \t"), "- ") {
					j++
				}
				if j > i+1 {
					lines = append(lines[:i+1], lines[j:]...)
					end -= j - (i + 1)
				}
			}
		}
	}
	var extra []string
	for _, k := range keys {
		if !done[k] {
			extra = append(extra, k+": "+values[k])
		}
	}
	if len(extra) > 0 {
		lines = append(lines[:end], append(extra, lines[end:]...)...)
	}
	return strings.Join(lines, "\n"), nil
}

// WriteAtomic escribe content en path mediante archivo temporal + rename.
func WriteAtomic(path, content string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wi-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// Quote formatea un escalar YAML entre comillas dobles.
func Quote(s string) string { return `"` + escapeQuoted(s) + `"` }

// InlineList formatea una lista YAML inline.
func InlineList(items []string) string {
	out := make([]string, len(items))
	for i, it := range items {
		if strings.ContainsAny(it, ",[]{}\"'#:&*!|>%@`") || strings.TrimSpace(it) != it {
			it = Quote(it)
		}
		out[i] = it
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func escapeQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return strings.ReplaceAll(s, "\n", " ")
}
