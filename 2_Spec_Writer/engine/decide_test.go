package specwriter

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

const (
	decideFirst  = "- [ ] Qué pedidos ve cada rol (condiciona: la consulta)"
	decideSecond = "- [ ] Columnas según el rol (condiciona: las pruebas)"
	decideBody   = decideFirst + "\n" +
		"  - Recomendación: los de su organización\n" +
		"  - Motivo: es lo que ya muestra la pantalla\n" +
		"  - Alternativa: todos (se pierde: privacidad)\n" +
		decideSecond + "\n" +
		"  - Recomendación: iguales para todos\n" +
		"  - Motivo: Depende de la decisión 1. Es lo más simple\n" +
		"  - Alternativa: distintas (se pierde: sencillez)\n" +
		"  - Falta el dato: cuántos roles hay"
)

// undecidedSpec deja una spec completa salvo sus dos decisiones: la primera con
// recomendación y la segunda, además, con un dato que falta.
func undecidedSpec(t *testing.T) string {
	t.Helper()
	_, p := readySpec(t)
	replaceSection(t, p, "## Open decisions", decideBody)
	return p
}

func mustDecide(t *testing.T, path, answers string, want int) string {
	t.Helper()
	var out bytes.Buffer
	n, err := Decide(path, strings.NewReader(answers), &out)
	if err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("quedan %d, se esperaban %d:\n%s", n, want, out.String())
	}
	return out.String()
}

// resolvedLine es la línea de una decisión con su resolución.
func resolvedLine(line, resolution string) string {
	return strings.Replace(line, "[ ]", "[x]", 1) + " — " + resolution
}

func TestDecideAnswers(t *testing.T) {
	const missing = "falta un dato"
	for name, tc := range map[string]struct {
		answers       string
		first, second string // resolución esperada; vacía = pendiente
		out           string
	}{
		"sí":                         {"sí\n\n", "los de su organización (recomendada)", "", "quedan 1 decisión(es) pendientes"},
		"si sin tilde, mayúsculas":   {"  SI \n\n", "los de su organización (recomendada)", "", ""},
		"texto propio":               {"todos los pedidos\nsolo id\n", "todos los pedidos", "solo id", "quedan 0 decisión(es) pendientes"},
		"empieza por sí":             {"sí, pero sin los borrados\n\n", "sí, pero sin los borrados", "", ""},
		"Enter":                      {"\n\n", "", "", "quedan 2 decisión(es) pendientes"},
		"fin de la entrada":          {"", "", "", "quedan 2 decisión(es) pendientes"},
		"última línea sin salto":     {"todos", "todos", "", ""},
		"dato faltante no admite sí": {"\nsí\n\n", "", "", missing},
		"dato faltante, texto":       {"\nsí\nhay tres roles, iguales\n", "", "hay tres roles, iguales", missing},
		"saneado":                    {"## - [ ] a — b [x] [ver](no-existe.md) <!-- c\n\n", "a - b [ver] (no-existe.md) c", "", ""},
		"solo marcas":                {"## [ ] — \n\n\n", "", "", "la respuesta no contiene texto"},
		"color hexadecimal":          {"#336699\n\n", "#336699", "", ""},
		"CRLF":                       {"todos\r\n\r\n", "todos", "", ""},
		"secreto":                    {"ghp_" + strings.Repeat("a", 20) + "\n\n\n", "", "", "No se admite"},
	} {
		t.Run(name, func(t *testing.T) {
			p := undecidedSpec(t)
			want := readFile(t, p)
			pending := 2
			for line, res := range map[string]string{decideFirst: tc.first, decideSecond: tc.second} {
				if res != "" {
					want = strings.Replace(want, line, resolvedLine(line, res), 1)
					pending--
				}
			}
			out := mustDecide(t, p, tc.answers, pending)
			if !strings.Contains(out, tc.out) {
				t.Errorf("falta %q en la salida:\n%s", tc.out, out)
			}
			// Solo cambian las líneas resueltas: ni frontmatter ni subviñetas.
			if got := readFile(t, p); got != want {
				t.Errorf("archivo:\n%s\nesperado:\n%s", got, want)
			}
		})
	}
}

