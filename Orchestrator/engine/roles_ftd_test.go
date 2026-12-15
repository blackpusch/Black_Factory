package orchestrator

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Un FTD donde el agente escribe sus propias «Decisión» en el alcance debe
// converger: no se acumulan entre reintentos ni bloquean el gate; las heredadas
// del WorkItem se conservan pendientes.
func TestApplyFTDAgentDecisionsDoNotAccumulate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "ftd.md")
	doc := "---\ntype: ftd\nstatus: in-progress\n---\n\n## Intent\n\npedido\n\n## Scope\n\n- [ ] Decisión: Color del botón\n\n## Checklist\n\n## Evidence\n\n## Next\n\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	a := ftdAnswer{
		Intent:    "por qué",
		Scope:     "Entra: chat.go.\n\n- [x] Decisión: Hidden — forzado a false\n- [ ] Decision: registro — limitado",
		Checklist: []taskLine{{Task: "hacer", Check: "go test pasa"}},
		Next:      "construir",
	}
	for i := 0; i < 3; i++ {
		if err := applyFTD(p, dir, a); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(p)
	s := string(raw)
	if n := strings.Count(s, "- [ ] Decisión: Color del botón"); n != 1 {
		t.Fatalf("la heredada debe quedar una vez y pendiente (%d):\n%s", n, s)
	}
	if n := strings.Count(s, "- Decisión tomada: Hidden — forzado a false"); n != 1 {
		t.Fatalf("decisión del agente como viñeta una vez (%d):\n%s", n, s)
	}
	if n := strings.Count(s, "- Decisión tomada: registro — limitado"); n != 1 {
		t.Fatalf("variante sin tilde (%d):\n%s", n, s)
	}
	if strings.Contains(s, "[ ] Decisión: Hidden") || strings.Contains(s, "[x]") {
		t.Fatalf("el agente no puede dejar casillas propias:\n%s", s)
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
