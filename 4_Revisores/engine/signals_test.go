package reviewers

import (
	"strings"
	"testing"
)

const kindExec = "ejecución de comandos o código"

// oneLineDiff construye un diff sintético que añade una sola línea a file.
func oneLineDiff(file, line string) string {
	return "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -0,0 +1 @@\n+" + line + "\n"
}

func hasKind(sig []Signal, kind string) bool {
	for _, s := range sig {
		if s.Kind == kind {
			return true
		}
	}
	return false
}

func TestSignalsCommandExecution(t *testing.T) {
	t.Parallel()
	detect := []string{
		`cmd := exec.Command("git", "status")`,
		`cmd := exec.CommandContext(ctx, "git", "status")`,
		`var f = exec.CommandContext`,
		`p, err := exec.LookPath("git")`,
		`import "os/exec"`,
		`import x "os/exec"`,
		`	"os/exec"`,
		`	x "os/exec"`,
		`import ("os/exec")`,
		`	"os/exec" /* nota */`,
		`c := &exec.Cmd{Path: bin}`,
		`err := syscall.Exec(bin, args, env)`,
		`pid, err := syscall.ForkExec(bin, args, attr)`,
		`p, err := os.StartProcess(bin, args, attr)`,
	}
	for _, line := range detect {
		sig, _ := ScanSignals(oneLineDiff("src/run.go", line))
		if !hasKind(sig, kindExec) {
			t.Errorf("debe detectar %q como %q: %+v", line, kindExec, sig)
		}
	}
	ignore := []string{
		`// execute the plan step by step`,
		`r := executor.Command("build")`,
		`// run the command and wait for it`,
		`	"os/execx"`,
	}
	for _, line := range ignore {
		if sig, _ := ScanSignals(oneLineDiff("src/run.go", line)); hasKind(sig, kindExec) {
			t.Errorf("no debe detectar %q: %+v", line, sig)
		}
	}
}

func TestSignalsInTest(t *testing.T) {
	t.Parallel()
	line := `cmd := exec.Command("ls")`
	sig, _ := ScanSignals(oneLineDiff("pkg/x_test.go", line))
	if len(sig) != 1 || !sig[0].InTest || sig[0].Kind != kindExec {
		t.Fatalf("la señal en x_test.go debe llevar InTest: %+v", sig)
	}
	r := signalReasons(sig)
	if len(r) != 1 || !strings.HasSuffix(r[0], " [prueba]") {
		t.Fatalf("el motivo debe terminar en \" [prueba]\": %v", r)
	}
	sig, _ = ScanSignals(oneLineDiff("pkg/x.go", line))
	if len(sig) != 1 || sig[0].InTest {
		t.Fatalf("la señal en x.go no lleva InTest: %+v", sig)
	}
	r = signalReasons(sig)
	if len(r) != 1 || strings.Contains(r[0], "[prueba]") || r[0] != "operación sensible en el código añadido ("+kindExec+"): pkg/x.go:1" {
		t.Fatalf("fuera de pruebas el motivo no cambia: %v", r)
	}
	// Una señal eliminada en una prueba también lleva el sufijo.
	gone := "diff --git a/pkg/x_test.go b/pkg/x_test.go\n--- a/pkg/x_test.go\n+++ b/pkg/x_test.go\n@@ -1 +0,0 @@\n-" + line + "\n"
	sig, _ = ScanSignals(gone)
	r = signalReasons(sig)
	if len(sig) != 1 || !sig[0].Removed || !sig[0].InTest || len(r) != 1 || !strings.HasSuffix(r[0], "(versión anterior) [prueba]") {
		t.Fatalf("señal eliminada en prueba: %+v %v", sig, r)
	}
}
