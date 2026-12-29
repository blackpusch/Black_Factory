package orchestrator

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Las casillas de decisión del agente en el alcance se rechazan sin tocar el
// FTD, y nada de lo suyo se acumula entre reintentos; las heredadas del
// WorkItem se conservan una vez y pendientes.
func TestApplyFTDAgentDecisionsDoNotAccumulate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "ftd.md")
	doc := "---\ntype: ftd\nstatus: in-progress\n---\n\n## Intent\n\npedido\n\n## Scope\n\n- [ ] Decisión: Color del botón\n\n## Checklist\n\n## Evidence\n\n## Next\n\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	a := ftdAnswer{
		Intent:    "por qué",
		Scope:     "Entra: chat.go.\n\n- [x] Decisión: Hidden — forzado a false\n- [ ] Decision: registro — limitado",
		Checklist: []taskLine{{Task: "hacer", Check: "go test pasa"}},
		Next:      "construir",
	}
	for i := 0; i < 3; i++ {
		err := applyFTD(p, dir, a)
		if err == nil {
			t.Fatal("las casillas de decisión del agente deben rechazarse")
		}
		for _, want := range []string{"Hidden", "registro", "open_decisions", "assumptions"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("falta %q en el aviso: %v", want, err)
			}
		}
	}
	if read() != doc {
		t.Fatalf("un rechazo no debe cambiar el FTD:\n%s", read())
	}

	a.Scope = "Entra: chat.go."
	a.Assumptions = []string{"Hidden en false\nporque es el valor actual", "Supuesto: Hidden en false porque es el valor actual", " "}
	for i := 0; i < 3; i++ {
		if err := applyFTD(p, dir, a); err != nil {
			t.Fatal(err)
		}
	}
	s := read()
	if n := strings.Count(s, "- [ ] Decisión: Color del botón\n"); n != 1 || strings.Count(s, "Decisión:") != 1 {
		t.Fatalf("la heredada debe quedar una vez y pendiente (%d):\n%s", n, s)
	}
	if n := strings.Count(s, "- Supuesto: Hidden en false porque es el valor actual\n"); n != 1 || strings.Count(s, "Supuesto:") != 1 {
		t.Fatalf("el supuesto debe quedar una vez (%d):\n%s", n, s)
	}
	if strings.Contains(s, "Decisión tomada") || strings.Contains(s, "[x]") {
		t.Fatalf("ningún agente da por tomada una decisión:\n%s", s)
	}
}

// Las decisiones del redactor quedan pendientes en el FTD: una respuesta nueva
// las sustituye y una que las olvida no las borra.
func TestApplyFTDOpenDecisionsStayPending(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "ftd.md")
	doc := "---\ntype: ftd\nstatus: in-progress\n---\n\n## Intent\n\npedido\n\n## Scope\n\n- [ ] Decisión: Color del botón\n\n## Checklist\n\n## Evidence\n\n## Next\n\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	a := ftdAnswer{Intent: "por qué", Scope: "Entra: chat.go.", Next: "decidir"}
	for _, step := range []struct {
		open, want []string
	}{
		{[]string{"Quién lo ve — condiciona: el filtro"}, []string{"Quién lo ve — condiciona: el filtro"}},
		{[]string{"- [ ] Decisión: Quién ve el botón — condiciona: el filtro", "Plazo — condiciona: el aviso"},
			[]string{"Quién ve el botón — condiciona: el filtro", "Plazo — condiciona: el aviso"}},
		{nil, []string{"Quién ve el botón — condiciona: el filtro", "Plazo — condiciona: el aviso"}},
	} {
		a.OpenDecisions = step.open
		if err := applyFTD(p, dir, a); err != nil {
			t.Fatal(err)
		}
		if got := pendingDecisions(p); !reflect.DeepEqual(got, step.want) {
			t.Fatalf("pendientes = %q, se esperaba %q", got, step.want)
		}
	}
	before, _ := os.ReadFile(p)
	if n := strings.Count(string(before), "- [ ] Decisión: Color del botón\n"); n != 1 {
		t.Fatalf("la heredada debe seguir una vez (%d):\n%s", n, before)
	}
	for _, bad := range []string{"Quién lo ve", "Quién lo ve — condiciona: ", "", "<b>Plazo</b> — condiciona: el aviso"} {
		a.OpenDecisions = []string{bad}
		if err := applyFTD(p, dir, a); err == nil || !strings.Contains(err.Error(), "open_decisions") {
			t.Fatalf("%q debía rechazarse: %v", bad, err)
		}
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatalf("un rechazo no debe cambiar el FTD:\n%s", after)
	}
}

