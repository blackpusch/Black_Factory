package reviewers

import (
	"slices"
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

func TestSignalsPairWithinHunk(t *testing.T) {
	t.Parallel()
	const header = "diff --git a/pkg/run_test.go b/pkg/run_test.go\n--- a/pkg/run_test.go\n+++ b/pkg/run_test.go\n"
	const kindMutex = "concurrencia o bloqueos"
	for _, tc := range []struct {
		name string
		diff string
		want []Signal
	}{
		{
			name: "realineación de gofmt",
			diff: "@@ -7 +7 @@\n- mu sync.Mutex\n+\tmu    sync.Mutex\n",
		},
		{
			name: "realinear un campo no oculta la eliminación de otro",
			diff: "@@ -7,2 +7 @@\n- mu sync.Mutex\n- lock sync.Mutex\n+ mu\t\tsync.Mutex\n",
			want: []Signal{
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 8, Text: "lock sync.Mutex", Removed: true, InTest: true},
			},
		},
		{
			name: "se elimina la segunda copia",
			diff: "@@ -7,2 +7 @@\n- mu sync.Mutex\n- mu sync.Mutex\n+ mu sync.Mutex\n",
			want: []Signal{
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 8, Text: "mu sync.Mutex", Removed: true, InTest: true},
			},
		},
		{
			name: "cambia el comando",
			diff: "@@ -7 +12 @@\n- cmd := exec.Command(\"a\")\n+ cmd := exec.Command(\"b\")\n",
			want: []Signal{
				{Kind: kindExec, File: "pkg/run_test.go", Line: 7, Text: `cmd := exec.Command("a")`, Removed: true, InTest: true},
				{Kind: kindExec, File: "pkg/run_test.go", Line: 12, Text: `cmd := exec.Command("b")`, InTest: true},
			},
		},
		{
			name: "sin emparejar entre hunks",
			diff: "@@ -7 +6,0 @@\n- mu sync.Mutex\n@@ -20,0 +20 @@\n+ mu sync.Mutex\n",
			want: []Signal{
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 7, Text: "mu sync.Mutex", Removed: true, InTest: true},
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 20, Text: "mu sync.Mutex", InTest: true},
			},
		},
		{
			name: "los pares no consumen el límite",
			diff: "@@ -1 +1,4 @@\n- mu sync.Mutex\n" + strings.Repeat("+ mu sync.Mutex\n", 4),
			want: []Signal{
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 2, Text: "mu sync.Mutex", InTest: true},
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 3, Text: "mu sync.Mutex", InTest: true},
				{Kind: kindMutex, File: "pkg/run_test.go", Line: 4, Text: "mu sync.Mutex", InTest: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, truncated := ScanSignals(header + tc.diff)
			if truncated || !slices.Equal(got, tc.want) {
				t.Fatalf("señales: %+v, truncated=%v; se esperaba %+v sin recorte", got, truncated, tc.want)
			}
		})
	}
}

func TestAssessDiffSignalPairing(t *testing.T) {
	t.Parallel()
	const header = "diff --git a/src/run.go b/src/run.go\n--- a/src/run.go\n+++ b/src/run.go\n"
	const alignment = "-var mu sync.Mutex\n+var mu\t\tsync.Mutex\n"
	files := []string{"src/run.go"}

	t.Run("solo realineación", func(t *testing.T) {
		a := AssessDiff(header+"@@ -7 +7 @@\n"+alignment, files, nil, nil)
		if len(a.Signals) != 0 || a.SignalsCapped || a.Tier != 1 || !slices.Equal(a.Required, []string{RoleQuality}) {
			t.Fatalf("la realineación debe conservar el nivel de código ordinario: %+v", a)
		}
	})

	t.Run("realineación y retirada de un control de acceso", func(t *testing.T) {
		diff := header + "@@ -7,3 +7,3 @@\n" + alignment +
			" func run() {\n-  if user.IsAdmin {\n+  if user.Active {\n"
		a := AssessDiff(diff, files, nil, nil)
		want := Signal{Kind: "control de acceso", File: "src/run.go", Line: 9, Text: "if user.IsAdmin {", Removed: true}
		if !slices.Equal(a.Signals, []Signal{want}) || a.SignalsCapped {
			t.Fatalf("se esperaba solo la retirada del control de acceso: %+v", a)
		}
		if a.Tier != 2 || !slices.Contains(a.Required, RoleSecurity) {
			t.Fatalf("retirar el control de acceso debe exigir seguridad: %+v", a)
		}
	})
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
