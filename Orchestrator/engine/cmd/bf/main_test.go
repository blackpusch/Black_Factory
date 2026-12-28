package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"blackfactory/brain"
	orchestrator "blackfactory/orchestrator"
)

func writeStubModelsConfig(t *testing.T, dir string, brokenChefFallback bool) string {
	t.Helper()
	bin := filepath.Join(dir, "stub-cli")
	content := "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		content = "@echo off\r\nexit /b 0\r\n"
	}
	if err := os.WriteFile(bin, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	escBin := strings.ReplaceAll(bin, `\`, `\\`)

	secFallback := `[{"provider":"agy","model":"gemini-3.8-flash-high","binary":"` + escBin + `","timeout_minutes":15}]`
	if brokenChefFallback {
		// Si reviewer:security no tiene respaldo fuera de anthropic, un fallback anthropic en chef es inviable.
		secFallback = `[]`
	}

	cfg := `{
  "roles": {
    "intake":            {"provider":"claude","model":"claude-sonnet-5-5","binary":"` + escBin + `","timeout_minutes":15},
    "spec":              {"provider":"claude","model":"claude-opus-5-5","binary":"` + escBin + `","timeout_minutes":15},
    "prep":              {"provider":"claude","model":"claude-opus-5-5","binary":"` + escBin + `","timeout_minutes":15},
    "chef":              {"provider":"codex","model":"gpt-6.2-astra","binary":"` + escBin + `","timeout_minutes":25,
                          "fallbacks":[{"provider":"claude","model":"claude-opus-5-5","binary":"` + escBin + `","timeout_minutes":25}]},
    "reviewer:security": {"provider":"claude","model":"claude-opus-5-5","binary":"` + escBin + `","timeout_minutes":15,"fallbacks":` + secFallback + `},
    "reviewer:quality":  {"provider":"agy","model":"gemini-3.8-flash-high","binary":"` + escBin + `","timeout_minutes":15},
    "reviewer:ux":       {"provider":"agy","model":"gemini-3.8-flash-high","binary":"` + escBin + `","timeout_minutes":15},
    "reviewer:ui":       {"provider":"claude","model":"claude-opus-5-5","binary":"` + escBin + `","timeout_minutes":15,
                          "fallbacks":[{"provider":"agy","model":"gemini-3.8-flash-high","binary":"` + escBin + `","timeout_minutes":15}]}
  },
  "enforce_distinct_reviewer_family": true
}`
	cfgPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestCLIHelpAndUsageExitCodes(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run(context.Background(), nil, strings.NewReader(""), &out, &errOut); code != exitUsage {
		t.Fatalf("sin argumentos esperaba exitUsage (%d), obtuvo %d", exitUsage, code)
	}
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &errOut); code != exitOK || !strings.Contains(out.String(), "Subcomandos:") {
		t.Fatalf("--help esperaba exitOK y ayuda: code=%d out=%q", code, out.String())
	}
}

func TestCLICheckAndFallbackViability(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	goodCfg := writeStubModelsConfig(t, dir, false)

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"check", "--config", goodCfg, "--telemetry", filepath.Join(t.TempDir(), "events.jsonl")}, strings.NewReader(""), &out, &errOut)
	if code != exitOK {
		t.Fatalf("bf check válido falló (%d): %s", code, errOut.String())
	}
	// El binario stub no se llama como el proveedor: Name() incluye la cuenta.
	stubBase := "stub-cli"
	if runtime.GOOS == "windows" {
		stubBase += ".cmd"
	}
	if !strings.Contains(out.String(), "respaldo: claude["+stubBase+"]:claude-opus-5-5 (anthropic)") || !strings.Contains(out.String(), "OK: los revisores no comparten familia") {
		t.Fatalf("salida de bf check incompleta:\n%s", out.String())
	}

	badDir := t.TempDir()
	badCfg := writeStubModelsConfig(t, badDir, true)
	out.Reset()
	errOut.Reset()
	code = run(context.Background(), []string{"check", "--config", badCfg, "--telemetry", filepath.Join(t.TempDir(), "events.jsonl")}, strings.NewReader(""), &out, &errOut)
	if code != exitError || !strings.Contains(errOut.String(), "reviewer:security") {
		t.Fatalf("bf check debía rechazar fallback inviable del chef: code=%d err=%q", code, errOut.String())
	}
}

// writeCatalogConfig escribe un models.json cuyos primarios son claude/codex
// (con un binario stub) y cuyo respaldo de reviewer:quality es agy con un
// envoltorio falso «agy-cuenta2» que lista solo listedModel; el respaldo pide
// configuredModel.
func writeCatalogConfig(t *testing.T, dir, listedModel, configuredModel string) string {
	t.Helper()
	stub := filepath.Join(dir, "stub-cli")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(dir, "agy-cuenta2")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = models ]; then\n" +
		"  echo 'Fetching available models...'\n" +
		"  echo ''\n" +
		"  printf '" + listedModel + "\\tGemini Hydrogen High\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(agy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{
  "roles": {
    "intake":            {"provider":"claude","model":"claude-sonnet-5-5","binary":"` + stub + `","timeout_minutes":15},
    "spec":              {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15},
    "prep":              {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15},
    "chef":              {"provider":"codex","model":"gpt-6.2-astra","binary":"` + stub + `","timeout_minutes":25},
    "reviewer:security": {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15},
    "reviewer:quality":  {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15,
                          "fallbacks":[{"provider":"agy","model":"` + configuredModel + `","binary":"` + agy + `","timeout_minutes":15}]},
    "reviewer:ux":       {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15},
    "reviewer:ui":       {"provider":"claude","model":"claude-opus-5-5","binary":"` + stub + `","timeout_minutes":15}
  },
  "enforce_distinct_reviewer_family": true
}`
	cfgPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestCLICheckModelCatalogOfFallbackAccount(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("el envoltorio falso de agy es un script de sh")
	}
	const want = "agy[agy-cuenta2]:gemini-4-neon-high"
	cfg := writeCatalogConfig(t, t.TempDir(), "gemini-4-hydrogen-high", "gemini-4-neon-high")

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"check", "--config", cfg, "--telemetry", filepath.Join(t.TempDir(), "events.jsonl")}, strings.NewReader(""), &out, &errOut)
	if code != exitOK {
		t.Fatalf("bf check sin --strict debía salir con exitOK (%d), obtuvo %d: %s", exitOK, code, errOut.String())
	}
	riskLine := ""
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "["+orchestrator.AuditRisk+"] "+want+" · catalogo:") {
			riskLine = l
		}
	}
	if riskLine == "" || !strings.Contains(riskLine, "gemini-4-hydrogen-high") {
		t.Fatalf("bf check no muestra el riesgo de catálogo de %s con lo que ofrece la cuenta:\n%s", want, out.String())
	}

	out.Reset()
	errOut.Reset()
	code = run(context.Background(), []string{"check", "--strict", "--config", cfg, "--telemetry", filepath.Join(t.TempDir(), "events.jsonl")}, strings.NewReader(""), &out, &errOut)
	if code != exitError || !strings.Contains(out.String(), want) || !strings.Contains(errOut.String(), "--strict") {
		t.Fatalf("bf check --strict debía salir con exitError por el modelo fuera de catálogo: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// Con el modelo que la cuenta sí ofrece, no hay hallazgo de catálogo.
	okCfg := writeCatalogConfig(t, t.TempDir(), "gemini-4-hydrogen-high", "gemini-4-hydrogen-high")
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"check", "--config", okCfg, "--telemetry", filepath.Join(t.TempDir(), "events.jsonl")}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf check con modelo en catálogo falló (%d): %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "catalogo") {
		t.Fatalf("bf check no debía dar hallazgos de catálogo con un modelo ofrecido:\n%s", out.String())
	}
}

