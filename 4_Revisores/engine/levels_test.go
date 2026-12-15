package reviewers

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveLevelPrecedence(t *testing.T) {
	t.Parallel()
	levels := map[string][]string{
		"A": {"src/**", "lib/util.go"},
		"C": {"src/pay/**", "lib/util.go"},
		"D": {"src/pay/keys.go"},
	}
	cases := map[string]string{
		"src/main.go":     "A", // solo A
		"src/pay/x.go":    "C", // A y C: gana C
		"lib/util.go":     "C", // A y C con el mismo archivo: gana C
		"src/pay/keys.go": "D", // A, C y D: gana D
		"docs/guia.md":    "B", // sin coincidencia
		"lib/other.go":    "B",
	}
	for f, want := range cases {
		if got := ResolveLevel(levels, f); got != want {
			t.Errorf("ResolveLevel(%q) = %q; esperado %q", f, got, want)
		}
	}
	if got := ResolveLevel(nil, "src/main.go"); got != "B" {
		t.Errorf("sin niveles todo es B: %q", got)
	}
}

func TestResolveLevelsMaxAndFiles(t *testing.T) {
	t.Parallel()
	levels := map[string][]string{"A": {"src/**"}, "C": {"src/pay/**"}}
	cases := []struct {
		name  string
		files []string
		level string
		byLvl map[string][]string
	}{
		{"sin archivos", nil, "B", nil},
		{"solo A", []string{"src/b.go", "src/a.go"}, "A", map[string][]string{"A": {"src/a.go", "src/b.go"}}},
		{"A y B da B", []string{"src/a.go", "lib/z.go"}, "B", map[string][]string{"A": {"src/a.go"}}},
		{"A, B y C da C", []string{"lib/z.go", "src/pay/x.go", "src/a.go"}, "C", map[string][]string{"A": {"src/a.go"}, "C": {"src/pay/x.go"}}},
		{"sin coincidencia da B", []string{"lib/z.go"}, "B", nil},
	}
	for _, c := range cases {
		lvl, by := resolveLevels(levels, c.files)
		if lvl != c.level || !reflect.DeepEqual(by, c.byLvl) {
			t.Errorf("%s: nivel %q %v; esperado %q %v", c.name, lvl, by, c.level, c.byLvl)
		}
	}
}

func addedDiff(file, line string) string {
	return "diff --git a/" + file + " b/" + file + "\n+++ b/" + file + "\n@@ -1,1 +1,2 @@\n package x\n+" + line + "\n"
}

func removedDiff(file, line string) string {
	return "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1,2 +1,1 @@\n package x\n-" + line + "\n"
}

// La decisión 4: blando si y solo si no es Removed, el archivo es de nivel A
// o B, y es una prueba o el tipo es idempotencia o deduplicación.
func TestSoftReasonsSignals(t *testing.T) {
	t.Parallel()
	const dedup = "func dedupe(k string) bool { return true }"
	const execLine = `var _ = exec.Command("ls")`
	levels := map[string][]string{"A": {"a/**"}, "C": {"c/**"}}
	cases := []struct {
		name string
		diff string
		soft bool
	}{
		{"dedup en x_test.go de nivel B", addedDiff("x_test.go", dedup), true},
		{"dedup en x.go de nivel B", addedDiff("x.go", dedup), true},
		{"exec en x_test.go de nivel B", addedDiff("x_test.go", execLine), true},
		{"exec en x.go de nivel B", addedDiff("x.go", execLine), false},
		{"exec en prueba de nivel A", addedDiff("a/x_test.go", execLine), true},
		{"dedup en prueba de nivel C", addedDiff("c/x_test.go", dedup), false},
		{"Removed en x_test.go de nivel B", removedDiff("x_test.go", dedup), false},
		{"Removed exec en x_test.go de nivel B", removedDiff("x_test.go", execLine), false},
	}
	for _, c := range cases {
		sig, _ := ScanSignals(c.diff)
		if len(sig) != 1 {
			t.Fatalf("%s: se esperaba una señal: %+v", c.name, sig)
		}
		_, reasons, _, _ := classify([]string{sig[0].File}, nil, nil, sig)
		sr := signalReasons(sig)[0]
		if !containsReason(reasons, sr) {
			t.Fatalf("%s: el motivo de señal %q debe estar en TierReasons %v", c.name, sr, reasons)
		}
		soft := softReasons(levels, reasons, nil, sig)
		if got := containsReason(soft, sr); got != c.soft {
			t.Errorf("%s: blando=%v; esperado %v (soft %v)", c.name, got, c.soft, soft)
		}
		for _, s := range soft {
			if !containsReason(reasons, s) {
				t.Errorf("%s: SoftReasons debe ser un subconjunto de TierReasons: %q", c.name, s)
			}
		}
	}
}

