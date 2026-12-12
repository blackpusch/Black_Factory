package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
	if !strings.Contains(out.String(), "respaldo: claude:claude-opus-5-5 (anthropic)") || !strings.Contains(out.String(), "OK: los revisores no comparten familia") {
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
	autoRetro(context.Background(), cfg, vault, filepath.Join(dir, "events.jsonl"), work, true, &errOut)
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
	autoRetro(context.Background(), cfg, vault, filepath.Join(dir, "events.jsonl"), work, true, &errOut)
	if !strings.Contains(errOut.String(), "aviso: retro automática omitida") {
		t.Fatalf("esperaba aviso de retro omitida: %q", errOut.String())
	}
}
