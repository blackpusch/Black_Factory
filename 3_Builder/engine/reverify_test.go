package builder

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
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