func TestCLIStatsAndValidationFlags(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := writeStubModelsConfig(t, dir, false)
	tel := filepath.Join(dir, "events.jsonl")
	events := `{"ts":"2026-12-09T10:00:00Z","project":"alpha","role":"chef","actor":"codex:gpt-6.2-astra","outcome":"ok","tokens_in":120,"tokens_out":30,"duration_ms":60000}` + "\n" +
		`{"ts":"2026-12-09T10:01:00Z","project":"beta","role":"intake","actor":"claude:claude-sonnet-5-5","outcome":"ok","tokens_in":40,"tokens_out":10,"cost_usd":0.05,"duration_ms":3000}` + "\n"
	if err := os.WriteFile(tel, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"stats", "--config", cfgPath, "--telemetry", tel, "--project", "alpha"}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf stats falló (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "codex:gpt-6.2-astra") || strings.Contains(out.String(), "claude:claude-sonnet-5-5") {
		t.Fatalf("bf stats --project alpha no filtró correctamente:\n%s", out.String())
	}

	// Validación de banderas de run/resume.
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--config", cfgPath}, strings.NewReader(""), &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "falta --repo") {
		t.Fatalf("run sin --repo esperaba exitUsage: code=%d err=%q", code, errOut.String())
	}

	repo := filepath.Join(dir, "repo")
	_ = os.MkdirAll(repo, 0o755)
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--config", cfgPath, "--repo", repo, "--allow-user-config", "--maturity", "invalida"}, strings.NewReader(""), &out, &errOut); code != exitUsage {
		t.Fatalf("--maturity inválida esperaba exitUsage, obtuvo %d (%s)", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--config", cfgPath, "--repo", repo, "--allow-user-config", "--format", ".go:sh -c gofmt"}, strings.NewReader(""), &out, &errOut); code != exitUsage {
		t.Fatalf("--format con shell esperaba exitUsage, obtuvo %d (%s)", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"resume", "--config", cfgPath, "--repo", repo, "--allow-user-config"}, strings.NewReader(""), &out, &errOut); code != exitUsage {
		t.Fatalf("resume sin archivo esperaba exitUsage, obtuvo %d", code)
	}
}

func TestCLIRetroLessonStatusDecision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	vault := filepath.Join(dir, "vault")
	schemas := filepath.Join(factoryRoot(), "0_Brain", "schemas")
	if err := brain.InitVault(vault, schemas); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	// Dos banderas simultáneas deben rechazarse con exitUsage.
	if code := run(context.Background(), []string{"retro", "--vault", vault, "--pin", "L-001", "--discard", "L-001"}, strings.NewReader(""), &out, &errOut); code != exitUsage {
		t.Fatalf("retro con --pin y --discard debía dar exitUsage: %d", code)
	}

	// Lección inexistente devuelve exitError limpio.
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"retro", "--vault", vault, "--pin", "L-999"}, strings.NewReader(""), &out, &errOut); code != exitError {
		t.Fatalf("retro --pin sobre lección inexistente debía dar exitError: %d (%s)", code, orchestrator.LessonsDocPath)
	}
}