func TestSoftReasonsG4(t *testing.T) {
	t.Parallel()
	levels := map[string][]string{"C": {"c/**"}}
	cases := []struct {
		name string
		hits []G4Hit
		soft bool
	}{
		{"todo en pruebas de nivel B", []G4Hit{{File: "x_test.go", Line: 2, Message: "m", InTest: true}, {File: "y_test.go", Line: 3, Message: "m", InTest: true}}, true},
		{"uno fuera de pruebas", []G4Hit{{File: "x_test.go", Line: 2, Message: "m", InTest: true}, {File: "x.go", Line: 2, Message: "m"}}, false},
		{"en prueba de nivel C", []G4Hit{{File: "c/x_test.go", Line: 2, Message: "m", InTest: true}}, false},
	}
	for _, c := range cases {
		var g4 []string
		var files []string
		for _, h := range c.hits {
			g4 = append(g4, h.String())
			files = append(files, h.File)
		}
		_, reasons, _, _ := classify(files, nil, g4, nil)
		soft := softReasons(levels, reasons, c.hits, nil)
		g4Reason := fmt.Sprintf("posibles datos sensibles en el diff (G4): %d", len(c.hits))
		if !containsReason(reasons, g4Reason) {
			t.Fatalf("%s: falta el motivo G4 en %v", c.name, reasons)
		}
		if got := containsReason(soft, g4Reason); got != c.soft {
			t.Errorf("%s: blando=%v; esperado %v (soft %v)", c.name, got, c.soft, soft)
		}
	}
}

func TestLevelsWithAutoCRLF(t *testing.T) {
	t.Parallel()
	const file = ".blackfactory.json"
	task, wt := fixtureWithBase(t, map[string]string{
		file: `{"levels":{"C":[".blackfactory.json"]}}` + "\n",
	}, nil)
	runGit(t, wt, "config", "core.autocrlf", "true")
	runGit(t, wt, "config", "core.safecrlf", "warn")
	// El aviso de conversión de LF a CRLF no debe prefijar la ruta en git diff -z.
	if err := os.WriteFile(filepath.Join(wt, file), []byte(`{"levels":{"A":[".blackfactory.json"]}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Compute(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 2 || !containsReason(p.TierReasons, "instrucciones o configuración del arnés de agentes: "+file) {
		t.Errorf("falta el motivo del arnés: tier=%d, motivos=%v", p.Tier, p.TierReasons)
	}
	if p.Level != "C" || !reflect.DeepEqual(p.LevelFiles, map[string][]string{"C": {file}}) {
		t.Errorf("debe conservar el nivel de la base: %q %v", p.Level, p.LevelFiles)
	}
}

func TestGitErrorIncludesStderr(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "directorio-inexistente")
	if _, err := git(dir, "status"); err == nil || !strings.Contains(err.Error(), "directorio-inexistente") {
		t.Fatalf("falta el diagnóstico de git sobre el directorio: %v", err)
	}
}

// Los niveles de un repo git temporal se leen del commit base: el
// .blackfactory.json del árbol de la tarea no cambia el nivel.
func TestLevelsFromBaseCommitInTempRepo(t *testing.T) {
	t.Parallel()
	task, wt := fixtureWithBase(t,
		map[string]string{".blackfactory.json": `{"levels":{"A":["src/**"],"C":["src/pay/**"]}}` + "\n"},
		map[string]string{"src/main.go": "package src\n", "src/pay/charge.go": "package pay\n", "lib/z.go": "package lib\n"})
	p, err := Compute(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"A": {"src/main.go"}, "C": {"src/pay/charge.go"}}
	if p.Level != "C" || !reflect.DeepEqual(p.LevelFiles, want) {
		t.Fatalf("Level es el máximo: %q %v", p.Level, p.LevelFiles)
	}
	// Se intenta rebajar el nivel desde el worktree (sin commit y con commit).
	os.WriteFile(filepath.Join(wt, ".blackfactory.json"), []byte(`{"levels":{"A":["src/**","lib/**"]}}`+"\n"), 0o644)
	for _, commit := range []bool{false, true} {
		if commit {
			runGit(t, wt, "add", "-A")
			runGit(t, wt, "commit", "-qm", "rebaja de niveles")
		}
		p2, err := Compute(task, emptyVault(t), now)
		if err != nil {
			t.Fatal(err)
		}
		if p2.Level != "C" || !reflect.DeepEqual(p2.LevelFiles, want) {
			t.Fatalf("commit=%v: el .blackfactory.json del worktree no debe cambiar el nivel: %q %v", commit, p2.Level, p2.LevelFiles)
		}
		if !strings.Contains(strings.Join(p2.TierReasons, "|"), "arnés de agentes: .blackfactory.json") {
			t.Fatalf("modificar .blackfactory.json sigue siendo motivo del arnés: %v", p2.TierReasons)
		}
	}
}
