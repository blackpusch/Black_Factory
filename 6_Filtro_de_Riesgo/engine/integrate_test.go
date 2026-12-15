package riskgate

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	builder "blackfactory/builder"
)

// cleared prepara una tarea de vía rápida (src/a.go) y devuelve tarea, repo y rama destino.
func cleared(t *testing.T) (task, repo, target string) {
	t.Helper()
	task, _ = pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteFast {
		t.Fatalf("%+v %v", r, err)
	}
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	out, _ := exec.Command("git", "-C", man.Repo, "rev-parse", "--abbrev-ref", "HEAD").Output()
	return task, man.Repo, strings.TrimSpace(string(out))
}

// commitOnTarget hace un commit en la rama destino del repo principal.
func commitOnTarget(t *testing.T, repo string, files map[string]string, remove ...string) {
	t.Helper()
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(repo, p)), 0o755)
		os.WriteFile(filepath.Join(repo, p), []byte(c), 0o644)
	}
	for _, p := range remove {
		runGit(t, repo, "rm", "-q", p)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "otra tarea en destino")
}

func head(t *testing.T, dir string) string {
	out, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(out))
}

func TestGitCCleanStatusWithAutoCRLF(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "config", "core.autocrlf", "true")
	runGit(t, repo, "config", "core.safecrlf", "warn")
	commitOnTarget(t, repo, map[string]string{"archivo.txt": "texto\n"})

	// Fuerza texto en stderr incluso si status usa el índice y omite el aviso de CRLF.
	t.Setenv("GIT_TRACE", "1")
	if out, err := gitC(repo, "status", "--porcelain"); err != nil || out != "" {
		t.Fatalf("status de un worktree limpio: %q, %v", out, err)
	}
}

func TestGitCErrorIncludesStderr(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "directorio-inexistente")
	out, err := gitC(dir, "status")
	if err == nil || !strings.Contains(err.Error(), "directorio-inexistente") || out != "" {
		t.Fatalf("el diagnóstico de git debe aparecer solo en el error: salida=%q, error=%v", out, err)
	}
}

func TestRunInCleanWorktreePreservesGitDiagnostics(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	const missing = "revision-inexistente"
	_, err := runInCleanWorktree(repo, missing, nil, nil)
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("falta el diagnóstico de Git sobre %q al crear el worktree: %v", missing, err)
	}
}

func TestAdvancePreservesGitDiagnostics(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "activa")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--no-gpg-sign", "--allow-empty", "-qm", "base")
	runGit(t, repo, "branch", "inactiva")
	old := head(t, repo)

	// La rama activa usa merge --ff-only y la otra usa update-ref.
	// Solo el diagnóstico de Git identifica la revisión que falta.
	const missing = "revision-inexistente"
	for _, target := range []string{"activa", "inactiva"} {
		if err := advance(repo, target, old, missing); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("rama %s: falta el diagnóstico de Git sobre %q: %v", target, missing, err)
		}
	}
}

func TestIntegrationMarksReusedChecks(t *testing.T) {
	t.Parallel()
	checks, _, err := builder.RunChecks(t.TempDir(), []builder.CheckResult{
		{Chunk: "uno", Command: "echo OK"},
		{Chunk: "dos", Command: "echo OK"},
	})
	if err != nil {
		t.Fatal(err)
	}
	md := renderIntegration(Integration{Checks: checks})
	if !strings.Contains(md, "- uno: `echo OK` → 0\n- dos: `echo OK` → 0 (reutilizado)\n") {
		t.Fatalf("solo la repetición debe llevar la marca:\n%s", md)
	}
}