func TestCLIRequestFileAndResumeFromRecord(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := writeStubModelsConfig(t, dir, false)
	repo := filepath.Join(dir, "repo")
	_ = os.MkdirAll(repo, 0o755)

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"run", "--config", cfgPath, "--repo", repo, "--request", "x", "--request-file", cfgPath}, strings.NewReader(""), &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "no ambos") {
		t.Fatalf("--request con --request-file esperaba exitUsage: code=%d err=%q", code, errOut.String())
	}
	errOut.Reset()
	if code := run(context.Background(), []string{"run", "--config", cfgPath, "--repo", repo, "--request-file", filepath.Join(dir, "no-existe.txt")}, strings.NewReader(""), &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "--request-file") {
		t.Fatalf("--request-file inexistente esperaba exitUsage: code=%d err=%q", code, errOut.String())
	}

	// bf resume sin --config ni --repo usa los de la corrida guardada.
	runs := filepath.Join(dir, "work", "runs")
	_ = os.MkdirAll(runs, 0o755)
	rec := filepath.Join(runs, "WI-20261210-001.json")
	missingCfg := filepath.Join(dir, "config-de-la-corrida.json")
	if err := os.WriteFile(rec, []byte(`{"stage":"hitl","work_item":"WI-20261210-001.md","cycles":0,"message":"","project":"demo","repo":"`+filepath.ToSlash(repo)+`","config":"`+filepath.ToSlash(missingCfg)+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	code := run(context.Background(), []string{"resume", "--telemetry", filepath.Join(dir, "events.jsonl"), rec}, strings.NewReader(""), &out, &errOut)
	if code != exitError || !strings.Contains(errOut.String(), "config-de-la-corrida.json") {
		t.Fatalf("resume debía cargar la config guardada en el record: code=%d err=%q", code, errOut.String())
	}
	// Con --config explícito se usa ese y no exige --repo (sale del record).
	errOut.Reset()
	code = run(context.Background(), []string{"resume", "--config", cfgPath, "--telemetry", filepath.Join(dir, "events.jsonl"), "--allow-user-config", rec}, strings.NewReader(""), &out, &errOut)
	if strings.Contains(errOut.String(), "falta --repo") || strings.Contains(errOut.String(), "config-de-la-corrida.json") {
		t.Fatalf("resume con --config explícito: code=%d err=%q", code, errOut.String())
	}
}

// bf stats --post-integrate con un --target-repo (con barra final) que ya sale
// del registro de workdirs no analiza el repo dos veces: cada Work-Item aparece
// una sola vez, en JSON y en la tabla. Telemetría en un directorio temporal.
func TestStatsPostIntegrateDedupsTargetRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := writeStubModelsConfig(t, dir, false)
	tel := filepath.Join(dir, "telemetry", "events.jsonl")
	if err := os.MkdirAll(filepath.Dir(tel), 0o755); err != nil {
		t.Fatal(err)
	}

	repo := filepath.Join(dir, "game")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2026-11-01T10:00:00Z", "GIT_COMMITTER_DATE=2026-11-01T10:00:00Z",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	tasks := []string{"WI-1", "WI-2"}
	for i, wi := range tasks {
		if err := os.WriteFile(filepath.Join(repo, wi+".go"), []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", "Tarea "+string(rune('A'+i)), "--trailer", "Work-Item: "+wi)
	}

	// Workdir por convención (<repo>.blackfactory) registrado en la telemetría temporal.
	wd := repo + ".blackfactory"
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	orchestrator.RegisterWorkdir(tel, wd)
	if got := orchestrator.ReposFromWorkdirs(orchestrator.RegisteredWorkdirs(tel)); len(got) != 1 {
		t.Fatalf("el registro temporal debía dar el repo destino: %v", got)
	}

	args := []string{"stats", "--post-integrate", "--config", cfgPath, "--telemetry", tel, "--target-repo", repo + string(filepath.Separator)}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), append(args, "--json"), strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf stats --post-integrate --json falló (%d): %s", code, errOut.String())
	}
	var rep orchestrator.DefectReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("salida --json inválida: %v\n%s", err, out.String())
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("errores: %v", rep.Errors)
	}
	if len(rep.Tasks) != len(tasks) {
		t.Fatalf("len(tasks)=%d, esperaba %d (repo analizado más de una vez): %+v", len(rep.Tasks), len(tasks), rep.Tasks)
	}
	count := map[string]int{}
	for _, tk := range rep.Tasks {
		count[tk.WorkItem]++
	}
	for _, wi := range tasks {
		if count[wi] != 1 {
			t.Fatalf("%s aparece %d veces en --json: %+v", wi, count[wi], rep.Tasks)
		}
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), args, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf stats --post-integrate falló (%d): %s", code, errOut.String())
	}
	for _, wi := range tasks {
		if n := strings.Count(out.String(), wi+" "); n != 1 {
			t.Fatalf("%s aparece %d veces en la tabla:\n%s", wi, n, out.String())
		}
	}
	if !strings.Contains(out.String(), "TOTAL: 2 tarea(s)") {
		t.Fatalf("TOTAL debía ser 2:\n%s", out.String())
	}
}

