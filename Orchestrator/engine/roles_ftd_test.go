package orchestrator

import (
	"os"
	"path/filepath"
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
