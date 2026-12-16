package approver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnchored(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	os.MkdirAll(filepath.Join(wt, "src"), 0o755)
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("uno\ndos\ntres\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "src", "sin-salto.go"), []byte("uno\ndos"), 0o644)
	for _, c := range []struct {
		file string
		line int
		ok   bool
	}{
		{"src/a.go", 1, true}, {"src/a.go", 3, true}, {"src/a.go", 4, false},
		{"src/sin-salto.go", 2, true}, {"src/sin-salto.go", 3, false},
		{"src/falta_test.go", 1, true}, {"src/falta_test.go", 40, false},
		{"../fuera.go", 1, false}, {"/etc/passwd", 1, false},
	} {
		if got := anchored(wt, c.file, c.line); got != c.ok {
			t.Errorf("%s:%d: %v, se esperaba %v", c.file, c.line, got, c.ok)
		}
	}
}

// Un bloqueante con una ubicación inventada pasa a nota y no frena la
// aprobación; uno anclado sí la frena; un P0 nunca se degrada.
func TestDecideAnchorGate(t *testing.T) {
	t.Parallel()
	task, _, vault := fixture(t, map[string]string{"src/a.go": "package a\n"})
	reverify(t, task)
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:999 — falla — entrada vacía da panic"})
	d, err := Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictApprove || len(d.Notes) != 1 || !strings.Contains(d.Notes[0].Summary, anchorTag) {
		t.Fatalf("ubicación inventada: %+v %v", d, err)
	}
	if v, err := Verify(task); err != nil || v.Verdict != VerdictApprove {
		t.Fatalf("Verify debe recalcular lo mismo: %+v %v", v, err)
	}

	task, _, vault = fixture(t, map[string]string{"src/a.go": "package a\n"})
	reverify(t, task)
	panel(t, task, vault, map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía da panic\n- [P0] src/a.go:500 — fuga — clave en claro"})
	d, err = Decide(task, 0, now)
	if err != nil || d.Verdict != VerdictRework || len(d.Blocking) != 2 {
		t.Fatalf("anclado y P0 siguen bloqueando: %+v %v", d, err)
	}
}

// El mismo código citado en otra línea, con un resumen solo algo parecido,
// es el mismo hallazgo; sin la huella sería uno nuevo.
func TestLedgerCodeFingerprintFollowsMovedCode(t *testing.T) {
	t.Parallel()
	wt := t.TempDir()
	code := "\tquery := \"SELECT * FROM t WHERE id=\" + id\n"
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a\n\n"+strings.Repeat("// relleno\n", 20)+code), 0o644)
	fp := lineFingerprint(wt, "a.go", 23)
	if fp == "" || lineFingerprint(wt, "a.go", 1) != "" || lineFingerprint(wt, "a.go", 99) != "" {
		t.Fatalf("huellas: %q", fp)
	}
	prev := Ledger{Next: 2, Items: []LedgerItem{{ID: "F-001",
		Observations: []Observation{{Cycle: 1, Severity: "P1", File: "a.go", Line: 3, Summary: "consulta SQL concatenada con la entrada", Code: fp}}}}}
	moved := &Item{Severity: "P1", File: "a.go", Line: 23, Summary: "posible inyección: consulta construida concatenando la entrada", Code: fp}
	if assign(prev, 2, []*Item{moved}); moved.ID != "F-001" {
		t.Fatalf("mismo código movido: %+v", moved)
	}
	other := &Item{Severity: "P1", File: "a.go", Line: 23, Summary: "posible inyección: consulta construida concatenando la entrada"}
	if assign(prev, 2, []*Item{other}); other.ID != "F-002" {
		t.Fatalf("sin huella ni misma línea debe ser nuevo: %+v", other)
	}
}
