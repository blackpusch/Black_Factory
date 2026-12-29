package builder

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	ring "gengiswap/ring"
)

func TestRunChecksReusesCommandsInOrder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	dir := t.TempDir()
	const fail = `echo fallo >> contador; i=0; while [ "$i" -lt 21 ]; do echo "--- FAIL: Test$i"; i=$((i+1)); done; exit 7`
	const pass = "echo exito >> contador; echo OK"
	checks := []CheckResult{
		{Chunk: "uno", Command: fail},
		{Chunk: "dos", Command: pass},
		{Chunk: "tres", Command: " \t" + fail + "\n"},
		{Chunk: "cuatro", Command: pass},
	}
	results, outputs, err := RunChecks(dir, checks)
	if err != nil {
		t.Fatal(err)
	}
	counter, err := os.ReadFile(filepath.Join(dir, "contador"))
	if err != nil {
		t.Fatal(err)
	}
	if string(counter) != "fallo\nexito\n" {
		t.Fatalf("esperaba dos ejecuciones en orden de aparición, obtuve %q", counter)
	}
	if len(results) != len(checks) || len(outputs) != len(checks) {
		t.Fatalf("faltan entradas: %d resultados y %d salidas", len(results), len(outputs))
	}
	if results[0].ExitCode != 7 || len(results[0].Failures) == 0 || !results[0].FailuresTruncated || outputs[0] == "" ||
		results[1].ExitCode != 0 || outputs[1] != "OK\n" {
		t.Fatalf("resultados iniciales inesperados: %+v, %q", results[:2], outputs[:2])
	}
	for i, r := range results {
		if r.Chunk != checks[i].Chunk || r.Command != checks[i].Command || r.Reused != (i >= 2) {
			t.Errorf("entrada %d fuera de orden o con marca incorrecta: %+v", i, r)
		}
	}
	for i, first := range results[:2] {
		repeat := results[i+2]
		if repeat.ExitCode != first.ExitCode || !slices.Equal(repeat.Failures, first.Failures) ||
			repeat.FailuresTruncated != first.FailuresTruncated || outputs[i+2] != outputs[i] {
			t.Errorf("el resultado de %s no coincide con el de %s", repeat.Chunk, first.Chunk)
		}
	}
}

func TestRunChecksWithKnownReusesEvidence(t *testing.T) {
	t.Parallel()
	ev := ring.Evidence{ExitCode: 7, Output: "fallo", Failures: []string{"TestA"}, FailuresTruncated: true}
	checks := []CheckResult{{Chunk: "uno", Command: " echo prueba "}, {Chunk: "dos", Command: "echo prueba"}}
	results, outputs, err := RunChecksWithKnown(t.TempDir(), checks, map[string]ring.Evidence{"echo prueba": ev})
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range checks {
		r := results[i]
		if !r.Reused || r.Chunk != c.Chunk || r.Command != c.Command || r.ExitCode != ev.ExitCode ||
			!slices.Equal(r.Failures, ev.Failures) || !r.FailuresTruncated || outputs[i] != ev.Output {
			t.Fatalf("evidencia incorrecta en %d: %+v, %q", i, r, outputs[i])
		}
	}
	results[0].Failures[0] = "otro"
	if ev.Failures[0] != "TestA" || results[1].Failures[0] != "TestA" {
		t.Fatal("las líneas de fallo deben ser copias independientes")
	}
}

func TestCheckResultDuration(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	const slow, known = "sleep 0.1; exit 3", "echo conocido"
	results, _, err := RunChecksWithKnown(t.TempDir(), []CheckResult{
		{Chunk: "uno", Command: slow}, {Chunk: "dos", Command: slow}, {Chunk: "tres", Command: known},
	}, map[string]ring.Evidence{known: {Command: known, DurationMs: 900, TimedOut: true}})
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; r.Reused || r.ExitCode != 3 || r.DurationMs < 50 {
		t.Errorf("el comando ejecutado lleva la duración de su evidencia: %+v", r)
	}
	for _, r := range results[1:] {
		if !r.Reused || r.DurationMs != 0 {
			t.Errorf("un resultado reutilizado no suma tiempo: %+v", r)
		}
	}
	if results[0].TimedOut || !results[2].TimedOut {
		t.Errorf("timed_out sale de la evidencia: %+v", results)
	}
	for i, want := range []bool{true, false, false} {
		js, err := json.Marshal(results[i])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(js), `"duration_ms"`) != want {
			t.Errorf("duration_ms en el resultado %d: %s", i, js)
		}
	}
}

