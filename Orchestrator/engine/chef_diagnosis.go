package orchestrator

import (
	"fmt"
	"os/exec"
	"strings"

	ring "gengiswap/ring"
)

const (
	diagOutputTail = 600  // cola de la salida si no hay líneas de fallo reconocibles
	diagPatchMax   = 4000 // extracto del diff del intento anterior
	diagStatMax    = 20   // líneas del resumen del diff
)

// chefDiagnosis resume el último intento fallido de un chunk para el Chef: qué
// comprobación falló y con qué salida, qué tocó fuera del alcance y qué cambió.
// Sin esto, el Chef solo recibe las notas del QA y redescubre el fallo leyendo el
// repositorio, que es lo que más tokens consumía en sus reintentos. "" si no hay
// un intento fallido.
func chefDiagnosis(worktree string, c ring.Chunk) string {
	if len(c.Attempts) == 0 {
		return ""
	}
	a := c.Attempts[len(c.Attempts)-1]
	if !a.QADone || (a.QAPassed && len(a.ScopeViolations) == 0) {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nDiagnóstico del intento %d (dato, medido por el motor):\n", a.N)
	for _, ev := range a.Evidence {
		if ev.ExitCode == 0 {
			continue
		}
		fmt.Fprintf(&b, "- Falló `%s` (código de salida %d).\n", strings.ReplaceAll(ev.Command, "`", "'"), ev.ExitCode)
		if len(ev.Failures) > 0 {
			for _, f := range ev.Failures {
				fmt.Fprintf(&b, "  - %s\n", f)
			}
		} else if out := strings.TrimSpace(ev.Output); out != "" {
			if len(out) > diagOutputTail {
				out = "…" + out[len(out)-diagOutputTail:]
			}
			b.WriteString("  Final de la salida:\n  ~~~text\n  " + strings.ReplaceAll(out, "\n", "\n  ") + "\n  ~~~\n")
		}
	}
	if len(a.ScopeViolations) > 0 {
		fmt.Fprintf(&b, "- Tocó archivos fuera del alcance: %s.\n", strings.Join(a.ScopeViolations, ", "))
	}
	if notes := strings.TrimSpace(a.QANotes); notes != "" {
		fmt.Fprintf(&b, "- Notas del QA: %s\n", oneLineNotes(notes))
	}
	if a.BaseRef != "" && a.CommitRef != "" && a.BaseRef != a.CommitRef {
		if stat, err := exec.Command("git", "-C", worktree, "diff", "--stat", a.BaseRef, a.CommitRef).Output(); err == nil && len(stat) > 0 {
			lines := strings.Split(strings.TrimRight(string(stat), "\n"), "\n")
			if len(lines) > diagStatMax {
				lines = append(lines[:diagStatMax], "…")
			}
			b.WriteString("- Lo que cambió ese intento:\n  ~~~text\n  " + strings.Join(lines, "\n  ") + "\n  ~~~\n")
		}
		if patch, err := exec.Command("git", "-C", worktree, "diff", "-U2", a.BaseRef, a.CommitRef).Output(); err == nil && len(patch) > 0 {
			p := string(patch)
			cut := ""
			if len(p) > diagPatchMax {
				p, cut = p[:diagPatchMax], "\n… (recortado: el diff completo está en el worktree)"
			}
			b.WriteString("  ~~~diff\n" + p + cut + "\n  ~~~\n")
		}
	}
	b.WriteString("Corrige la causa de ese fallo; no repitas lo que ya pasaba.")
	return b.String()
}

// docSections devuelve el título y las secciones indicadas de un documento
// markdown (cada una hasta el siguiente «## »). Si no encuentra ninguna, el
// documento entero: mejor un prompt largo que uno sin el porqué del cambio.
func docSections(doc string, headings ...string) string {
	lines := strings.Split(doc, "\n")
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "# ") {
			out = append(out, l, "")
			break
		}
	}
	found := false
	for _, h := range headings {
		start := -1
		for i, l := range lines {
			if strings.TrimSpace(l) == h {
				start = i
				break
			}
		}
		if start < 0 {
			continue
		}
		found = true
		end := len(lines)
		for i := start + 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], "## ") {
				end = i
				break
			}
		}
		out = append(out, lines[start:end]...)
	}
	if !found {
		return doc
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}
