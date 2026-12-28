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

// Rutas concretas sin archivos en el commit base: solo pasa un archivo nuevo
// con extensión; una carpeta vacía o inexistente, con o sin barra, se rechaza.
func TestShortLaneIrisPathsWithoutFiles(t *testing.T) {
	t.Parallel()
	on := bfcore.ProjectConfig{ShortLane: true, Iris: &bfcore.IrisConfig{
		Server:  []string{"python3", "-m", "http.server"},
		Ready:   "/",
		Screens: []bfcore.IrisScreen{{Name: "inicio", Path: "/", Width: 1440, Height: 1000, Files: []string{"web/"}}},
	}}
	off := bfcore.ProjectConfig{ShortLane: true}
	base := []string{"web/index.html", "src/a.go"}
	tests := []string{"go test ./..."}
	item := func(paths ...string) intake.WorkItem {
		return intake.WorkItem{Lane: intake.LaneFTD, ScopeSize: "bounded", DecisionsInterdependent: "false", AffectedPaths: paths}
	}
	for _, p := range []string{"ui", "ui/", `ui\`, "src/nueva", "src/nuevo."} {
		why := shortLanePre(on, item(p), nil, "main", tests, base)
		if want := "IRIS: la ruta " + p + " no coincide con ningún archivo del commit base y no es un archivo nuevo con extensión"; !strings.Contains(why, want) {
			t.Errorf("%q: motivo %q sin %q", p, why, want)
		}
		if why := shortLanePre(off, item(p), nil, "main", tests, base); strings.Contains(why, "IRIS") {
			t.Errorf("%q sin iris: %q", p, why)
		}
	}
	for _, p := range []string{"src/nuevo.go", "lib/nueva/util.go", "src/a.go"} {
		if why := shortLanePre(on, item(p), nil, "main", tests, base); why != "" {
			t.Errorf("%q: debería aplicar: %s", p, why)
		}
	}
	// Un archivo nuevo de interfaz sigue necesitando pantalla.
	if why := shortLanePre(on, item("src/nueva.html"), nil, "main", tests, base); !strings.Contains(why, "interfaz sin pantalla declarada: src/nueva.html") {
		t.Errorf("src/nueva.html: %q", why)
	}
}

// shortLaneRun prepara un repositorio con main (HEAD) y dest, cada uno con su
// .blackfactory.json, y una tarea FTD acotada sobre web/index.html. Devuelve
// la ejecución, su registro y las ramas para las que se abrió un PR.
func shortLaneRun(t *testing.T, headCfg, destCfg, target string) (*run, *bytes.Buffer, *[]string) {
	t.Helper()
	repo, vault, work := setup(t)
	write := func(dir, name, content string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(repo, "web/index.html", "<h1>uno</h1>\n")
	write(repo, ".blackfactory.json", headCfg)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "base de main")
	git(t, repo, "checkout", "-q", "-b", "dest")
	write(repo, ".blackfactory.json", destCfg)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "base de dest")
	git(t, repo, "checkout", "-q", "main")

	wi, err := intake.New(intake.NewOptions{Dir: filepath.Join(t.TempDir(), "wi"), Title: "Titulo dos",
		Request: "Añade la línea dos a web/index.html", Source: "cli", Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(wi)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.NewReplacer(
		`authorizes_change: ""`, `authorizes_change: "yes"`,
		`scope_size: ""`, `scope_size: "bounded"`,
		`decisions_interdependent: ""`, `decisions_interdependent: "false"`,
		`affected_paths: []`, `affected_paths: ["web/index.html"]`,
		`lane: ""`, `lane: "FTD"`,
	).Replace(string(raw))
	if err := os.WriteFile(wi, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, err := intake.Load(wi); err != nil || w.Lane != intake.LaneFTD || len(w.AffectedPaths) != 1 {
		t.Fatalf("tarea de prueba: %+v %v", w, err)
	}

	agents, _ := mockFactory(t, "FTD", false)
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		write(req.WorkDir, "web/index.html", "<h1>uno</h1>\n<p>dos</p>\n")
		return "hecho", nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = target
	o.Tests = []string{"grep -q dos web/index.html"}
	var prs []string
	o.OpenPR = func(dir, branch, b, title, body string) (string, error) {
		prs = append(prs, branch)
		return "https://example.invalid/pr/1", nil
	}
	return &run{o: o, res: Result{WorkItem: wi}}, &log, &prs
}

// El carril corto decide con la configuración y los archivos del mismo commit
// de --target del que construye, no con los de HEAD.
func TestShortLaneUsesTargetConfig(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	const plain = `{"short_lane": true}` + "\n"
	const withIris = `{"short_lane": true, "iris": {"server": ["python3", "-m", "http.server"], "ready": "/", ` +
		`"screens": [{"name": "inicio", "path": "/", "files": ["web/"]}]}}` + "\n"
	const invalid = `{"short_lane": true, "iris": {"server": [], "ready": "/", "screens": []}}` + "\n"

	t.Run("HEAD sin iris y destino con iris", func(t *testing.T) {
		t.Parallel()
		r, log, prs := shortLaneRun(t, plain, withIris, "dest")
		done, err := r.shortLane(context.Background())
		if err != nil || done || len(*prs) != 0 {
			t.Fatalf("debe seguir el carril normal: done=%v err=%v prs=%v\n%s", done, err, *prs, log.String())
		}
		if !strings.Contains(log.String(), "IRIS: la ruta web/index.html exige la pantalla inicio") {
			t.Fatalf("falta el motivo de IRIS:\n%s", log.String())
		}
	})

	t.Run("HEAD con iris y destino sin iris", func(t *testing.T) {
		t.Parallel()
		r, log, prs := shortLaneRun(t, withIris, plain, "dest")
		done, err := r.shortLane(context.Background())
		if err != nil || !done || len(*prs) != 1 || r.res.Stage != StageShortPR {
			t.Fatalf("debe terminar en el carril corto: done=%v err=%v prs=%v\n%s", done, err, *prs, log.String())
		}
		// La rama sale del commit de dest: lleva su configuración, no la de HEAD.
		if out := gitT(t, r.o.Repo, "show", (*prs)[0]+":.blackfactory.json"); out != strings.TrimSpace(plain) {
			t.Fatalf("la rama no sale de dest: %q", out)
		}
	})

	t.Run("destino inexistente", func(t *testing.T) {
		t.Parallel()
		r, log, prs := shortLaneRun(t, plain, withIris, "no-existe")
		done, err := r.shortLane(context.Background())
		if err != nil || done || len(*prs) != 0 {
			t.Fatalf("no debe aplicar ni fallar: done=%v err=%v\n%s", done, err, log.String())
		}
		if !strings.Contains(log.String(), `carril corto: no aplica (no se pudo resolver la rama destino "no-existe"`) {
			t.Fatalf("falta el aviso:\n%s", log.String())
		}
	})

	t.Run("configuración no válida en el destino", func(t *testing.T) {
		t.Parallel()
		r, log, prs := shortLaneRun(t, plain, invalid, "dest")
		done, err := r.shortLane(context.Background())
		if err != nil || done || len(*prs) != 0 {
			t.Fatalf("no debe aplicar ni fallar: done=%v err=%v\n%s", done, err, log.String())
		}
		if !strings.Contains(log.String(), `carril corto: no aplica (configuración no válida en la rama destino "dest"`) {
			t.Fatalf("falta el aviso:\n%s", log.String())
		}
	})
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