func TestReverificationReadsOldFile(t *testing.T) {
	t.Parallel()
	const old = `{"head":"abc","results":[{"chunk":"uno","command":"go test","exit_code":0,"reused":true},` +
		`{"chunk":"dos","command":"go vet","exit_code":1,"failures":["TestA"]}],"passed":false,"at":"2026-01-02T03:04:05Z"}`
	var rv Reverification
	if err := json.Unmarshal([]byte(old), &rv); err != nil {
		t.Fatal(err)
	}
	if rv.Head != "abc" || rv.Passed || len(rv.Results) != 2 || !rv.Results[0].Reused || rv.Results[1].ExitCode != 1 {
		t.Fatalf("registro antiguo mal leído: %+v", rv)
	}
	// Al volver a escribirlo no aparecen duraciones que nadie midió.
	if js, err := json.Marshal(rv); err != nil || string(js) != old {
		t.Fatalf("registro antiguo reescrito: %s, %v", js, err)
	}
}

func TestEvidenceAtHeadFiltersLastAttempts(t *testing.T) {
	t.Parallel()
	chunks := []ring.Chunk{
		{},
		{Attempts: []ring.Attempt{
			{CommitRef: "B", QAPassed: true, Evidence: []ring.Evidence{{Command: "anterior"}}},
			{CommitRef: "B", QAPassed: false, Evidence: []ring.Evidence{{Command: "sin QA"}}},
		}},
		{Attempts: []ring.Attempt{{CommitRef: "B", QAPassed: true, Evidence: []ring.Evidence{
			{Command: "fallo", ExitCode: 1},
			{Command: "timeout", TimedOut: true},
			{Command: " suite ", Output: "primera"},
			{Command: "suite", Output: "segunda"},
		}}}},
	}
	known := evidenceAtHead(chunks, "B")
	if len(known) != 1 || known["suite"].Output != "primera" {
		t.Fatalf("evidencia inesperada: %+v", known)
	}
}

func TestReverifyReusesOnlyEvidenceAtHead(t *testing.T) {
	t.Parallel()
	repo, taskDir := newRepo(t), t.TempDir()
	head := func() string {
		t.Helper()
		ref, err := git(repo, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	a := head()
	runGit(t, repo, "commit", "--allow-empty", "-qm", "B")
	b := head()
	manifest, err := json.Marshal(Manifest{Worktree: repo})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "build.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	const (
		c1    = "echo C1 >> .git/contador"
		c2    = "echo C2 >> .git/contador"
		suite = "echo C_suite >> .git/contador"
	)
	writeState(t, taskDir, []ring.Chunk{
		{ID: "uno", VerifyCommands: []string{c1}, Attempts: []ring.Attempt{{
			CommitRef: a, QAPassed: true, Evidence: []ring.Evidence{{Command: c1}},
		}}},
		{ID: "dos", VerifyCommands: []string{c2, suite}, Attempts: []ring.Attempt{{
			CommitRef: b, QAPassed: true, Evidence: []ring.Evidence{
				{Command: " " + c2 + " ", Output: "C2 en B"}, {Command: suite, Output: "suite en B"},
			},
		}}},
	}, nil)

	checkRuns := func(want ...string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(repo, ".git", "contador"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Fields(string(raw)); !slices.Equal(got, want) {
			t.Fatalf("ejecuciones %v, esperaba %v", got, want)
		}
	}
	rv, outputs, err := Reverify(taskDir, now)
	if err != nil {
		t.Fatal(err)
	}
	checkRuns("C1")
	if len(rv.Results) != 3 || rv.Results[0].Reused || !rv.Results[1].Reused || !rv.Results[2].Reused ||
		!slices.Equal(outputs, []string{"", "C2 en B", "suite en B"}) {
		t.Fatalf("resultados en B: %+v, %q", rv, outputs)
	}
	raw, err := os.ReadFile(filepath.Join(taskDir, "reverify.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved Reverification
	if err := json.Unmarshal(raw, &saved); err != nil || !saved.Passed || saved.Head != b {
		t.Fatalf("reverify.json en B: %+v, %v", saved, err)
	}

	runGit(t, repo, "commit", "--allow-empty", "-qm", "C manual")
	rv, _, err = Reverify(taskDir, now)
	if err != nil {
		t.Fatal(err)
	}
	checkRuns("C1", "C1", "C2", "C_suite")
	if !rv.Passed || rv.Head != head() || len(rv.Results) != 3 {
		t.Fatalf("resultados en C: %+v", rv)
	}
	for _, r := range rv.Results {
		if r.Reused {
			t.Errorf("se reutilizó %q en C", r.Command)
		}
	}
}
