package orchestrator

import (
	"strings"
	"testing"

	ring "gengiswap/ring"
)

func TestFailureFingerprint(t *testing.T) {
	makeAttempt := func(command string, exit int, lines ...string) ring.Attempt {
		return ring.Attempt{Evidence: []ring.Evidence{{Command: command, ExitCode: exit, Failures: lines}}}
	}
	const cmd = "go test ./..."
	base := failureFingerprint(makeAttempt(cmd, 1, "--- FAIL: TestA (0.04s)", "FAIL\tpkg\t0.720s"))
	if base == "" {
		t.Fatal("falta la huella de la prueba rota")
	}
	for _, tc := range []struct {
		name string
		att  ring.Attempt
		same bool
	}{
		{"duraciones, orden y duplicados", makeAttempt(cmd, 1, "FAIL  pkg (1m)", "  --- FAIL: TestA  12ms ", "--- FAIL: TestA (0.01s)"), true},
		{"otra prueba", makeAttempt(cmd, 1, "--- FAIL: TestB (0.04s)", "FAIL pkg 0.720s"), false},
		{"otro comando", makeAttempt("go test", 1, "--- FAIL: TestA", "FAIL pkg"), false},
		{"otro código", makeAttempt(cmd, 2, "--- FAIL: TestA", "FAIL pkg"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := failureFingerprint(tc.att); got == "" || (got == base) != tc.same {
				t.Errorf("huella %q, base %q, se esperaba igualdad = %v", got, base, tc.same)
			}
		})
	}
	success := makeAttempt(cmd, 0, "mensaje irrelevante")
	if failureFingerprint(success) != "" || failureFingerprint(ring.Attempt{}) != "" {
		t.Error("sin evidencias fallidas ni violaciones, la huella debe estar vacía")
	}
	a := ring.Attempt{ScopeViolations: []string{"b", "a"}}
	b := ring.Attempt{ScopeViolations: []string{"a", "b"}, Evidence: success.Evidence}
	if got := failureFingerprint(a); got == "" || got != failureFingerprint(b) {
		t.Error("la huella de alcance debe ignorar el orden y la evidencia que pasó")
	}
	b.ScopeViolations = []string{"a"}
	if failureFingerprint(a) == failureFingerprint(b) {
		t.Error("cambiar las violaciones debe cambiar la huella")
	}
}

func TestDecideAutoRetry(t *testing.T) {
	failed := ring.Attempt{Evidence: []ring.Evidence{{Command: "go test", ExitCode: 1, Failures: []string{"TestA", "TestB", "TestC", "TestD"}}}}
	other := ring.Attempt{ScopeViolations: []string{"src/b"}}
	passed := failed
	passed.QAPassed = true
	for _, tc := range []struct {
		name     string
		attempts []ring.Attempt
		decision string
		note     string
	}{
		{"primer fallo", []ring.Attempt{failed}, "RETRY_CHUNK", ""},
		{"mismo fallo", []ring.Attempt{failed, failed}, "ABORT", "bf: mismo fallo que el intento anterior (TestA | TestB | TestC); no se reintenta: revisa el pedido o las pruebas"},
		{"otro fallo", []ring.Attempt{failed, other}, "RETRY_CHUNK", ""},
		{"huellas vacías", []ring.Attempt{{}, {}}, "RETRY_CHUNK", ""},
		{"agotados", []ring.Attempt{failed, other, other}, "ABORT", "reintentos agotados"},
		{"QA PASS", []ring.Attempt{failed, passed}, "GO_NEXT", ""},
		{"el anterior pasó", []ring.Attempt{passed, failed}, "RETRY_CHUNK", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range tc.attempts {
				tc.attempts[i].N = i + 1
			}
			r := run{o: Options{AutoDecide: true}}
			answer, err := r.decide(ring.Chunk{Attempts: tc.attempts}, tc.attempts[len(tc.attempts)-1], 3)
			decision, note, _ := strings.Cut(answer, "\n")
			if err != nil || decision != tc.decision || !strings.Contains(note, tc.note) {
				t.Errorf("decide = %q, %v; se esperaba %s con %q", answer, err, tc.decision, tc.note)
			}
		})
	}
}