func TestAutoRetroIsBestEffort(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := orchestrator.LoadConfig(writeStubModelsConfig(t, dir, false))
	if err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(dir, "vault")
	work := filepath.Join(dir, "work")
	_ = os.MkdirAll(vault, 0o755)
	_ = os.MkdirAll(work, 0o755)

	// Sin tareas terminadas no hay observaciones: no se llama al agente ni se crea el documento.
	var errOut bytes.Buffer
	autoRetro(context.Background(), cfg, vault, filepath.Join(dir, "events.jsonl"), work, "", true, &errOut)
	if !strings.Contains(errOut.String(), "retro: 0 observación(es) nueva(s)") {
		t.Fatalf("retro automática sin observaciones: %q", errOut.String())
	}
	if _, err := os.Stat(filepath.Join(vault, filepath.FromSlash(orchestrator.LessonsDocPath))); !os.IsNotExist(err) {
		t.Fatalf("no debía crear el documento de lecciones: %v", err)
	}

	// Sin proveedor para retro ni intake: aviso, sin pánico ni error.
	delete(cfg.Roles, "intake")
	delete(cfg.Roles, "retro")
	errOut.Reset()
	autoRetro(context.Background(), cfg, vault, filepath.Join(dir, "events.jsonl"), work, "", true, &errOut)
	if !strings.Contains(errOut.String(), "aviso: retro automática omitida") {
		t.Fatalf("esperaba aviso de retro omitida: %q", errOut.String())
	}
}

