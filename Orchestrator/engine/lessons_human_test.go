package orchestrator

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// humanFixRepo crea un repositorio con un commit revisado en una rama de tarea y
// lo integra en main con un squash; si correct, la persona quita el test frágil.
func humanFixRepo(t *testing.T, correct bool) (taskDir string) {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "app")
	os.MkdirAll(repo, 0o755)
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
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "base")
	base := g("rev-parse", "HEAD")
	g("checkout", "-q", "-b", "bf/tarea")
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n\nfunc Dedup() bool { return true }\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "a_test.go"), []byte("package a\n\nfunc TestDedup() {}\n\nfunc TestTextoDelMarkdown() { leerArchitectureMd() }\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "gengis: intento 1")
	reviewed := g("rev-parse", "HEAD")
	g("checkout", "-q", "main")
	g("merge", "-q", "--squash", "bf/tarea")
	if correct {
		os.WriteFile(filepath.Join(repo, "a_test.go"), []byte("package a\n\nfunc TestDedup() {}\n"), 0o644)
		g("add", "-A")
	}
	g("commit", "-qm", "fix: deduplicación")

	taskDir = filepath.Join(t.TempDir(), "gengis", "gengis_task", "tarea")
	writeJSONFile(t, filepath.Join(taskDir, "build.json"), map[string]string{"repo": repo, "doc": "/v/projects/demo/ftd/tarea.md"})
	writeJSONFile(t, filepath.Join(taskDir, "gate", "integration.json"), map[string]string{"target": "main", "reviewed_head": reviewed, "merge_base": base})
	return taskDir
}

func TestHumanCorrectionAtIntegrationIsObserved(t *testing.T) {
	t.Parallel()
	txt := humanCorrection(humanFixRepo(t, true))
	if !strings.Contains(txt, "una persona cambió lo revisado") || !strings.Contains(txt, "a_test.go (+0 −2)") ||
		!strings.Contains(txt, "- func TestTextoDelMarkdown() { leerArchitectureMd() }") {
		t.Fatalf("la corrección humana debe observarse con archivo y líneas: %q", txt)
	}
	if strings.Contains(txt, "a.go (") && !strings.Contains(txt, "a_test.go") {
		t.Fatalf("solo cambió el test: %q", txt)
	}
}

func TestNoHumanCorrectionWhenIntegratedAsReviewed(t *testing.T) {
	t.Parallel()
	if txt := humanCorrection(humanFixRepo(t, false)); txt != "" {
		t.Fatalf("integrado tal cual: nada que observar, got %q", txt)
	}
}

// La observación llega a bf retro como human_fix, para el chef o el preparador.
func TestRetroCollectsHumanFix(t *testing.T) {
	t.Parallel()
	taskDir := humanFixRepo(t, true)
	writeJSONFile(t, filepath.Join(taskDir, "cycle", "decision.json"), map[string]string{"verdict": "APPROVE"})
	workdir := filepath.Dir(filepath.Dir(filepath.Dir(taskDir)))
	obs, err := CollectObservations(workdir)
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 1 || obs[0].Kind != ObsHumanFix || obs[0].Ref != "demo/tarea/humano" {
		t.Fatalf("esperaba una observación human_fix: %+v", obs)
	}
	if !contains(rolesForObs[ObsHumanFix], "chef") {
		t.Fatal("una corrección humana enseña al chef")
	}
}
