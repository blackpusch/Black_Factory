package ring

import (
	"strings"
	"testing"
)

// Las líneas de fallo se extraen de TODA la salida, aunque la evidencia solo
// conserve el principio y el final, y sin códigos de color.
func TestFailureLinesFromWholeOutput(t *testing.T) {
	f := &failureLines{}
	var out strings.Builder
	out.WriteString(strings.Repeat("ruido de una suite verbosa\n", 2000))
	out.WriteString("\x1b[31m FAIL  test/no-agents.test.ts > sin agentes > reconecta\x1b[39m\n")
	out.WriteString("Error: Timed out waiting for offer after reconnect\n")
	out.WriteString("--- FAIL: TestRoutes (0.01s)\n")
	out.WriteString("--- FAIL: TestRoutes (0.01s)\n") // repetida: una sola vez
	out.WriteString("⎯⎯⎯⎯ Unhandled Rejection ⎯⎯⎯⎯\n")
	out.WriteString("FAILED tests/test_calc.py::test_vacia - assert 0 == 1\n")
	out.WriteString(strings.Repeat("más ruido\n", 2000))
	out.WriteString("not ok 3 - suma") // última línea sin salto
	// Escrito en trozos arbitrarios, como llega de un proceso.
	s := out.String()
	for i := 0; i < len(s); i += 7 {
		f.Write([]byte(s[i:min(i+7, len(s))]))
	}
	got, truncated := f.lines()
	if truncated {
		t.Fatal("seis líneas de fallo caben sin truncar")
	}
	want := []string{
		"FAIL  test/no-agents.test.ts > sin agentes > reconecta",
		"Error: Timed out waiting for offer after reconnect",
		"--- FAIL: TestRoutes (0.01s)",
		"⎯⎯⎯⎯ Unhandled Rejection ⎯⎯⎯⎯",
		"FAILED tests/test_calc.py::test_vacia - assert 0 == 1",
		"not ok 3 - suma",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("líneas de fallo:\n%q\nesperaba:\n%q", got, want)
	}
}

// Una suite que pasa no produce líneas de fallo, y el tope evita informes enormes.
func TestFailureLinesQuietAndBounded(t *testing.T) {
	f := &failureLines{}
	f.Write([]byte("ok  \tgithub.com/x\t0.1s\n✓ test/a.test.ts (3 tests)\n Test Files  7 passed (7)\nPASS\n"))
	if got, _ := f.lines(); len(got) != 0 {
		t.Fatalf("una suite en verde no tiene fallos: %q", got)
	}
	g := &failureLines{}
	for i := 0; i < 100; i++ {
		g.Write([]byte("--- FAIL: TestN" + strings.Repeat("x", i) + "\n"))
	}
	if got, truncated := g.lines(); len(got) != maxFailureLines || !truncated {
		t.Fatalf("tope de %d líneas y marca de truncado: %d %v", maxFailureLines, len(got), truncated)
	}
}
