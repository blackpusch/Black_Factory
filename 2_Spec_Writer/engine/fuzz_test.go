package specwriter

import (
	"strings"
	"testing"
)

// parseSections decide qué cuenta como sección «## » del gate FTD/spec/plan.
func FuzzParseSections(f *testing.F) {
	f.Add("## Intent\nhacer X\n## Scope\n- [x] Decisión: a — b\n")
	f.Add("## Intent\n```\n## Falso\n```\n## Next\n")
	f.Add("## Intent\r\ntexto\r\n## Checklist\r\n- [ ] t — c\r\n")
	f.Add("## Intent\n<!-- comentario\n## Oculto\n-->\nvisible\n")
	f.Add("## Intent\n~~~~\n```\n~~~\n## X\n~~~~\n")
	f.Add("## Checklist\n- [x] a — condiciona: b\n* [X] c -- d\n")
	f.Add("```json```\n## Tras inline\n")
	f.Fuzz(func(t *testing.T, body string) {
		secs := parseSections(body)
		nLines := strings.Count(body, "\n") + 1
		total := 0
		for h, sec := range secs {
			if !strings.HasPrefix(h, "## ") || h != strings.TrimSpace(h) {
				t.Fatalf("encabezado mal normalizado %q", h)
			}
			if len(sec.lines) != len(sec.fenced) {
				t.Fatalf("%q: %d líneas vs %d marcas fenced", h, len(sec.lines), len(sec.fenced))
			}
			total += len(sec.lines)
			open, done, bad := sec.tasks()
			if open < 0 || done < 0 || bad > open+done {
				t.Fatalf("%q: tasks()=(%d,%d,%d) incoherente", h, open, done, bad)
			}
			if dep := sec.unresolvedDependencies(); dep > done {
				t.Fatalf("%q: %d dependencias sin resolver con solo %d hechas", h, dep, done)
			}
			if sec.hasReference() && !sec.hasOwnContent() {
				t.Fatalf("%q: tiene «Reference:» pero hasOwnContent()=false", h)
			}
		}
		if total+len(secs) > nLines {
			t.Fatalf("más líneas asignadas (%d) que en el cuerpo (%d)", total+len(secs), nLines)
		}
		// Los finales CRLF no deben cambiar qué secciones existen.
		crlf := parseSections(strings.ReplaceAll(body, "\n", "\r\n"))
		if !strings.Contains(body, "\r") && len(crlf) != len(secs) {
			t.Fatalf("CRLF cambia el nº de secciones: %d vs %d para %q", len(secs), len(crlf), body)
		}
	})
}

// ListTasks y el contador tasks() deben coincidir en las tareas bien formadas.
func FuzzListTasksMatchesGate(f *testing.F) {
	f.Add("## Checklist\n- [ ] a — b\n- [x] c -- d\n- [ ] sin check\n")
	f.Add("---\ntype: ftd\n---\n## Checklist\n```\n- [ ] dentro — fence\n```\n- [X] fuera — ok\n")
	f.Add("## Checklist\n<!--\n- [ ] oculta — x\n-->\n- [ ] visible — y\n")
	f.Fuzz(func(t *testing.T, body string) {
		if strings.HasPrefix(strings.TrimSpace(body), "---") || strings.Contains(body, "\r") {
			return // ListTasks salta frontmatter; parseSections recibe el cuerpo ya separado.
		}
		open, done, bad := parseSections(body)["## Checklist"].tasks()
		got := len(ListTasks(body, "## Checklist"))
		if want := open + done - bad; got != want {
			t.Fatalf("ListTasks=%d, gate bien formadas=%d (open %d, done %d, mal %d)\n%q", got, want, open, done, bad, body)
		}
	})
}

// Un encabezado repetido no debe esconder tareas abiertas al gate.
func TestGateDuplicateHeadingKeepsOpenTasks(t *testing.T) {
	body := "## Checklist\n- [ ] pendiente — prueba\n## Checklist\n- [x] hecha — prueba\n"
	open, done, _ := parseSections(body)["## Checklist"].tasks()
	if open != 1 || done != 1 {
		t.Fatalf("open=%d done=%d, quiero 1 y 1", open, done)
	}
}

// Un encabezado dentro de un comentario HTML no abre sección.
func TestGateHeadingInsideCommentIgnored(t *testing.T) {
	body := "## Checklist\n<!--\n## Falsa\n-->\n- [ ] tarea — prueba\n"
	secs := parseSections(body)
	if _, ok := secs["## Falsa"]; ok {
		t.Fatal("«## Falsa» está dentro de un comentario")
	}
	if open, _, _ := secs["## Checklist"].tasks(); open != 1 {
		t.Fatalf("la tarea debe quedar en ## Checklist: open=%d", open)
	}
}