// Tres intentos dejan una sola copia del texto del agente, aunque imite los
// bloques de BF, y la petición citada queda intacta con sus encabezados.
func TestApplyFTDReplacesIntentKeepingQuotedRequest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "ftd.md")
	const lead = "Petición original (WI-20261127-001):\n\n~~~~text\npedido\n\n## Scope\n\n~~~\n## Next\n~~~\nfin del pedido\n~~~~\n\n<!-- Qué cambia\ny por qué. -->"
	doc := "---\ntype: ftd\nstatus: in-progress\n---\n\n## Intent\n\n" + lead + "\n\n## Scope\n\n- [ ] Decisión: Color del botón\n\n## Checklist\n\n## Evidence\n\n## Next\n\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	a := ftdAnswer{
		Intent:    "<!-- nota --> ### Motivo\n~~~text\nejemplo del agente\n~~~\n### Detalle\nporque hace falta",
		Scope:     "Entra: chat.go.",
		Checklist: []taskLine{{Task: "hacer", Check: "go test pasa"}},
		Next:      "construir",
	}
	for range 3 {
		if err := applyFTD(p, dir, a); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{lead, "Motivo\n", "ejemplo del agente", "Detalle\n", "porque hace falta", "Entra: chat.go.", "- [ ] Decisión: Color del botón\n", "construir"} {
		if n := strings.Count(s, want); n != 1 {
			t.Errorf("%q aparece %d veces:\n%s", want, n, s)
		}
	}

	// Un bloque sin cerrar ocultaría el resto del documento.
	for _, bad := range []string{"texto\n~~~\nsin cerrar", "<!-- sin cerrar"} {
		a.Intent = bad
		if err := applyFTD(p, dir, a); err == nil || !strings.Contains(err.Error(), "sin cerrar") {
			t.Errorf("%q debía rechazarse: %v", bad, err)
		}
	}
	if after, _ := os.ReadFile(p); string(after) != s {
		t.Errorf("un rechazo no debe cambiar el FTD:\n%s", after)
	}
}

