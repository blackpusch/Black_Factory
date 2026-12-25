package orchestrator

import (
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestAutoRetryUsesTimedOut(t *testing.T) {
	const marker = ring.TimeoutMarker + ": context deadline exceeded]"
	for _, tc := range []struct {
		name     string
		ev       ring.Evidence
		decision string
		repeated bool
	}{
		{"aviso impreso por el comando", ring.Evidence{Command: "go test", ExitCode: 1, Output: marker}, "ABORT", true},
		{"evidencia antigua sin TimedOut", ring.Evidence{Command: "go test", ExitCode: -1, Output: marker}, "ABORT", true},
		{"tiempo límite sin aviso", ring.Evidence{Command: "go test", ExitCode: -1, TimedOut: true}, "RETRY_CHUNK", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := ring.Attempt{N: 1, Evidence: []ring.Evidence{tc.ev}}
			second := ring.Attempt{N: 2, Evidence: []ring.Evidence{tc.ev}}
			r := run{o: Options{AutoDecide: true}}
			answer, err := r.decide(ring.Chunk{Attempts: []ring.Attempt{first, second}}, second, 3)
			decision, note, _ := strings.Cut(answer, "\n")
			if err != nil || decision != tc.decision || strings.Contains(note, "mismo fallo") != tc.repeated {
				t.Fatalf("decide = %q, %v; se esperaba %s, mismo fallo = %v", answer, err, tc.decision, tc.repeated)
			}
		})
	}
}

func TestAutoRetryIgnoresTimeouts(t *testing.T) {
	timeout := ring.Evidence{Command: "go test", ExitCode: -1, TimedOut: true, Output: "iniciando pruebas\n" + ring.TimeoutMarker + ": context deadline exceeded]"}
	interrupted := ring.Evidence{Command: "go test", ExitCode: -1, Output: "iniciando pruebas\n"}
	failed := ring.Evidence{Command: "go vet", ExitCode: 1, Failures: []string{"error de compilación"}}
	for _, tc := range []struct {
		name     string
		first    []ring.Evidence
		second   []ring.Evidence
		repeated bool
	}{
		{"solo tiempo límite", []ring.Evidence{timeout}, []ring.Evidence{timeout}, false},
		{"salida -1 sin marca", []ring.Evidence{interrupted}, []ring.Evidence{interrupted}, true},
		{"mismo fallo", []ring.Evidence{failed}, []ring.Evidence{failed}, true},
		{"mismo fallo más tiempo límite", []ring.Evidence{failed}, []ring.Evidence{failed, timeout}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := ring.Attempt{N: 1, Evidence: tc.first}
			second := ring.Attempt{N: 2, Evidence: tc.second}
			r := run{o: Options{AutoDecide: true}}
			answer, err := r.decide(ring.Chunk{Attempts: []ring.Attempt{first, second}}, second, 3)
			decision, note, _ := strings.Cut(answer, "\n")
			want := "RETRY_CHUNK"
			if tc.repeated {
				want = "ABORT"
			}
			if err != nil || decision != want || strings.Contains(note, "mismo fallo") != tc.repeated {
				t.Fatalf("decide = %q, %v; se esperaba %s, mismo fallo = %v", answer, err, want, tc.repeated)
			}
			if len(tc.second) > 1 && strings.Contains(note, timeout.Command) {
				t.Errorf("la nota incluye el comando interrumpido: %q", note)
			}
		})
	}
}

func TestTimeoutBreaksRepeatedFailureSequence(t *testing.T) {
	failure := ring.Evidence{Command: "go test", ExitCode: 1, Failures: []string{"--- FAIL: TestA"}}
	timeout := failure
	timeout.ExitCode = -1
	timeout.TimedOut = true
	timeout.Output = "--- FAIL: TestA\n" + ring.TimeoutMarker + ": context deadline exceeded]"

	// Aunque la suite ya imprimió el mismo fallo, el intento interrumpido
	// no puede enlazar los fallos de los intentos 1 y 3.
	first := ring.Attempt{N: 1, Evidence: []ring.Evidence{failure}}
	second := ring.Attempt{N: 2, Evidence: []ring.Evidence{timeout}}
	third := ring.Attempt{N: 3, Evidence: []ring.Evidence{failure}}
	if fp := failureFingerprint(second); fp != "" {
		t.Fatalf("las líneas de fallo del comando interrumpido dejaron una huella: %q", fp)
	}
	chunk := ring.Chunk{Attempts: []ring.Attempt{first, second, third}}
	if note := repeatedFailureNote(chunk, third); note != "" {
		t.Fatalf("los fallos no fueron consecutivos: %q", note)
	}
}

