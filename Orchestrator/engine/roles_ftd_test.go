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
	for _, bad := range []string{"texto\n~~~\nsin cerrar", "<!-- sin cerrar",
		bulletList([]string{"texto\n~~~\nsin cerrar", "b"}), bulletList([]string{"a", "~~~\nsin cerrar"}), bulletList([]string{"a", "<!-- sin cerrar"})} {
		a.Intent = agentText(bad)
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

// Un texto queda idéntico y una lista de textos se convierte sin perder ni
// reordenar nada.
func TestAgentTextDecodes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		in              any
		text, reference string
	}{
		{"texto", "  # x\r\n- y ", "  # x\r\n- y ", "  # x\r\n- y "},
		{"lista", []string{"a", "b"}, "- a\n- b", "a; b"},
		{"ya con viñeta o numeración", []string{"- a", "* b", "+ c", "1. d", "12) e", "-5 grados", "**f**"},
			"- a\n* b\n+ c\n1. d\n12) e\n- -5 grados\n- **f**", "a; b; c; 1. d; 12) e; -5 grados; **f**"},
		{"vacíos", []string{"", "  ", "\n", "- ", "a", ""}, "- a", "a"},
		{"lista vacía", []string{}, "", ""},
		{"varias líneas", []string{"a\r\nb\n\n  c", "d"}, "- a\n  b\n\n    c\n- d", "a\nb\n\n  c; d"},
		{"encabezados", []string{"## A\n### B", "# - c"}, "- A\n  B\n- c", "A\nB; c"},
		{"código y comentario", []string{"a", "```go\nx\n```", "<!-- n -->", "b"}, "- a\n```go\nx\n```\n<!-- n -->\n- b", "a; ```go\nx\n```; <!-- n -->; b"},
		{"prefijo repetido", []string{"Reference: a", "- **Reference:** b"}, "- Reference: a\n- **Reference:** b", "a; b"},
	} {
		var a specAnswer
		if err := extractJSON(jsonText(map[string]any{"proves": tc.in, "reference": tc.in}), &a); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if string(a.Proves) != tc.text || string(a.Reference) != tc.reference {
			t.Errorf("%s: texto %q y referencia %q, se esperaba %q y %q", tc.name, a.Proves, a.Reference, tc.text, tc.reference)
		}
	}

	// null no cambia el valor, como en un string.
	a := specAnswer{Proves: "x", Reference: "y"}
	if err := extractJSON(`{"proves":null,"reference":null}`, &a); err != nil || a.Proves != "x" || a.Reference != "y" {
		t.Errorf("null: %+v %v", a, err)
	}
	for _, field := range []string{"proves", "reference"} {
		for bad, kind := range map[string]string{
			`7`: "llegó un número", `true`: "llegó un booleano", `{"a":"b"}`: "llegó un objeto",
			`["a",7]`: "elemento 2 de la lista es un número", `["a",{"b":"c"}]`: "elemento 2 de la lista es un objeto",
			`[["a"]]`: "elemento 1 de la lista es una lista", `["a",null]`: "elemento 2 de la lista es null",
		} {
			err := extractJSON(`{"`+field+`":`+bad+`}`, &specAnswer{})
			if err == nil || !strings.Contains(err.Error(), "se esperaba un texto o una lista de textos") || !strings.Contains(err.Error(), kind) {
				t.Errorf("%s = %s debía rechazarse con un aviso claro: %v", field, bad, err)
			}
		}
	}
	if err := extractJSON(`{"proves":["a"],"otra":["b"]}`, &specAnswer{}); err == nil {
		t.Error("una clave desconocida se sigue rechazando")
	}
}

// Una respuesta con textos da el mismo documento que antes de aceptar listas,
// byte por byte.
func TestTextAnswersKeepDocumentBytes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	check := func(name, doc, want string, apply func(path string) error) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := apply(p); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, p); got != want {
			t.Errorf("%s:\n%q\nse esperaba:\n%q", name, got, want)
		}
	}

	const ftdHead = "---\ntype: ftd\nstatus: in-progress\n---\n\n"
	check("ftd.md", ftdHead+"## Intent\n\n## Scope\n\n## Checklist\n\n## Evidence\n\n## Next\n\n",
		ftdHead+"## Intent\n\nPor qué.\nMotivo\n- a\n\n\n- b\n\n## Scope\n\n- Entra: a.go\n* [ ] hecho — sí\nsangrado\n\n"+
			"## Checklist\n\n- [ ] hacer — go test pasa\n\n## Evidence\n\n## Next\n\n1) construir\n\n",
		func(p string) error {
			var a ftdAnswer
			if err := extractJSON(`{"intent":"  Por qué.\r\n### Motivo\n- a\n\n\n- b  ","scope":"- Entra: a.go\n* [x] hecho — sí\n  # sangrado",`+
				`"checklist":[{"task":"hacer","check":"go test pasa"}],"next":"1) construir"}`, &a); err != nil {
				return err
			}
			return applyFTD(p, dir, a)
		})

	const specHead = "---\ntype: spec\nstatus: draft\ndecisions_seeded: 0\n---\n\n"
	check("spec.md", specHead+"## What the user can do\n\n## Expected result\n\n## What it must respect\n\n## How it proves it\n\n## Out of scope\n\n## Open decisions\n\nNinguna.\n\n",
		specHead+"## What the user can do\n\nLeer:\n- uno\n- dos\n\n## Expected result\n\nUn CSV.\n\nReference: guía versión 2\n\n"+
			"## What it must respect\n\nEl formato.\n  - sangrado\n\n## How it proves it\n\n1. grep\n\n## Out of scope\n\nLo demás.\n\n## Open decisions\n\nNinguna.\n\n",
		func(p string) error {
			var a specAnswer
			if err := extractJSON(`{"what_user_can_do":"## Leer:\n- uno\n- dos","expected_result":"Un CSV.\nReference: otra","reference":"- **Reference:** guía\nversión 2",`+
				`"must_respect":"El formato.\n  - sangrado\n","proves":"1. grep","out_of_scope":"Lo demás."}`, &a); err != nil {
				return err
			}
			return applySpec(p, dir, a)
		})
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