func pendingFixture(t *testing.T) (vault, task string) {
	t.Helper()
	vault = filepath.Join(t.TempDir(), "vault")
	if err := brain.InitVault(vault, filepath.Join(factoryRoot(), "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	task = filepath.Join(t.TempDir(), "ajuste")
	if err := os.MkdirAll(filepath.Join(task, "cycle"), 0o755); err != nil {
		t.Fatal(err)
	}
	decision := `{"verdict":"APPROVE","blocking":[],"notes":[
		{"id":"F-003","severity":"P2","file":"a.go","line":8,"summary":"Validar entrada"},
		{"id":"F-007","severity":"P3","file":"b.go","line":21,"summary":"Añadir ejemplo"}
	]}`
	if err := os.WriteFile(filepath.Join(task, "cycle", "decision.json"), []byte(decision), 0o644); err != nil {
		t.Fatal(err)
	}
	return vault, task
}

func pendingCLI(t *testing.T, vault string, wantCode int, flags ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	args := append([]string{"pendientes", "--vault", vault}, flags...)
	if code := run(t.Context(), args, strings.NewReader(""), &out, &errOut); code != wantCode {
		t.Fatalf("pendientes %q: código %d, esperaba %d, salida %q, error %q", flags, code, wantCode, out.String(), errOut.String())
	}
	return out.String()
}

func TestCLIPendingDocumentation(t *testing.T) {
	t.Parallel()
	root := factoryRoot()
	guide, err := os.ReadFile(filepath.Join(root, "Orchestrator", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bf pendientes", orchestrator.PendingDocPath} {
		if !bytes.Contains(guide, []byte(want)) {
			t.Errorf("falta %q en Orchestrator/README.md", want)
		}
	}

	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut("\n"+string(readme), "\n## Medición de la factoría")
	section, _, _ := strings.Cut(rest, "\n## ")
	bullet := regexp.MustCompile(`(?m)^[ \t]*[-*] .*Pendientes.*\]\((\./)?Orchestrator/README\.md\)`)
	if !found || !bullet.MatchString(section) {
		t.Error("falta la viñeta Pendientes con enlace a Orchestrator/README.md en «Medición de la factoría» de README.md")
	}
}

func TestCLIPendingImportListClose(t *testing.T) {
	t.Parallel()
	vault, task := pendingFixture(t)
	if got := pendingCLI(t, vault, exitOK); got != "0 pendiente(s) abierto(s)\n" {
		t.Fatalf("sin documento: %q", got)
	}
	for _, n := range []string{"2", "0"} {
		got := pendingCLI(t, vault, exitOK, "--import", task, "--project", "demo")
		if !strings.Contains(got, n+" nota(s) P2/P3 añadidas") {
			t.Fatalf("esperaba %s notas nuevas: %q", n, got)
		}
	}
	got := pendingCLI(t, vault, exitOK)
	if !strings.Contains(got, "P-001 P2 demo/ajuste a.go:8 Validar entrada") ||
		!strings.Contains(got, "P-002 P3 demo/ajuste b.go:21 Añadir ejemplo") ||
		!strings.HasSuffix(got, "2 pendiente(s) abierto(s)\n") {
		t.Fatalf("listado incompleto: %q", got)
	}

	closeID := func(id string, code int) {
		t.Helper()
		pendingCLI(t, vault, code, "--close", id, "--by", "Ana", "--evidence", "Prueba verde")
	}
	closeID("P-001", exitOK)
	got = pendingCLI(t, vault, exitOK)
	if strings.Contains(got, "P-001") || !strings.Contains(got, "P-002") || !strings.HasSuffix(got, "1 pendiente(s) abierto(s)\n") {
		t.Fatalf("listado tras cerrar: %q", got)
	}
	path := filepath.Join(vault, "wiki", "bf-pendientes.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	open, rest, ok := strings.Cut(string(before), "## Cerrados")
	closed, _, _ := strings.Cut(rest, "## Datos")
	if !ok || strings.Contains(open, "P-001") || !strings.Contains(closed, "| P-001 | P2 | ajuste |") || !strings.Contains(closed, "| Ana | Prueba verde |") {
		t.Fatalf("tablas tras cerrar: %s", before)
	}
	stamp := time.Unix(1000000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"P-001", "P-999"} {
		closeID(id, exitError)
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("cambió el documento al intentar cerrar %s: %v", id, err)
		}
		if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) {
			t.Fatalf("se reescribió el documento al intentar cerrar %s: %v", id, err)
		}
	}
}

func TestCLIPendingCloseDuringRecord(t *testing.T) {
	t.Parallel()
	vault, task := pendingFixture(t)
	pendingCLI(t, vault, exitOK, "--import", task, "--project", "alfa")

	// Ambos proyectos tienen la misma carpeta de tarea y los mismos IDs de hallazgo.
	// El cierre de alfa y el alta automática de beta deben conservarse en cualquier orden.
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err := orchestrator.RecordPending(vault, "beta", task, "WI-20261213-001.md", time.Now())
		if err != nil || n != 2 {
			t.Errorf("alta de beta: %d, %v", n, err)
		}
	}()
	var out, errOut bytes.Buffer
	args := []string{"pendientes", "--vault", vault, "--close", "P-001", "--by", "Ana", "--evidence", "Verificado"}
	code := run(t.Context(), args, strings.NewReader(""), &out, &errOut)
	<-done
	if code != exitOK {
		t.Fatalf("cierre de alfa: código %d, %s", code, errOut.String())
	}
	for _, project := range []string{"alfa", "beta"} {
		got := pendingCLI(t, vault, exitOK, "--import", task, "--project", project)
		if !strings.Contains(got, "pendientes: 0 nota(s)") {
			t.Fatalf("reimportación de %s: %q", project, got)
		}
	}
	want := "P-002 P3 alfa/ajuste b.go:21 Añadir ejemplo\n" +
		"P-003 P2 beta/ajuste a.go:8 Validar entrada\n" +
		"P-004 P3 beta/ajuste b.go:21 Añadir ejemplo\n" +
		"3 pendiente(s) abierto(s)\n"
	if got := pendingCLI(t, vault, exitOK); got != want {
		t.Fatalf("pendientes tras el cierre y el alta concurrentes: %q", got)
	}
}

func TestCLIPendingUsage(t *testing.T) {
	t.Parallel()
	vault, task := pendingFixture(t)
	for _, args := range [][]string{
		{"--close", "P-001", "--evidence", "prueba"},
		{"--close", "P-001", "--by", "Ana"},
		{"--close", "P-001", "--by", " ", "--evidence", "prueba"},
		{"--close", "P-001", "--by", "Ana", "--evidence", ""},
		{"--close", "P-001", "--by", "Ana", "--evidence", "prueba", "--project", "demo"},
		{"--import", task, "--project", "demo", "--close", "P-001", "--by", "Ana", "--evidence", "prueba"},
		{"--import", task, "--project", "demo", "--by", "Ana"},
		{"--import", task, "--project", "demo", "--close="},
		{"--close", "P-001", "--by", "Ana", "--evidence", "--import"},
		{"--import", task, "--project", "--close"},
		{"--import", task}, {"--import", task, "--project", " "},
		{"--project", "demo"}, {"--by", "Ana"}, {"--evidence", "prueba"},
		{"--strict"}, {"--no-retro"}, {"P-001"},
	} {
		pendingCLI(t, vault, exitUsage, args...)
	}
	if _, err := os.Stat(filepath.Join(vault, orchestrator.PendingDocPath)); !os.IsNotExist(err) {
		t.Fatalf("un error de uso no debe crear el documento: %v", err)
	}

	pendingCLI(t, vault, exitOK, "--import="+task, "--project=demo")
	pendingCLI(t, vault, exitUsage, "--close=P-001", "--by=Ana", "--evidence", "--import")
	pendingCLI(t, vault, exitOK, "--close=P-001", "--by=Ana", "--evidence=--import verificado")
	if got := pendingCLI(t, vault, exitOK); !strings.HasSuffix(got, "1 pendiente(s) abierto(s)\n") {
		t.Fatalf("el cierre con evidencia explícita falló: %q", got)
	}
}

func TestCLIPendingAfterPipeline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stage                string
		resume, noRetro, failWrite bool
	}{
		{name: "run sin retro", stage: orchestrator.StageIntegrated, noRetro: true},
		{name: "resume sin retro", stage: orchestrator.StageIntegrated, resume: true, noRetro: true},
		{name: "resume antes de retro", stage: orchestrator.StageIntegrated, resume: true},
		{name: "fallo de escritura", stage: orchestrator.StageIntegrated, failWrite: true, noRetro: true},
		{name: "fallo de escritura antes de retro", stage: orchestrator.StageIntegrated, failWrite: true},
		{name: "lista sin integrar", stage: orchestrator.StageReady, noRetro: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault, task := pendingFixture(t)
			if tc.failWrite {
				// Impide crear la propuesta incluso si las pruebas se ejecutan con privilegios.
				dir := filepath.Join(vault, "_proposals")
				if err := os.Rename(dir, dir+".bak"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dir, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			work := t.TempDir()
			repo := filepath.Join(work, "Mi App")
			wi := filepath.Join("/", "Users", "alice", "app.blackfactory", "wi", "WI-20261213-001.md")
			result := orchestrator.Result{Stage: tc.stage, TaskDir: task, WorkItem: wi}
			var p pipeline
			project := "mi-app"
			args := []string{"run", "--repo", repo, "--vault", vault, "--workdir", work, "--request", "cambio"}
			if tc.resume {
				project = "proyecto-guardado"
				path := filepath.Join(work, "runs", "WI-20261213-001.json")
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				rec, err := json.Marshal(orchestrator.Record{Repo: repo, Project: project, Vault: vault})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, rec, 0o644); err != nil {
					t.Fatal(err)
				}
				args = []string{"resume", path}
				p.resume = func(context.Context, orchestrator.Options, string) (orchestrator.Result, error) { return result, nil }
			} else {
				p.start = func(context.Context, orchestrator.Options) (orchestrator.Result, error) { return result, nil }
			}
			args = append(args, "--config", writeStubModelsConfig(t, work, false), "--telemetry", filepath.Join(work, "events.jsonl"), "--allow-user-config")
			if tc.noRetro {
				args = append(args, "--no-retro")
			}
			var out, errOut bytes.Buffer
			code := p.run(t.Context(), args, strings.NewReader(""), &out, &errOut)
			var got orchestrator.Result
			if code != exitOK || json.Unmarshal(out.Bytes(), &got) != nil || got.Stage != tc.stage {
				t.Fatalf("cambió el resultado: código %d, salida %q, error %q", code, out.String(), errOut.String())
			}
			log := errOut.String()
			const added = "pendientes: 2 nota(s) P2/P3 añadidas a wiki/bf-pendientes.md"
			const warning = "aviso: pendientes omitidos: "
			if strings.Contains(log, warning) != tc.failWrite ||
				strings.Contains(log, added) != (tc.stage == orchestrator.StageIntegrated && !tc.failWrite) {
				t.Fatalf("mensaje de pendientes inesperado: %q", log)
			}
			message := added
			if tc.failWrite {
				message = warning
			}
			retro := strings.Index(log, "retro: ")
			if (tc.noRetro && retro >= 0) || (!tc.noRetro && retro < strings.Index(log, message)) {
				t.Fatalf("orden de la retro: %q", log)
			}
			rows, err := orchestrator.ListOpenPending(vault)
			if err != nil {
				t.Fatal(err)
			}
			if tc.failWrite || tc.stage == orchestrator.StageReady {
				if rows != nil {
					t.Fatalf("no debía crear pendientes: %+v", rows)
				}
			} else if len(rows) != 2 || rows[0].WorkItem != filepath.Base(wi) || rows[0].Key != project+"/ajuste/F-003" {
				t.Fatalf("pendientes de la corrida: %+v", rows)
			}
		})
	}
}