func TestShellTimeoutRetryAndScope(t *testing.T) {
	t.Parallel()
	cmd := "exec sleep 2"
	if runtime.GOOS == "windows" {
		cmd = "ping -n 3 127.0.0.1"
	}
	runner := ring.ShellRunner{Timeout: 100 * time.Millisecond}
	ev, err := runner.Run(t.Context(), cmd)
	if err != nil || ev.ExitCode != -1 || !strings.Contains(ev.Output, ring.TimeoutMarker) {
		t.Fatalf("se esperaba una interrupción de QA por tiempo límite: %+v, %v", ev, err)
	}

	r := run{o: Options{AutoDecide: true}}
	var chunk ring.Chunk
	for n := 1; n <= 3; n++ {
		att := ring.Attempt{N: n, Evidence: []ring.Evidence{ev}}
		chunk.Attempts = append(chunk.Attempts, att)
		answer, err := r.decide(chunk, att, 3)
		want := "RETRY_CHUNK\n"
		if n == 3 {
			want = "ABORT\nbf: reintentos agotados"
		}
		if err != nil || !strings.HasPrefix(answer, want) || strings.Contains(answer, "mismo fallo") {
			t.Fatalf("intento %d: se esperaba %q, se obtuvo %q, %v", n, want, answer, err)
		}
	}

	// La interrupción solo excluye el comando. La infracción sigue contando.
	first := ring.Attempt{N: 1, ScopeViolations: []string{"fuera.go"}}
	second := ring.Attempt{N: 2, ScopeViolations: first.ScopeViolations, Evidence: []ring.Evidence{ev}}
	answer, err := r.decide(ring.Chunk{Attempts: []ring.Attempt{first, second}}, second, 3)
	if err != nil || !strings.HasPrefix(answer, "ABORT\n") || !strings.Contains(answer, "fuera de alcance: fuera.go") {
		t.Fatalf("se esperaba ABORT por la infracción repetida: %q, %v", answer, err)
	}
}

func TestRetryAfterLoadingMixedQAResults(t *testing.T) {
	// Al reanudar, el fallo de vet sigue siendo comparable aunque en el
	// intento anterior otro comando se interrumpiera con fallos parciales.
	failed := ring.Evidence{Command: "go vet", ExitCode: 1, Failures: []string{"error de compilación"}}
	timeout := ring.Evidence{
		Command: "go test", ExitCode: -1, TimedOut: true, Truncated: true,
		Output:   "...\n" + ring.TimeoutMarker + ": context deadline exceeded]",
		Failures: []string{"--- FAIL: TestParcial"},
	}
	chunk := ring.Chunk{Attempts: []ring.Attempt{
		{N: 1, QADone: true, Evidence: []ring.Evidence{timeout, failed}},
		{N: 2, QADone: true, Evidence: []ring.Evidence{failed}},
	}}
	task := t.TempDir()
	store := ring.FileStore{Path: filepath.Join(task, ".ring", "state.json")}
	if err := store.Save(&ring.State{MaxRetries: 3, Chunks: []ring.Chunk{chunk}}); err != nil {
		t.Fatal(err)
	}
	state, err := loadState(task)
	if err != nil {
		t.Fatal(err)
	}
	r := run{o: Options{AutoDecide: true}}
	current := state.Chunks[state.Index]
	answer, err := r.decide(current, current.Attempts[1], state.MaxRetries)
	if err != nil || !strings.HasPrefix(answer, "ABORT\nbf: mismo fallo que el intento anterior (error de compilación)") {
		t.Fatalf("se esperaba ABORT por el fallo repetido de vet al reanudar: %q, %v", answer, err)
	}
}