func TestIntegrateReusesProjectCheckAcrossChunks(t *testing.T) {
	t.Parallel()
	task, _, target := cleared(t)
	// La tarea y su chunk de integración ya verifican este archivo.
	const cmd = "git ls-files --error-unmatch src/a.go"
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{cmd}, Now: now})
	if err != nil || !in.Ready || !in.ChecksPassed {
		t.Fatalf("integración: %+v, %v", in, err)
	}
	raw, err := os.ReadFile(filepath.Join(task, "gate", "integration.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report Integration
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	checks := report.Checks
	if len(checks) != 3 || checks[0].Chunk != "proyecto" || checks[1].Chunk == checks[2].Chunk {
		t.Fatalf("se esperaba el proyecto seguido de los dos chunks: %+v", checks)
	}
	for i, c := range checks {
		if c.Command != cmd || c.ExitCode != 0 || c.Reused != (i > 0) {
			t.Errorf("comprobación %d inesperada: %+v", i, c)
		}
	}
	md, err := os.ReadFile(filepath.Join(task, "gate", "integration.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(md), " (reutilizado)") != 2 {
		t.Fatalf("se esperaban dos comprobaciones reutilizadas:\n%s", md)
	}
}

func TestIntegrateCleanAndApply(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	before := head(t, repo)
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch README.md src/a.go"}, Now: now})
	if err != nil || !in.Ready || in.Applied || in.TargetAdvanced || len(in.Checks) != 3 {
		t.Fatalf("%+v %v", in, err)
	}
	if head(t, repo) != before {
		t.Fatal("sin --apply la rama destino no se mueve")
	}
	// Las pruebas del proyecto se ejecutan antes que las de los chunks: preparan
	// el entorno (dependencias) del worktree nuevo de la fusión.
	if in.Checks[0].Chunk != "proyecto" || in.Checks[1].Chunk == "proyecto" {
		t.Fatalf("la prueba del proyecto debe ir primero: %+v", in.Checks)
	}
	// Sin pruebas del proyecto no queda lista ni se aplica.
	if in, err := Integrate(task, IntegrateOptions{Target: target, Apply: true, Now: now}); err != nil || in.Ready || in.Applied || head(t, repo) != before ||
		!strings.Contains(strings.Join(in.Actions, "\n"), "falta al menos una prueba del proyecto") {
		t.Fatalf("sin --test: %+v %v", in, err)
	}
	in, err = Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err != nil || !in.Applied || head(t, repo) != in.MergeCommit {
		t.Fatalf("--apply debe avanzar la rama destino (activa y limpia): %+v %v", in, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "src", "a.go")); err != nil {
		t.Fatal("el worktree de la rama destino debe quedar sincronizado")
	}
	if in, _ := Integrate(task, IntegrateOptions{Target: target, Now: now}); !in.AlreadyMerged {
		t.Fatalf("repetir debe detectar que ya está integrada: %+v", in)
	}
}

func TestIntegrateTargetAdvancedUnrelated(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	commitOnTarget(t, repo, map[string]string{"lib/b.go": "package b\n"})
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err != nil || !in.Ready || !in.Applied || !in.TargetAdvanced || len(in.Overlap) != 0 {
		t.Fatalf("%+v %v", in, err)
	}
}

func TestIntegrateTogetherBreaksTarget(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	before := head(t, repo)
	// Otra tarea elimina README.md en destino; la prueba del proyecto lo necesita.
	commitOnTarget(t, repo, nil, "README.md")
	moved := head(t, repo)
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch README.md"}, Apply: true, Now: now})
	if err != nil || in.Ready || in.Applied || in.ChecksPassed || !strings.Contains(strings.Join(in.Actions, "\n"), "falla sobre el resultado de la fusión") {
		t.Fatalf("juntas rompen destino: %+v %v", in, err)
	}
	if h := head(t, repo); h != moved || h == before {
		t.Fatal("con comprobaciones fallidas la rama destino no se mueve")
	}
}

func TestIntegrateOverlapRequiresRereview(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	// Otra tarea añade el mismo archivo con el mismo contenido: fusión limpia,
	// pero el archivo revisado también cambia en destino.
	commitOnTarget(t, repo, map[string]string{"src/a.go": "package a\n"})
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err != nil || in.Conflict != "" || in.Ready || in.Applied || strings.Join(in.Overlap, ",") != "src/a.go" ||
		!strings.Contains(strings.Join(in.Actions, "\n"), "repite review packet") {
		t.Fatalf("contenido revisado modificado: %+v %v", in, err)
	}
}

func TestIntegrateConflict(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	before := head(t, repo)
	commitOnTarget(t, repo, map[string]string{"src/a.go": "package otro\n"})
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err != nil || in.Conflict == "" || in.Ready || in.Applied || !strings.Contains(strings.Join(in.Actions, "\n"), "conflicto") {
		t.Fatalf("conflicto: %+v %v", in, err)
	}
	// P-010: el texto del conflicto es el de git (archivos en conflicto), sin
	// el código de salida del proceso.
	if !strings.Contains(in.Conflict, "src/a.go") || strings.Contains(in.Conflict, "exit status") {
		t.Fatalf("texto del conflicto: %q", in.Conflict)
	}
	if head(t, repo) == before {
		t.Fatal("el commit de prueba en destino debe seguir ahí")
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Contains(string(out), "bf-integrate-") {
		t.Fatalf("el worktree temporal debe eliminarse:\n%s", out)
	}
}

func TestIntegrateRequiresClearedGate(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	if _, err := Check(task, []string{"riesgo visto por el agente"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Integrate(task, IntegrateOptions{Target: target, Apply: true, Now: now}); !errors.Is(err, ErrNotCleared) {
		t.Fatalf("HITL sin aprobar no se integra: %v", err)
	}
	_ = repo
}

func TestIntegrateUnknownTarget(t *testing.T) {
	t.Parallel()
	task, _, _ := cleared(t)
	if _, err := Integrate(task, IntegrateOptions{Target: "no-existe", Now: now}); err == nil || !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("rama destino inexistente: %v", err)
	}
}

// Por defecto se integra un solo commit (no los «intento N» de la tarea), con el
// título del documento; repetir detecta que ya está integrada. KeepHistory
// conserva los commits con un merge --no-ff.
func TestIntegrateSquashesByDefault(t *testing.T) {
	t.Parallel()
	gitOut := func(dir string, args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	task, repo, target := cleared(t)
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err != nil || !in.Applied {
		t.Fatalf("%+v %v", in, err)
	}
	if parents := strings.Fields(gitOut(repo, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 2 {
		t.Fatalf("un solo commit con un único padre, no un merge: %v", parents)
	}
	if msg := gitOut(repo, "log", "-1", "--format=%B"); !strings.Contains(msg, "Integrado por Black Factory") || strings.HasPrefix(msg, "Integra ") {
		t.Fatalf("el mensaje lleva el título del documento y su origen:\n%s", msg)
	}
	// El FTD queda cerrado con la evidencia de la integración.
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	doc, _ := os.ReadFile(man.Doc)
	for _, want := range []string{"status: done", `verified_head: "` + in.MergeCommit + `"`, "(integración " + in.MergeCommit[:10] + ")",
		"`git ls-files --error-unmatch src/a.go` → 0", "Integrado en " + target} {
		if !strings.Contains(string(doc), want) {
			t.Fatalf("el FTD debe cerrarse al integrar (falta %q):\n%s", want, doc)
		}
	}
	if again, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"true"}, Apply: true, Now: now}); err != nil || !again.AlreadyMerged {
		t.Fatalf("repetir debe detectar que ya está integrada (squash): %+v %v", again, err)
	}
	if doc2, _ := os.ReadFile(man.Doc); strings.Count(string(doc2), "(integración ") != 1 {
		t.Fatalf("la evidencia de integración no se duplica:\n%s", doc2)
	}

	task2, repo2, target2 := cleared(t)
	in2, err := Integrate(task2, IntegrateOptions{Target: target2, Tests: []string{"true"}, Apply: true, KeepHistory: true, Now: now})
	if err != nil || !in2.Applied {
		t.Fatalf("%+v %v", in2, err)
	}
	if parents := strings.Fields(gitOut(repo2, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
		t.Fatalf("KeepHistory: merge con dos padres: %v", parents)
	}
}

// Lo que falla se diagnostica en copias limpias del cambio y de la base:
// regresión, preexistente o intermitente. Nada de eso se integra.
func TestIntegrateDiagnosesFailuresInCleanCopies(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	task, repo, target := cleared(t)
	before := head(t, repo)
	counter := filepath.Join(t.TempDir(), "contador")
	// Intermitente de verdad: el estado está FUERA de los worktrees (falla solo la primera vez).
	flaky := "n=$(cat '" + counter + "' 2>/dev/null || echo 0); echo $((n+1)) > '" + counter + "'; [ $n -ge 1 ] || { echo '--- FAIL: TestAzar (0.01s)'; exit 1; }"
	regression := "! test -f src/a.go"                        // pasa en la base; el cambio añade src/a.go
	stateful := "test -f .marca || { touch .marca; exit 1; }" // falla la primera vez en cada copia nueva
	// Falla en ambas versiones, pero por pruebas distintas: TestA en la base, TestB con el cambio.
	aToB := "if test -f src/a.go; then echo '--- FAIL: TestB (0.02s)'; else echo '--- FAIL: TestA (0.01s)'; fi; exit 1"
	// Falla por la misma prueba en ambas (con distinta duración): preexistente.
	same := "if test -f src/a.go; then d=0.02s; else d=0.01s; fi; echo \"--- FAIL: TestViejo ($d)\"; exit 1"
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{flaky, regression, "false", stateful, aToB, same}, Apply: true, Now: now})
	if err != nil || in.Ready || in.Applied || head(t, repo) != before {
		t.Fatalf("con comprobaciones fallidas no se integra: %+v %v", in, err)
	}
	// Sin líneas de fallo no se puede atribuir: indeterminada, no «preexistente».
	want := map[string]string{flaky: DiagFlaky, regression: DiagRegression, "false": DiagUndetermined, stateful: DiagUndetermined,
		aToB: DiagRegression, same: DiagPreexisting}
	for _, c := range in.Checks {
		if w, ok := want[c.Command]; ok && c.Diagnosis != w {
			t.Errorf("`%s`: diagnóstico %q, esperaba %q", c.Command, c.Diagnosis, w)
		}
	}
	// Repetir en el MISMO directorio la habría dado por intermitente (heredando .marca):
	// en una copia limpia vuelve a fallar.
	if len(in.Checks[0].Failures) != 1 || in.Checks[0].Failures[0] != "--- FAIL: TestAzar (0.01s)" {
		t.Fatalf("se conserva la salida original del fallo: %+v", in.Checks[0])
	}
	md, _ := os.ReadFile(filepath.Join(task, "gate", "integration.md"))
	for _, w := range []string{"regresión", "preexistente", "intermitente o indeterminada", "causa indeterminada", "--- FAIL: TestAzar",
		"con el cambio fallan además: --- FAIL: TestB"} {
		if !strings.Contains(string(md), w) {
			t.Fatalf("el informe debe explicar cada diagnóstico (falta %q):\n%s", w, md)
		}
	}
	// Los worktrees de diagnóstico no quedan registrados en el repositorio.
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Contains(string(out), "bf-diagnose-") {
		t.Fatalf("worktree de diagnóstico sin limpiar:\n%s", out)
	}
}

func TestIntegrateApplyFailureIsReported(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	os.WriteFile(filepath.Join(repo, "sucio.txt"), []byte("x\n"), 0o644) // destino activo y sucio
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"git ls-files --error-unmatch src/a.go"}, Apply: true, Now: now})
	if err == nil || in.Ready || in.Applied {
		t.Fatalf("un destino sucio no se avanza y no queda como lista: %+v %v", in, err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "gate", "integration.md"))
	if !strings.Contains(string(md), "requiere acción") || !strings.Contains(string(md), "error:") {
		t.Fatalf("el informe debe reflejar el fallo:\n%s", md)
	}
}