func TestDecideShowsRecommendations(t *testing.T) {
	out := mustDecide(t, undecidedSpec(t), "\n\n", 2)
	for _, want := range []string{"Decisión 1 de 2: Qué pedidos ve cada rol", "Recomendación: los de su organización", "Motivo: es lo que ya muestra la pantalla",
		"Alternativa: todos (se pierde: privacidad)", "Decisión 2 de 2: Columnas según el rol", "Falta el dato: cuántos roles hay"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en la salida:\n%s", want, out)
		}
	}
}

func TestDecideThenApprove(t *testing.T) {
	p := undecidedSpec(t)
	mustDecide(t, p, "sí\n\n", 1)
	if err := Approve(p, "Ana", now); err == nil {
		t.Fatal("con una decisión pendiente no se puede aprobar")
	}
	// La segunda pasada conserva el número con que se redactó la dependencia.
	if out := mustDecide(t, p, "iguales\n", 0); !strings.Contains(out, "Decisión 2 de 2") || strings.Contains(out, "Decisión 1 de") {
		t.Errorf("solo debe preguntar la pendiente:\n%s", out)
	}
	if r := mustGate(t, p, true); !r.OK {
		t.Fatalf("resueltas todas, el contenido debe pasar: %+v", r.Issues)
	}
	if r := mustGate(t, p, false); r.OK {
		t.Fatal("decidir no es aprobar")
	}
	if err := Approve(p, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if r := mustGate(t, p, false); !r.OK {
		t.Fatalf("el gate completo debe pasar: %+v", r.Issues)
	}
}

func TestDecideRefusesWithoutChanges(t *testing.T) {
	for name, fields := range map[string]map[string]string{
		"aprobada":               {"status": StatusApproved},
		"con approved_by":        {"approved_by": `"Ana"`},
		"con approval_hash":      {"approval_hash": `"abc"`},
		"con approval_sig":       {"approval_sig": `"abc"`},
		"no es una spec":         {"type": TypePlan},
		"con approved_at":        {"approved_at": `"2026-11-26"`},
		"con approval_key_id":    {"approval_key_id": `"abc"`},
		"aprobada con todo dato": {"status": StatusApproved, "approved_by": `"Ana"`, "approved_at": `"x"`, "approval_hash": `"abc"`},
	} {
		t.Run(name, func(t *testing.T) {
			p := undecidedSpec(t)
			setFM(t, p, fields)
			before := readFile(t, p)
			if _, err := Decide(p, strings.NewReader("sí\nsí\n"), io.Discard); err == nil {
				t.Fatal("debía negarse")
			}
			if readFile(t, p) != before {
				t.Fatal("el archivo no debe cambiar")
			}
		})
	}
}

// Las casillas citadas o comentadas no son decisiones, y una spec con CRLF
// conserva sus finales de línea.
func TestDecideSkipsQuotedBoxesAndKeepsCRLF(t *testing.T) {
	_, p := readySpec(t)
	quoted := "~~~text\n## Open decisions\n- [ ] citada\n~~~\n<!--\n- [ ] comentada\n-->\n"
	replaceSection(t, p, "## Open decisions", quoted+decideBody)
	before := strings.ReplaceAll(readFile(t, p), "\n", "\r\n")
	if err := os.WriteFile(p, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	mustDecide(t, p, "sí\niguales\n", 0)
	want := strings.Replace(before, decideFirst, resolvedLine(decideFirst, "los de su organización (recomendada)"), 1)
	want = strings.Replace(want, decideSecond, resolvedLine(decideSecond, "iguales"), 1)
	if got := readFile(t, p); got != want {
		t.Fatalf("archivo:\n%q\nesperado:\n%q", got, want)
	}
}

// editingReader cambia el archivo mientras se espera la respuesta.
type editingReader struct {
	edit func()
	r    io.Reader
}

func (e *editingReader) Read(b []byte) (int, error) {
	if e.edit != nil {
		e.edit()
		e.edit = nil
	}
	return e.r.Read(b)
}

func TestDecideKeepsConcurrentEdit(t *testing.T) {
	p := undecidedSpec(t)
	edited := readFile(t, p) + "\nNota nueva.\n"
	in := &editingReader{r: strings.NewReader("sí\n\n"), edit: func() {
		if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
			t.Error(err)
		}
	}}
	if _, err := Decide(p, in, io.Discard); err == nil || !strings.Contains(err.Error(), "cambió") {
		t.Fatalf("debe avisar del cambio: %v", err)
	}
	if readFile(t, p) != edited {
		t.Fatal("no debe sobrescribir el cambio ajeno")
	}
}
