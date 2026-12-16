package orchestrator

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

func TestShortLanePre(t *testing.T) {
	t.Parallel()
	on := bfcore.ProjectConfig{ShortLane: true, Levels: map[string][]string{"C": {"core/"}}}
	ok := intake.WorkItem{Lane: intake.LaneFTD, ScopeSize: "bounded", DecisionsInterdependent: "false", AffectedPaths: []string{"src/a.go"}}
	tests := []string{"go test ./..."}
	if why := shortLanePre(on, ok, nil, "main", tests); why != "" {
		t.Fatalf("debería aplicar: %s", why)
	}
	mod := func(f func(*intake.WorkItem)) intake.WorkItem { w := ok; f(&w); return w }
	for name, c := range map[string]struct {
		cfg    bfcore.ProjectConfig
		w      intake.WorkItem
		zones  []string
		target string
		tests  []string
	}{
		"sin short_lane":      {bfcore.ProjectConfig{}, ok, nil, "main", tests},
		"sin destino":         {on, ok, nil, "", tests},
		"sin pruebas":         {on, ok, nil, "main", nil},
		"ASDD":                {on, mod(func(w *intake.WorkItem) { w.Lane = intake.LaneASDD }), nil, "main", tests},
		"alcance grande":      {on, mod(func(w *intake.WorkItem) { w.ScopeSize = "large" }), nil, "main", tests},
		"decisiones abiertas": {on, mod(func(w *intake.WorkItem) { w.OpenDecisions = []string{"x — condiciona: y"} }), nil, "main", tests},
		"sin rutas":           {on, mod(func(w *intake.WorkItem) { w.AffectedPaths = nil }), nil, "main", tests},
		"zona de riesgo":      {on, ok, []string{"RZ-001"}, "main", tests},
		"nivel C":             {on, mod(func(w *intake.WorkItem) { w.AffectedPaths = []string{"core/x.go"} }), nil, "main", tests},
	} {
		if why := shortLanePre(c.cfg, c.w, c.zones, c.target, c.tests); why == "" {
			t.Errorf("%s: no debería aplicar", name)
		}
	}
}

func TestShortLanePost(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1,2 @@\n package a\n+var X = 1\n"
	if why := shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, nil, nil); len(why) != 0 {
		t.Fatalf("debería pasar: %v", why)
	}
	for name, why := range map[string][]string{
		"fuera de rutas": shortLanePost(diff, []string{"src/a.go", "README.md"}, []string{"src/"}, nil, nil, nil),
		"nada":           shortLanePost("", nil, []string{"src/"}, nil, nil, nil),
		"secreto G4":     shortLanePost(diff+"+const k = \"AKIAABCDEFGHIJKLMNOP\"\n", []string{"src/a.go"}, []string{"src/"}, nil, nil, nil),
		"nivel C":        shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, map[string][]string{"C": {"src/"}}, nil),
		"zona":           shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, []string{"RZ-001"}, nil, nil),
		"BASTION grave": shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, nil,
			[]bfcore.BastionFinding{{Tool: "gitleaks", Rule: "aws", File: "src/a.go", Grave: true}}),
		"diff enorme": shortLanePost(diff+strings.Repeat("+x\n", 60000), []string{"src/a.go"}, []string{"src/"}, nil, nil, nil),
	} {
		if len(why) == 0 {
			t.Errorf("%s: debería descartarse", name)
		}
	}
}

// shortRepo activa short_lane en la base del repositorio de prueba.
func shortRepo(t *testing.T) (repo, vault, work string) {
	repo, vault, work = setup(t)
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"short_lane": true}`+"\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "activa el carril corto")
	return repo, vault, work
}

func TestRunShortLaneOpensPR(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := shortRepo(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, "carril corto") {
			os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\n"), 0o644)
			return "hecho", nil
		}
		t.Error("el carril corto no debe llegar al anillo")
		return "", nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{"grep -q dos src/a.txt"}
	var gotBranch, gotBase, gotBody string
	o.OpenPR = func(dir, branch, b, title, body string) (string, error) {
		gotBranch, gotBase, gotBody = branch, b, body
		return "https://example.invalid/pr/1", nil
	}
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if res.Stage != StageShortPR || res.PR != "https://example.invalid/pr/1" || res.TaskDir != "" {
		t.Fatalf("resultado: %+v\n%s", res, log.String())
	}
	if !strings.HasPrefix(gotBranch, "bf-corto/") || gotBase != "main" || !strings.Contains(gotBody, "`grep -q dos src/a.txt`") {
		t.Fatalf("PR: rama %q base %q cuerpo %q", gotBranch, gotBase, gotBody)
	}
	// La rama queda con el commit; main no cambia (nunca se integra solo).
	if out := gitT(t, repo, "show", gotBranch+":src/a.txt"); out != "uno\ndos" {
		t.Fatalf("rama: %q", out)
	}
	if out := gitT(t, repo, "show", "main:src/a.txt"); out != "uno" {
		t.Fatalf("main cambió: %q", out)
	}
	if strings.Contains(gitT(t, repo, "worktree", "list"), "corto-") {
		t.Fatal("el worktree del carril corto debe borrarse")
	}
}

func TestRunShortLaneFallsBack(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := shortRepo(t)
	agents, _ := mockFactory(t, "FTD", false)
	base := agents["chef"]
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, "carril corto") {
			os.WriteFile(filepath.Join(req.WorkDir, "README.md"), []byte("fuera de alcance\n"), 0o644)
			return "hecho", nil
		}
		out, err := base.Run(context.Background(), req)
		return out.Output, err
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.OpenPR = func(string, string, string, string, string) (string, error) {
		t.Error("no debe abrirse PR")
		return "", nil
	}
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if res.Stage != StageIntegrated || !strings.Contains(log.String(), "carril corto descartado: archivo fuera de las rutas afectadas: README.md") {
		t.Fatalf("debe seguir el carril normal: %+v\n%s", res, log.String())
	}
	if strings.Contains(gitT(t, repo, "branch", "--list", "bf-corto/*"), "bf-corto") {
		t.Fatal("la rama del intento descartado debe borrarse")
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func TestResumeShortPRIsTerminal(t *testing.T) {
	t.Parallel()
	r := &run{}
	_, err := r.resumeFrom(context.Background(), Record{Result: Result{Stage: StageShortPR, PR: "https://example.invalid/pr/1"}})
	if err == nil || !strings.Contains(err.Error(), "nada que reanudar") || !closingStages[StageShortPR] {
		t.Fatalf("carril corto terminado: %v", err)
	}
}