func TestIntegrateRechecksGateBeforeAdvancing(t *testing.T) {
	t.Parallel()
	task, repo, target := cleared(t)
	before := head(t, repo)
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	// Una "prueba" que, mientras corre, cambia el worktree revisado (el filtro deja de valer).
	targetFile := filepath.Join(man.Worktree, "src", "a.go")
	sneaky := "printf '// cambio\\n' >> '" + targetFile + "'"
	if runtime.GOOS == "windows" {
		sneaky = `echo // cambio>> "` + targetFile + `"` // cmd.exe
	}
	in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{sneaky}, Apply: true, Now: now})
	if err == nil || in.Applied || head(t, repo) != before {
		t.Fatalf("un cambio durante las pruebas debe impedir el avance: %+v %v", in, err)
	}
}

// Todo commit integrado (squash por defecto o merge con KeepHistory) lleva el
// trailer Work-Item del documento, y git lo reconoce como trailer.
func TestIntegrateAddsWorkItemTrailer(t *testing.T) {
	t.Parallel()
	trailer := func(repo string) string {
		out, err := exec.Command("git", "-C", repo, "log", "-1", "--format=%(trailers:key=Work-Item,valueonly)").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	for _, keep := range []bool{false, true} {
		task, repo, target := cleared(t)
		var man builder.Manifest
		raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
		json.Unmarshal(raw, &man)
		wi, err := WorkItemOf(man.Doc)
		if err != nil {
			t.Fatal(err)
		}
		in, err := Integrate(task, IntegrateOptions{Target: target, Tests: []string{"true"}, Apply: true, KeepHistory: keep, Now: now})
		if err != nil || !in.Applied || in.WorkItem != wi {
			t.Fatalf("keep=%v: %+v %v", keep, in, err)
		}
		// git log --grep lo encuentra y el mensaje termina en el trailer.
		if out, _ := exec.Command("git", "-C", repo, "log", "-1", "--grep=^Work-Item: "+wi+"$", "--format=%H").Output(); strings.TrimSpace(string(out)) == "" {
			t.Fatalf("keep=%v: git log --grep no encuentra el trailer", keep)
		}
		if got := trailer(repo); got != wi {
			t.Fatalf("keep=%v: trailer Work-Item = %q, quiero %q\n%s", keep, got, wi, exec.Command("git", "-C", repo, "log", "-1", "--format=%B").String())
		}
	}
}

func TestWorkItemOf(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o644)
		return p
	}
	ok := map[string]string{
		"---\nid: x\nwork_item: WI-20261211-001\n---\n# T\n":     "WI-20261211-001",
		"---\r\nwork_item: \"WI-20261211-002\"\r\n---\r\n":       "WI-20261211-002",
		"---\ntype: plan\nwork_item: 'WI-abc_1'\nspec: s\n---\n": "WI-abc_1",
		"---\nwork_item: WI-1\nInyectado: x\n---\n":              "WI-1",
	}
	i := 0
	for content, want := range ok {
		i++
		if got, err := WorkItemOf(write("ok"+string(rune('a'+i))+".md", content)); err != nil || got != want {
			t.Fatalf("%q → %q %v, quiero %q", content, got, err, want)
		}
	}
	bad := []string{
		"# sin frontmatter\nwork_item: WI-1\n",
		"---\nid: x\n---\nwork_item: WI-1\n", // fuera del frontmatter
		"---\nwork_item:\n---\n",
		"---\nwork_item: WI-1 extra\n---\n",
		"---\nwork_item: WI-1\\nOtro-Trailer: x\n---\n",
		"---\nwork_item: ../../etc\n---\n",
	}
	for j, content := range bad {
		if _, err := WorkItemOf(write("bad"+string(rune('a'+j))+".md", content)); err == nil {
			t.Fatalf("debía rechazar %q", content)
		}
	}
	if _, err := WorkItemOf(filepath.Join(dir, "no-existe.md")); err == nil {
		t.Fatal("documento inexistente debía fallar")
	}
}