func TestCLICheckPending(t *testing.T) {
	t.Parallel()
	vault, task := pendingFixture(t)
	dir := t.TempDir()
	args := []string{"check", "--vault", vault, "--config", writeStubModelsConfig(t, dir, false), "--telemetry", filepath.Join(dir, "events.jsonl")}
	check := func(want string, extra ...string) (int, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run(t.Context(), append(args, extra...), strings.NewReader(""), &out, &errOut)
		if !strings.Contains(out.String(), "\n"+want) || (len(extra) == 0 && code != exitOK) {
			t.Fatalf("check %v: falta %q o código incorrecto (%d): %s %s", extra, want, code, out.String(), errOut.String())
		}
		return code, errOut.String()
	}
	check("pendientes: 0 abierto(s)\n")
	pendingCLI(t, vault, exitOK, "--import", task, "--project", "demo")
	check("pendientes: 2 abierto(s) (wiki/bf-pendientes.md)\n")
	pendingCLI(t, vault, exitOK, "--close", "P-001", "--by", "Ana", "--evidence", "prueba")
	check("pendientes: 1 abierto(s) (wiki/bf-pendientes.md)\n")
	pendingCLI(t, vault, exitOK, "--close", "P-002", "--by", "Ana", "--evidence", "ejemplo")
	code, msg := check("pendientes: 0 abierto(s) (wiki/bf-pendientes.md)\n", "--strict")
	if err := os.WriteFile(filepath.Join(vault, orchestrator.PendingDocPath), []byte("sin datos"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("[aviso] pendientes: ")
	if got, stderr := check("[aviso] pendientes: ", "--strict"); got != code || stderr != msg {
		t.Fatalf("el aviso alteró --strict: antes (%d, %q), después (%d, %q)", code, msg, got, stderr)
	}
}

// La retro usa su cadena completa solo si el repositorio permite proveedores
// gratuitos; si no, los quita, y sin ningún agente de pago falla.
func TestRetroAgentForFreeProviders(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	cfg := orchestrator.Config{Roles: map[string]orchestrator.RoleConfig{
		"intake": {Provider: "claude", Binary: "/bin/claude"},
		"retro": {Provider: "opencode", Binary: "/bin/opencode", Fallbacks: []orchestrator.RoleConfig{
			{Provider: "grok", Binary: "/bin/grok"}, {Provider: "claude", Binary: "/bin/claude"}}},
	}}
	a, err := retroAgentFor(cfg, repo, nil)
	if err != nil || a.Name() != "claude[claude]" && a.Name() != "claude" {
		t.Fatalf("sin permiso solo queda claude: %v %v", a, err)
	}
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"free_providers": true}`), 0o644)
	run("add", "-A")
	run("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "permite")
	a, err = retroAgentFor(cfg, repo, nil)
	if c, ok := a.(orchestrator.ChainAgent); err != nil || !ok || len(c.Agents) != 3 {
		t.Fatalf("con permiso, cadena completa: %#v %v", a, err)
	}
	cfg.Roles["retro"] = orchestrator.RoleConfig{Provider: "opencode", Binary: "/bin/opencode"}
	if _, err := retroAgentFor(cfg, "", nil); err == nil || !strings.Contains(err.Error(), "free_providers") {
		t.Fatalf("solo gratuitos y sin repo: %v", err)
	}
}

// bf check --request-file solo comprueba el pedido: no lee models.json ni
// llama a agentes, y sale con 1 si el triaje o G4 lo rechazarían.
func TestCheckRequestFile(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "server", "match"), 0o755); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "ok.txt")
	bad := filepath.Join(dir, "mal.txt")
	if err := os.WriteFile(good, []byte("Crea server/store/progress.go.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("Crea server/store/.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noCfg := filepath.Join(dir, "no-existe.json")
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"check", "--request-file", good, "--repo", repo, "--config", noCfg}, strings.NewReader(""), &out, &errOut); code != exitOK || !strings.Contains(out.String(), "resultado: OK") {
		t.Fatalf("ok: %d\n%s%s", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := run(context.Background(), []string{"check", "--request-file", bad, "--repo", repo, "--config", noCfg, "--json"}, strings.NewReader(""), &out, &errOut); code != exitError || !strings.Contains(out.String(), `"path_issues"`) {
		t.Fatalf("mal: %d\n%s%s", code, out.String(), errOut.String())
	}
}

// bancoStubConfig escribe el models.json del binario stub y hace que el stub
// deje una marca si alguien lo ejecuta.
func bancoStubConfig(t *testing.T) (cfg, marker string) {
	t.Helper()
	dir := t.TempDir()
	cfg = writeStubModelsConfig(t, dir, false)
	marker = filepath.Join(dir, "stub-llamado")
	bin := filepath.Join(dir, "stub-cli")
	content := "#!/bin/sh\necho x > '" + marker + "'\nexit 0\n"
	if runtime.GOOS == "windows" {
		bin += ".cmd"
		content = "@echo off\r\necho x > \"" + marker + "\"\r\nexit /b 0\r\n"
	}
	if err := os.WriteFile(bin, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return cfg, marker
}

func bancoSinLlamadas(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("bf banco invocó el binario stub (marca %s: %v)", marker, err)
	}
}

// bancoCasoDe devuelve un caso del banco en Go para el rol (y, si only, solo de ese rol).
func bancoCasoDe(t *testing.T, role string, only bool) string {
	t.Helper()
	for _, c := range orchestrator.BancoCasosLista() {
		if c.Lenguaje == "go" && containsStr(c.Roles, role) && (!only || len(c.Roles) == 1) {
			return c.Nombre
		}
	}
	t.Fatalf("no hay caso en Go para %s", role)
	return ""
}

// bf banco --list muestra los casos y sale con 0 sin llamar a ningún agente.
func TestCLIBancoList(t *testing.T) {
	t.Parallel()
	cfg, marker := bancoStubConfig(t)
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"banco", "--list", "--config", cfg, "--telemetry", tel}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf banco --list = %d: %s", code, errOut.String())
	}
	casos := orchestrator.BancoCasosLista()
	for _, c := range casos {
		if !strings.Contains(out.String(), c.Nombre) {
			t.Fatalf("--list no muestra %s:\n%s", c.Nombre, out.String())
		}
	}
	if !strings.Contains(out.String(), fmt.Sprintf("%d caso(s)", len(casos))) {
		t.Fatalf("--list sin total:\n%s", out.String())
	}

	// Con --role, solo los casos de ese rol.
	out.Reset()
	if code := run(context.Background(), []string{"banco", "--list", "--role", "security", "--config", cfg, "--telemetry", tel}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf banco --list --role security = %d: %s", code, errOut.String())
	}
	soloQuality := bancoCasoDe(t, "quality", true)
	if strings.Contains(out.String(), soloQuality+" ") || !strings.Contains(out.String(), bancoCasoDe(t, "security", false)) {
		t.Fatalf("--list --role security mal filtrado:\n%s", out.String())
	}
	bancoSinLlamadas(t, marker)
	if _, err := os.Stat(tel); !os.IsNotExist(err) {
		t.Fatalf("--list no debía registrar telemetría: %v", err)
	}
}

// Los usos incorrectos de bf banco salen con 2 sin llamar a ningún agente ni
// crear la carpeta de resultados.
func TestCLIBancoUsoIncorrecto(t *testing.T) {
	t.Parallel()
	cfg, marker := bancoStubConfig(t)
	tmp := t.TempDir()
	tel := filepath.Join(tmp, "events.jsonl")
	o := filepath.Join(tmp, "resultados")
	soloQuality := bancoCasoDe(t, "quality", true)
	cases := map[string][]string{
		"rol ux":              {"--role", "ux", "--out", o},
		"rol ui":              {"--role", "ui", "--out", o},
		"sin rol":             {"--out", o},
		"repeat 0":            {"--role", "security", "--repeat", "0", "--out", o},
		"repeat 6":            {"--role", "security", "--repeat", "6", "--out", o},
		"candidato fuera":     {"--role", "security", "--candidate", "2", "--out", o}, // la cadena tiene 2 agentes
		"candidato negativo":  {"--role", "security", "--candidate", "-1", "--out", o},
		"caso desconocido":    {"--role", "security", "--case", "no-existe", "--out", o},
		"caso de otro rol":    {"--role", "security", "--case", soloQuality, "--out", o},
		"sin workdir ni out":  {"--role", "security"},
		"argumento suelto":    {"--role", "security", "--out", o, "sobra"},
		"bandera desconocida": {"--role", "security", "--out", o, "--nada"},
		"continue con case":   {"--continue", o, "--case", soloQuality},
		"continue con repeat": {"--continue", o, "--repeat", "2"},
		"list con continue":   {"--list", "--continue", o},
		"list con rol ux":     {"--list", "--role", "ux"},
	}
	for name, args := range cases {
		var out, errOut bytes.Buffer
		full := append([]string{"banco", "--config", cfg, "--telemetry", tel, "--allow-user-config"}, args...)
		if code := run(context.Background(), full, strings.NewReader(""), &out, &errOut); code != exitUsage {
			t.Errorf("%s: bf %v = %d, quería %d\n%s", name, full, code, exitUsage, errOut.String())
		}
	}
	bancoSinLlamadas(t, marker)
	if _, err := os.Stat(o); !os.IsNotExist(err) {
		t.Fatalf("un uso incorrecto creó la carpeta de resultados: %v", err)
	}
}

// Una ejecución simulada anuncia cuántas llamadas hará, usa por defecto
// <workdir>/banco-revisores/, y su consumo aparece en bf stats bajo
// banco:security, separado de reviewer:security. --continue de una ejecución
// completa no llama a nadie.
func TestCLIBancoSimuladoYStats(t *testing.T) {
	t.Parallel()
	cfg, marker := bancoStubConfig(t)
	tmp := t.TempDir()
	tel := filepath.Join(tmp, "events.jsonl")
	prev := `{"ts":"2026-12-20T10:00:00Z","project":"alpha","role":"reviewer:security","actor":"claude:claude-opus-5-5","outcome":"ok","tokens_in":100,"tokens_out":20,"duration_ms":1000}` + "\n"
	if err := os.WriteFile(tel, []byte(prev), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var badRole atomic.Value
	mock := orchestrator.MockAgent{ID: "banco-cli", Fn: func(req orchestrator.AgentRequest) (string, error) {
		calls.Add(1)
		if req.Role != "banco:security" {
			badRole.Store(req.Role)
		}
		return "[✅ LGTM]", nil
	}}
	var chainRoles []string
	p := pipeline{bancoChain: func(_ orchestrator.Config, role string) ([]orchestrator.Agent, error) {
		chainRoles = append(chainRoles, role)
		return []orchestrator.Agent{mock}, nil
	}}
	caso := bancoCasoDe(t, "security", false)
	work := filepath.Join(tmp, "work")

	var out, errOut bytes.Buffer
	args := []string{"banco", "--role", "security", "--case", caso, "--repeat", "2", "--workdir", work,
		"--config", cfg, "--telemetry", tel, "--allow-user-config"}
	if code := p.run(context.Background(), args, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf banco simulado = %d:\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "2 llamada(s) previstas") {
		t.Fatalf("no anuncia las llamadas previstas:\n%s", errOut.String())
	}
	if calls.Load() != 2 {
		t.Fatalf("llamadas al agente = %d, quería 2", calls.Load())
	}
	if r := badRole.Load(); r != nil {
		t.Fatalf("llamada con role %v", r)
	}
	if len(chainRoles) != 1 || chainRoles[0] != "security" {
		t.Fatalf("cadena pedida para %v", chainRoles)
	}
	dirs, err := filepath.Glob(filepath.Join(work, "banco-revisores", "*", "resultado.json"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("resultado.json en <workdir>/banco-revisores: %v %v", dirs, err)
	}
	carpeta := filepath.Dir(dirs[0])
	res, err := orchestrator.BancoLeer(carpeta)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Completo || len(res.Ejecuciones) != 2 || res.Rol != "security" || res.Candidato != 0 {
		t.Fatalf("resultado: completo=%v ejecuciones=%d rol=%s candidato=%d", res.Completo, len(res.Ejecuciones), res.Rol, res.Candidato)
	}
	if !strings.Contains(out.String(), caso) {
		t.Fatalf("la salida no muestra el resumen:\n%s", out.String())
	}

	// Continuar una ejecución completa no llama al agente.
	out.Reset()
	errOut.Reset()
	if code := p.run(context.Background(), []string{"banco", "--continue", carpeta, "--config", cfg, "--telemetry", tel, "--allow-user-config"},
		strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf banco --continue = %d:\n%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "0 llamada(s) previstas") || calls.Load() != 2 {
		t.Fatalf("--continue de una ejecución completa: llamadas %d\n%s", calls.Load(), errOut.String())
	}
	bancoSinLlamadas(t, marker)

	// bf stats: banco:security con sus 2 llamadas, aparte de reviewer:security.
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"stats", "--config", cfg, "--telemetry", tel}, strings.NewReader(""), &out, &errOut); code != exitOK {
		t.Fatalf("bf stats = %d: %s", code, errOut.String())
	}
	rows := map[string]string{}
	for _, l := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(l); len(f) > 1 {
			rows[f[0]] = f[1]
		}
	}
	if rows["banco:security"] != "2" || rows["reviewer:security"] != "1" {
		t.Fatalf("bf stats no separa banco:security (2) de reviewer:security (1):\n%s", out.String())
	}
}