// Los reintentos reemplazan recomendaciones y propuesta; el material citado y lo
// que ya resolvió una persona no se tocan, y un rechazo no escribe nada.
func TestApplySpecDecisionsAcrossRetries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "spec.md")
	const (
		quote   = "~~~text\nDel FTD promovido (Intent):\n\n## Open decisions\n- [ ] citada\n~~~"
		decided = "- [x] Color (condiciona: el estilo) — azul\n  - Recomendación: verde\n"
	)
	doc := "---\ntype: spec\nstatus: draft\ndecisions_seeded: 2\npromoted_from: \"../ftd/a.md\"\n---\n\n## What the user can do\n\n" + quote +
		"\n\n## Expected result\n\n## What it must respect\n\n" + quote + "\n\n## How it proves it\n\n## Out of scope\n\n## Open decisions\n\n<!-- guía\n- [ ] ejemplo\n-->\n" +
		decided + "- [ ] Plazo (condiciona: el aviso)\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	apply := func(a specAnswer, seeded string) string {
		t.Helper()
		if err := applySpec(p, dir, a); err != nil {
			t.Fatal(err)
		}
		s := readText(t, p)
		if strings.Count(s, quote) != 2 {
			t.Errorf("el material citado debe seguir intacto:\n%s", s)
		}
		checkOnce(t, s, decided, "- [ ] Plazo (condiciona: el aviso)\n"+testRecText(1), "decisions_seeded: "+seeded+"\n")
		return s
	}
	open := testSpecAnswer(1)
	open.OpenBrief, open.Proposal = true, testPieces(3)
	first := apply(open, "3")
	checkOnce(t, first, "- [ ] "+proposalDecision+"\n", proposalHeading)
	if again := apply(open, "3"); again != first {
		t.Errorf("repetir la misma respuesta no debe cambiar la spec:\n%s\n---\n%s", first, again)
	}

	if err := applySpec(p, dir, testSpecAnswer(2)); err == nil || readText(t, p) != first {
		t.Errorf("un rechazo no debe cambiar la spec: %v", err)
	}

	if s := apply(testSpecAnswer(1), "2"); strings.Contains(s, "Qué piezas") || strings.Contains(s, proposalHeading) {
		t.Errorf("sin propuesta no debe quedar la anterior:\n%s", s)
	}

	// Una persona ya resolvió la decisión de propuesta: no se añade otra.
	if err := os.WriteFile(p, []byte(strings.Replace(first, "- [ ] "+proposalDecision, "- [x] "+proposalDecision+" — todas", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	checkOnce(t, apply(open, "3"), proposalDecision)
}

func TestSpecAnswerReset(t *testing.T) {
	t.Parallel()
	a := testSpecAnswer(1)
	a.Assumptions, a.OpenBrief, a.Proposal = []string{"x"}, true, testPieces(1)
	a.reset()
	if want := (specAnswer{WhatUserCanDo: a.WhatUserCanDo, ExpectedResult: a.ExpectedResult, Reference: a.Reference,
		MustRespect: a.MustRespect, Proves: a.Proves, OutOfScope: a.OutOfScope}); !reflect.DeepEqual(a, want) {
		t.Errorf("quedan campos del intento anterior: %+v", a)
	}
}

func TestPlain(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"texto normal":         "texto normal",
		"## A\n- [x] b":        "A - b",
		"[ [ ] ] x":            "x",
		"[ ] # x":              "x",
		"[a](b)":               "[a] (b)",
		"<!<!---- x -->":       "x",
		"lista[] y tabla[0]":   "lista[] y tabla[0]",
		"  varios\t espacios ": "varios espacios",
	} {
		if got := plain(in); got != want {
			t.Errorf("plain(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}

func TestBFLead(t *testing.T) {
	t.Parallel()
	const quote = "~~~text\n## Encabezado\n- [ ] casilla\n~~~"
	const label = "Petición original (WI-1):\n\n"
	for _, tc := range []struct{ name, body, want string }{
		{"vacía", "\n\n", ""},
		{"solo texto", "texto\n" + quote, ""},
		{"cita con encabezado", "\n" + quote + "\n\ntexto\n", quote},
		{"dos citas y comentario", quote + "\n\n" + label + quote + "\n\n<!-- guía -->\n\ntexto", quote + "\n\n" + label + quote + "\n\n<!-- guía -->"},
		{"delimitador más largo", "~~~~text\n~~~\n## x\n~~~\n~~~~\ntexto", "~~~~text\n~~~\n## x\n~~~\n~~~~"},
		{"cita sin cerrar", "~~~text\ntexto", ""},
		{"etiqueta sin cita", label + "texto", ""},
		{"bloque de código del agente", quote + "\n~~~\ncódigo\n~~~", quote},
	} {
		if got := bfLead(tc.body); got != tc.want {
			t.Errorf("%s: %q, se esperaba %q", tc.name, got, tc.want)
		}
	}
}

func TestExpectedResultSingleReference(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ result, reference, want string }{
		{"Un CSV.", "ejemplo", "Un CSV.\n\nReference: ejemplo"},
		{"Un CSV.\nReference: a\n- **Reference:** b\n## reference : c", "Reference: REFERENCE: ejemplo", "Un CSV.\n\nReference: ejemplo"},
		{"Un CSV.", "**Reference:** ejemplo\nReference: otro", "Un CSV.\n\nReference: ejemplo otro"},
		{"Un YAML:\n~~~\nreference: 1\n~~~", "ejemplo", "Un YAML:\n~~~\nreference: 1\n~~~\n\nReference: ejemplo"},
	} {
		if got := expectedResult(tc.result, tc.reference); got != tc.want {
			t.Errorf("expectedResult(%q, %q) = %q, se esperaba %q", tc.result, tc.reference, got, tc.want)
		}
	}
}

func TestAgentScopeRejectsDecisionBoxes(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"- [ ] Decisión: x", "- [x] Decisión: x", "- [X] decision: x", "* [ ] **Decisión:** x", "1. [ ] Decisión: x", "  - [ ] Decisio\u0301n: x"} {
		if _, err := agentScope("Entra: a.go.\n" + l); err == nil {
			t.Errorf("%q debía rechazarse", l)
		}
	}
	const ok = "Entra: a.go.\n- La decisión de color queda fuera.\n- Supuesto: tabulador"
	if got, err := agentScope(ok); err != nil || got != ok {
		t.Errorf("alcance normal: %q %v", got, err)
	}
}

func TestWithProjectTests(t *testing.T) {
	const existing = "  go vet ./...  "
	answer := func(verify []string) prepAnswer {
		chunk := prepChunk{Verify: verify, FailureProof: "falla si hay una regresión"}
		return prepAnswer{Chunks: map[string]prepChunk{
			"01_integracion_parcial": {Verify: []string{"go test ./pkg"}, Red: []string{"go test ./pkg"}},
			"02_integracion":         chunk,
			"03_integracion":         chunk,
		}}
	}
	for _, tc := range []struct {
		name  string
		tests []string
		want  []string
	}{
		{"añade en orden solo a los chunks de integración", []string{" go test ./... ", "make check"}, []string{existing, "go test ./...", "make check"}},
		{"deduplica tras recortar", []string{"go vet ./... ", " make check", "make check "}, []string{existing, "make check"}},
		{"ignora vacías y espacios", []string{"", " \t "}, []string{existing}},
		{"omite el acento grave y sigue", []string{"echo `pwd`", "pwd"}, []string{existing, "pwd"}},
		{"sin pruebas", nil, []string{existing}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// El espacio sobrante permite detectar un append sobre el array original.
			backing := []string{existing, "centinela"}
			input := answer(backing[:1])
			got := withProjectTests(input, tc.tests)
			if want := answer(tc.want); !reflect.DeepEqual(got, want) {
				t.Errorf("respuesta = %#v, se esperaba %#v", got, want)
			}
			if !reflect.DeepEqual(input, answer([]string{existing})) || backing[1] != "centinela" {
				t.Errorf("se modificó la entrada: %#v, Verify subyacente = %q", input, backing)
			}
		})
	}
}