func TestDecideNotExecutable(t *testing.T) {
	missing := ring.Evidence{Command: "pytest -q", ExitCode: 127}
	denied := ring.Evidence{Command: "./check", ExitCode: 126}
	ok := ring.Evidence{Command: "go vet", ExitCode: 0}
	failed := ring.Evidence{Command: "go test", ExitCode: 1}
	timeout := ring.Evidence{Command: "go test", ExitCode: -1, TimedOut: true}
	for _, tc := range []struct {
		name string
		att  ring.Attempt
		want string
	}{
		{"solo 127", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing}}, "ABORT"},
		{"126 en roja", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{ok}, RedEvidence: []ring.Evidence{denied}}, "ABORT"},
		{"127 y 126", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{ok, missing}, RedEvidence: []ring.Evidence{denied}}, "ABORT"},
		{"127 y 1", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing, failed}}, "RETRY_CHUNK"},
		{"127 y roja válida", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing, {Command: failed.Command}}, RedEvidence: []ring.Evidence{failed}}, "ABORT"},
		{"127 y roja ajena a verify", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing}, RedEvidence: []ring.Evidence{failed}}, "RETRY_CHUNK"},
		{"1 y roja 127", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{failed}, RedEvidence: []ring.Evidence{missing}}, "RETRY_CHUNK"},
		{"127 y timeout en roja", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing}, RedEvidence: []ring.Evidence{timeout}}, "RETRY_CHUNK"},
		{"roja pasa sin la entrega", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing, ok}, RedEvidence: []ring.Evidence{ok}}, "RETRY_CHUNK"},
		{"roja sin ejecutar", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing}, RedNote: "sin commit"}, "RETRY_CHUNK"},
		{"fuera de alcance", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{missing}, ScopeViolations: []string{"otro.go"}}, "RETRY_CHUNK"},
		{"rechazo del Preparador", ring.Attempt{Evidence: []ring.Evidence{missing}}, "RETRY_CHUNK"},
		{"sin evidencia fallida", ring.Attempt{PrepPassed: true, Evidence: []ring.Evidence{ok}}, "RETRY_CHUNK"},
		{"QA PASS", ring.Attempt{QAPassed: true, PrepPassed: true, Evidence: []ring.Evidence{missing}}, "GO_NEXT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.att.N = 1
			r := run{o: Options{AutoDecide: true}}
			answer, err := r.decide(ring.Chunk{Attempts: []ring.Attempt{tc.att}}, tc.att, 3)
			if err != nil || !strings.HasPrefix(answer, tc.want+"\n") {
				t.Fatalf("decide = %q, %v, se esperaba %s", answer, err, tc.want)
			}
			if tc.want != "ABORT" {
				return
			}
			if !strings.HasPrefix(answer, "ABORT\nbf: el comando no se pudo ejecutar") {
				t.Fatalf("motivo incorrecto: %q", answer)
			}
			for _, ev := range append(tc.att.Evidence, tc.att.RedEvidence...) {
				if ev.ExitCode == 126 || ev.ExitCode == 127 {
					if !strings.Contains(answer, ev.Command) || !strings.Contains(answer, strconv.Itoa(ev.ExitCode)) {
						t.Errorf("falta %q con código %d en %q", ev.Command, ev.ExitCode, answer)
					}
				} else if strings.Contains(answer, ev.Command) {
					t.Errorf("el motivo atribuye el fallo a %q: %q", ev.Command, answer)
				}
			}
		})
	}
}

func TestDecideNotExecutableManual(t *testing.T) {
	att := ring.Attempt{N: 1, PrepPassed: true, Evidence: []ring.Evidence{{Command: "pytest", ExitCode: 127}}}
	r := run{o: Options{Ask: func(string) (string, error) { return "RETRY_CHUNK", nil }}}
	answer, err := r.decide(ring.Chunk{Attempts: []ring.Attempt{att}}, att, 3)
	if err != nil || !strings.HasPrefix(answer, "RETRY_CHUNK\n") {
		t.Fatalf("se esperaba el reintento elegido por la persona: %q, %v", answer, err)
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
