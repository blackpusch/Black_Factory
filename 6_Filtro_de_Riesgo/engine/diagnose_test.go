package riskgate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	builder "blackfactory/builder"
)

func TestDiagnoseFailuresReusesProjectDiagnosis(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	commitOnTarget(t, repo, map[string]string{"prueba": "TestBase\n"})
	base := head(t, repo)
	commitOnTarget(t, repo, map[string]string{"prueba": "TestCambio\n"})

	counter := filepath.Join(t.TempDir(), "contador")
	cmd := "cat prueba >> '" + counter + "'; echo \"--- FAIL: $(cat prueba)\"; exit 1"
	checks := []builder.CheckResult{
		{Chunk: "proyecto", Command: cmd, ExitCode: 1},
		{Chunk: "uno", Command: " " + cmd + "\t", ExitCode: 1},
		{Chunk: "dos", Command: cmd, ExitCode: 1},
	}
	if err := diagnoseFailures(repo, head(t, repo), base, checks); err != nil {
		t.Fatal(err)
	}
	runs, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if string(runs) != "TestCambio\nTestBase\n" {
		t.Fatalf("esperaba una ejecución por copia limpia, obtuve %q", runs)
	}
	if checks[0].Diagnosis != DiagRegression || !strings.Contains(checks[0].DiagnosisNote, "TestCambio") {
		t.Fatalf("diagnóstico del proyecto inesperado: %+v", checks[0])
	}
	for _, c := range checks[1:] {
		if c.Diagnosis != checks[0].Diagnosis || c.DiagnosisNote != checks[0].DiagnosisNote {
			t.Errorf("diagnóstico distinto en %s: %+v", c.Chunk, c)
		}
	}
}

// Con líneas de fallo truncadas, la comparación no puede descartar lo que no se capturó.
func TestCompareFailuresWithTruncatedEvidence(t *testing.T) {
	t.Parallel()
	r := func(truncated bool, fails ...string) builder.CheckResult {
		return builder.CheckResult{ExitCode: 1, Failures: fails, FailuresTruncated: truncated}
	}
	cases := []struct {
		name         string
		change, base builder.CheckResult
		want         string
	}{
		{"iguales, sin truncar", r(false, "--- FAIL: A"), r(false, "--- FAIL: A (0.01s)"), DiagPreexisting},
		{"cambio truncado sin fallos nuevos visibles", r(true, "--- FAIL: A"), r(false, "--- FAIL: A"), DiagUndetermined},
		{"base truncada y un fallo «nuevo» del cambio", r(false, "--- FAIL: B"), r(true, "--- FAIL: A"), DiagUndetermined},
		{"cambio truncado pero con un fallo nuevo visible y base completa", r(true, "--- FAIL: B"), r(false, "--- FAIL: A"), DiagRegression},
		{"base truncada y fallos del cambio contenidos en ella", r(false, "--- FAIL: A"), r(true, "--- FAIL: A"), DiagPreexisting},
	}
	for _, c := range cases {
		if got, _ := compareFailures(c.change, c.base); got != c.want {
			t.Errorf("%s: %q, esperaba %q", c.name, got, c.want)
		}
	}
}

// Caso del informe: 20 fallos compartidos y un vigesimoprimero exclusivo del
// cambio. Con el tope de 20 líneas, el 21.º no se captura: no puede declararse
// preexistente.
func TestDiagnosisTwentySharedPlusOneNewIsUndetermined(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo := t.TempDir()
	g := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q", "-b", "main")
	g("config", "user.email", "t@t")
	g("config", "user.name", "t")
	g("config", "commit.gpgsign", "false")
	os.WriteFile(filepath.Join(repo, "README"), []byte("x\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "base")
	base := g("rev-parse", "HEAD")
	os.WriteFile(filepath.Join(repo, "nuevo"), []byte("x\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "cambio")
	change := g("rev-parse", "HEAD")

	var shared strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&shared, "echo '--- FAIL: TestComun%02d'; ", i)
	}
	cmd := shared.String() + "if test -f nuevo; then echo '--- FAIL: TestSoloDelCambio'; fi; exit 1"
	checks := []builder.CheckResult{{Chunk: "proyecto", Command: cmd, ExitCode: 1}}
	if err := diagnoseFailures(repo, change, base, checks); err != nil {
		t.Fatal(err)
	}
	if checks[0].Diagnosis != DiagUndetermined || !strings.Contains(checks[0].DiagnosisNote, "truncadas") {
		t.Fatalf("20 compartidos + 1 nuevo no capturado: indeterminada por truncado, no preexistente: %+v", checks[0])
	}
}
