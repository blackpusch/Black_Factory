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
	if why := shortLanePre(on, ok, nil, "main", tests, nil); why != "" {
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
		if why := shortLanePre(c.cfg, c.w, c.zones, c.target, c.tests, nil); why == "" {
			t.Errorf("%s: no debería aplicar", name)
		}
	}
}

func TestShortLanePost(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1,2 @@\n package a\n+var X = 1\n"
	none := bfcore.ProjectConfig{}
	if why := shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, nil, nil, none); len(why) != 0 {
		t.Fatalf("debería pasar: %v", why)
	}
	for name, why := range map[string][]string{
		"fuera de rutas": shortLanePost(diff, []string{"src/a.go", "README.md"}, []string{"src/"}, nil, nil, nil, none),
		"nada":           shortLanePost("", nil, []string{"src/"}, nil, nil, nil, none),
		"secreto G4":     shortLanePost(diff+"+const k = \"AKIAABCDEFGHIJKLMNOP\"\n", []string{"src/a.go"}, []string{"src/"}, nil, nil, nil, none),
		"nivel C":        shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, map[string][]string{"C": {"src/"}}, nil, none),
		"zona":           shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, []string{"RZ-001"}, nil, nil, none),
		"BASTION grave": shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, nil,
			[]bfcore.BastionFinding{{Tool: "gitleaks", Rule: "aws", File: "src/a.go", Grave: true}}, none),
		"diff enorme": shortLanePost(diff+strings.Repeat("+x\n", 60000), []string{"src/a.go"}, []string{"src/"}, nil, nil, nil, none),
	} {
		if len(why) == 0 {
			t.Errorf("%s: debería descartarse", name)
		}
	}
}

func TestShortLaneIris(t *testing.T) {
	t.Parallel()
	iris := &bfcore.IrisConfig{
		Server: []string{"python3", "-m", "http.server"},
		Ready:  "/",
		Screens: []bfcore.IrisScreen{
			{Name: "inicio", Path: "/", Width: 1440, Height: 1000, Files: []string{"web/index.html", "web/app.js"}},
		},
		NoScreen: []bfcore.IrisNoScreen{{Files: []string{"docs/*.html"}, Reason: "documentación estática"}},
	}
	on := bfcore.ProjectConfig{ShortLane: true, Iris: iris}
	off := bfcore.ProjectConfig{ShortLane: true}
	base := []string{"web/index.html", "web/app.js", "src/a.go", "docs/guia.html"}
	tests := []string{"go test ./..."}
	item := func(paths ...string) intake.WorkItem {
		return intake.WorkItem{Lane: intake.LaneFTD, ScopeSize: "bounded", DecisionsInterdependent: "false", AffectedPaths: paths}
	}

	// Aceptadas con iris: sin interfaz o eximidas por no_screen.
	for _, p := range []string{"src/a.go", "docs/guia.html", "src/"} {
		if why := shortLanePre(on, item(p), nil, "main", tests, base); why != "" {
			t.Errorf("pre %s: debería aplicar: %s", p, why)
		}
	}

	// Rechazadas con motivo.
	for name, c := range map[string]struct {
		path string
		want []string
	}{
		"cubierta por una pantalla":  {"web/app.js", []string{"IRIS: la ruta web/app.js exige la pantalla inicio"}},
		"directorio que la contiene": {"web/", []string{"IRIS: la ruta web/ exige la pantalla inicio"}},
		"patrón que la contiene":     {"web/*.js", []string{"exige la pantalla inicio"}},
		".html sin pantalla":         {"src/nueva.html", []string{"IRIS: interfaz sin pantalla declarada: src/nueva.html"}},
		"patrón sin coincidencias":   {"src/*.css", []string{"IRIS: el patrón src/*.css no coincide con ningún archivo del commit base"}},
	} {
		why := shortLanePre(on, item(c.path), nil, "main", tests, base)
		if why == "" {
			t.Errorf("pre %s (%s): debería rechazarse", name, c.path)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(why, w) {
				t.Errorf("pre %s: motivo %q sin %q", name, why, w)
			}
		}
		// Sin el bloque iris, la misma ruta no se rechaza por IRIS.
		if why := shortLanePre(off, item(c.path), nil, "main", tests, base); strings.Contains(why, "IRIS") {
			t.Errorf("pre %s sin iris: %q", name, why)
		}
	}

	// Post: se repite la comprobación con los archivos cambiados.
	diff := "diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1,2 @@\n package a\n+var X = 1\n"
	if why := shortLanePost(diff, []string{"src/a.go"}, []string{"src/"}, nil, nil, nil, on); len(why) != 0 {
		t.Errorf("post sin interfaz: debería pasar: %v", why)
	}
	for name, c := range map[string]struct {
		files, affected []string
		want            string
	}{
		"archivo cambiado cubierto":   {[]string{"web/app.js"}, []string{"web/"}, "IRIS: el cambio exige la pantalla inicio"},
		".html cambiado sin pantalla": {[]string{"src/nueva.html"}, []string{"src/"}, "IRIS: interfaz sin pantalla declarada: src/nueva.html"},
	} {
		why := shortLanePost(diff, c.files, c.affected, nil, nil, nil, on)
		if !strings.Contains(strings.Join(why, "; "), c.want) {
			t.Errorf("post %s: motivos %v sin %q", name, why, c.want)
		}
		if why := shortLanePost(diff, c.files, c.affected, nil, nil, nil, off); strings.Contains(strings.Join(why, "; "), "IRIS") {
			t.Errorf("post %s sin iris: %v", name, why)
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
