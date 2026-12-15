package ring

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestShellRunnerTimeoutMarker(t *testing.T) {
	if TimeoutMarker != "[interrumpido por tiempo límite" {
		t.Fatalf("prefijo de interrupción inesperado: %q", TimeoutMarker)
	}
	cmd := "exec sleep 2"
	if runtime.GOOS == "windows" {
		cmd = "ping -n 3 127.0.0.1"
	}
	r := ShellRunner{Timeout: 100 * time.Millisecond}
	ev, err := r.Run(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ExitCode != -1 || !strings.Contains(ev.Output, TimeoutMarker) {
		t.Fatalf("esperaba código -1 y la marca de tiempo límite, obtuve %+v", ev)
	}
}

func TestShellRunnerTimedOut(t *testing.T) {
	slow := "exec sleep 2"
	printMarker := "echo '" + TimeoutMarker + "' && exit 1"
	if runtime.GOOS == "windows" {
		slow = "ping -n 3 127.0.0.1"
		printMarker = "chcp 65001 >nul && echo " + TimeoutMarker + " && exit /b 1"
	}
	for _, tc := range []struct {
		name     string
		command  string
		timeout  time.Duration
		exitCode int
		timedOut bool
	}{
		{"vence el límite", slow, 100 * time.Millisecond, -1, true},
		{"el comando imprime el aviso", printMarker, 5 * time.Second, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ShellRunner{Timeout: tc.timeout}
			ev, err := r.Run(t.Context(), tc.command)
			if err != nil {
				t.Fatal(err)
			}
			if ev.TimedOut != tc.timedOut || ev.ExitCode != tc.exitCode || !strings.Contains(ev.Output, TimeoutMarker) {
				t.Fatalf("se esperaba TimedOut=%v, código %d y el aviso en la salida, se obtuvo %+v", tc.timedOut, tc.exitCode, ev)
			}
		})
	}
}

func TestQATimeout(t *testing.T) {
	if QATimeout != 15*time.Minute {
		t.Fatalf("QATimeout = %v, se esperaban 15 minutos", QATimeout)
	}
	_, runner := (CLIConfig{}).runtimeDeps("")
	if r, ok := runner.(ShellRunner); !ok || r.Timeout != QATimeout {
		t.Fatalf("el ejecutor de QA por defecto debe usar QATimeout, obtuve %+v", runner)
	}
}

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
