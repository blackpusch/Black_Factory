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
