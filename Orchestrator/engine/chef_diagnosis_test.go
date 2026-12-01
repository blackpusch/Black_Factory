package orchestrator

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	builder "blackfactory/builder"
	ring "gengiswap/ring"
)

// chefRepo crea un worktree con un commit de intento (base → entrega).
func chefRepo(t *testing.T) (dir, base, commit string) {
	t.Helper()
	dir = t.TempDir()
	g := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q", "-b", "main")
	g("config", "user.email", "t@t")
	g("config", "user.name", "t")
	g("config", "commit.gpgsign", "false")
	os.WriteFile(filepath.Join(dir, "docs.md"), []byte("# Arquitectura\n\nLa marca se escribe antes.\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "base")
	base = g("rev-parse", "HEAD")
	os.WriteFile(filepath.Join(dir, "docs.md"), []byte("# Arquitectura\n\nLa marca se escribe tras el COMMIT.\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "docs_test.ts"), []byte("expect(leer('docs.md')).toMatch(/tras el COMMIT/)\n"), 0o644)
	g("add", "-A")
	g("commit", "-qm", "intento 1")
	return dir, base, g("rev-parse", "HEAD")
}

func failedChunk(base, commit string) ring.Chunk {
	return ring.Chunk{ID: "02_docs", Attempts: []ring.Attempt{{
		N: 1, QADone: true, QAPassed: false, BaseRef: base, CommitRef: commit,
		QANotes:         "la suite completa falla",
		ScopeViolations: []string{"package.json"},
		Evidence: []ring.Evidence{
			{Command: "! grep -rnF 'Se libera la marca' docs", ExitCode: 0},
			{Command: "cd apps/api && npx vitest run", ExitCode: 1, Failures: []string{"FAIL  test/docs.test.ts > documenta la marca", "AssertionError: expected undefined to match /Tras el `COMMIT`/"}},
		},
	}}}
}

func TestChefDiagnosisOfFailedAttempt(t *testing.T) {
	t.Parallel()
	dir, base, commit := chefRepo(t)
	d := chefDiagnosis(dir, failedChunk(base, commit))
	for _, w := range []string{
		"Diagnóstico del intento 1",
		"Falló `cd apps/api && npx vitest run` (código de salida 1)",
		"FAIL  test/docs.test.ts > documenta la marca",
		"Tocó archivos fuera del alcance: package.json",
		"Notas del QA: la suite completa falla",
		"docs_test.ts", // resumen del diff
		"+La marca se escribe tras el COMMIT.",
	} {
		if !strings.Contains(d, w) {
			t.Errorf("falta %q en el diagnóstico:\n%s", w, d)
		}
	}
	if strings.Contains(d, "Se libera la marca") {
		t.Errorf("las comprobaciones que pasaron no se repiten:\n%s", d)
	}
}

func TestChefDiagnosisOnlyAfterAFailure(t *testing.T) {
	t.Parallel()
	if d := chefDiagnosis(t.TempDir(), ring.Chunk{ID: "01"}); d != "" {
		t.Fatalf("primer intento: sin diagnóstico, got %q", d)
	}
	ok := ring.Chunk{ID: "01", Attempts: []ring.Attempt{{N: 1, QADone: true, QAPassed: true}}}
	if d := chefDiagnosis(t.TempDir(), ok); d != "" {
		t.Fatalf("último intento aprobado: sin diagnóstico, got %q", d)
	}
	// Sin líneas de fallo reconocibles, va el final de la salida.
	tail := ring.Chunk{ID: "01", Attempts: []ring.Attempt{{N: 2, QADone: true, Evidence: []ring.Evidence{{Command: "make test", ExitCode: 2, Output: "compilando…\nerror raro del enlazador"}}}}}
	if d := chefDiagnosis(t.TempDir(), tail); !strings.Contains(d, "error raro del enlazador") {
		t.Fatalf("debe incluir el final de la salida: %q", d)
	}
}

// El prompt del Chef lleva el diagnóstico y la telemetría registra chunk e intento.
func TestChefPromptCarriesDiagnosisAndTelemetry(t *testing.T) {
	t.Parallel()
	dir, base, commit := chefRepo(t)
	taskDir := t.TempDir()
	os.MkdirAll(filepath.Join(taskDir, "chunks"), 0o755)
	os.WriteFile(filepath.Join(taskDir, "chunks", "02_docs.md"), []byte("# chunk"), 0o644)
	doc := filepath.Join(t.TempDir(), "ftd.md")
	os.WriteFile(doc, []byte("# FTD"), 0o644)
	var prompt string
	chef := MockAgent{ID: "chef", Fn: func(req AgentRequest) (string, error) { prompt = req.Prompt; return "", nil }}
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	r := &run{o: Options{Agents: map[string]Agent{"chef": chef}, Telemetry: tel, Log: io.Discard, Now: time.Now, Project: "demo"},
		res: Result{TaskDir: taskDir, Doc: doc}}
	if err := r.chef(t.Context(), builder.Manifest{Worktree: dir}, failedChunk(base, commit)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "Diagnóstico del intento 1") || !strings.Contains(prompt, "FAIL  test/docs.test.ts") {
		t.Fatalf("el prompt del Chef debe llevar el diagnóstico:\n%s", prompt)
	}
	ev, _ := os.ReadFile(tel)
	for _, w := range []string{`"chunk":"02_docs"`, `"attempt":2`, `"with_diagnosis":true`, `"role":"chef"`} {
		if !strings.Contains(string(ev), w) {
			t.Fatalf("la telemetría del Chef debe registrar %s:\n%s", w, ev)
		}
	}
}

const sampleFTD = "---\nid: ftd-x\n---\n# Deduplicación\n\n## Intent\n\nPOR-QUÉ-DEL-CAMBIO\n\n## Scope\n\nALCANCE-AUTORIZADO\n\n## Checklist\n\n- [ ] tarea A\n\n## Evidence\n\nEVIDENCIA-ACUMULADA-ENORME\n\n## Next\n\nSIGUIENTE\n"

// En un reintento el prompt conserva el porqué y el alcance, el chunk y el
// último feedback, pero no la evidencia acumulada ni el historial completo; la
// telemetría registra su tamaño para medir el ahorro.
func TestChefRetryPromptIsTrimmed(t *testing.T) {
	t.Parallel()
	dir, base, commit := chefRepo(t)
	taskDir := t.TempDir()
	os.MkdirAll(filepath.Join(taskDir, "chunks"), 0o755)
	os.WriteFile(filepath.Join(taskDir, "chunks", "02_docs.md"), []byte("# chunk CRITERIO-DE-ACEPTACION"), 0o644)
	os.WriteFile(filepath.Join(taskDir, "index.md"), []byte("Puede modificar: docs/"), 0o644)
	doc := filepath.Join(t.TempDir(), "ftd.md")
	os.WriteFile(doc, []byte(sampleFTD), 0o644)
	var prompts []string
	chef := MockAgent{ID: "chef", Fn: func(req AgentRequest) (string, error) { prompts = append(prompts, req.Prompt); return "", nil }}
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	r := &run{o: Options{Agents: map[string]Agent{"chef": chef}, Telemetry: tel, Log: io.Discard, Now: time.Now, Project: "demo"},
		res: Result{TaskDir: taskDir, Doc: doc}}
	man := builder.Manifest{Worktree: dir}

	// Primer intento: documento entero.
	if err := r.chef(t.Context(), man, ring.Chunk{ID: "02_docs"}); err != nil {
		t.Fatal(err)
	}
	// Tercer intento, con dos feedbacks acumulados.
	retry := failedChunk(base, commit)
	retry.Feedback = []string{"FEEDBACK-ANTIGUO", "FEEDBACK-RECIENTE"}
	if err := r.chef(t.Context(), man, retry); err != nil {
		t.Fatal(err)
	}
	first, again := prompts[0], prompts[1]
	if !strings.Contains(first, "EVIDENCIA-ACUMULADA-ENORME") {
		t.Fatal("el primer intento lleva el documento entero")
	}
	for _, w := range []string{"POR-QUÉ-DEL-CAMBIO", "ALCANCE-AUTORIZADO", "CRITERIO-DE-ACEPTACION", "Puede modificar: docs/", "FEEDBACK-RECIENTE", "antes fallaron 1 intento", "Diagnóstico del intento 1"} {
		if !strings.Contains(again, w) {
			t.Errorf("el reintento debe conservar %q", w)
		}
	}
	for _, w := range []string{"EVIDENCIA-ACUMULADA-ENORME", "SIGUIENTE", "FEEDBACK-ANTIGUO"} {
		if strings.Contains(again, w) {
			t.Errorf("el reintento no repite %q", w)
		}
	}
	if ev, _ := os.ReadFile(tel); strings.Count(string(ev), `"prompt_bytes":`) != 2 {
		t.Fatalf("cada llamada registra el tamaño de su prompt:\n%s", ev)
	}
}

func TestDocSectionsFallsBackToWholeDoc(t *testing.T) {
	t.Parallel()
	plan := "# Plan\n\n## Tareas\n\n- [ ] a\n"
	if got := docSections(plan, "## Intent", "## Scope"); got != plan {
		t.Fatalf("sin esas secciones, el documento entero: %q", got)
	}
	if got := docSections(sampleFTD, "## Intent", "## Scope"); !strings.HasPrefix(got, "# Deduplicación") || strings.Contains(got, "## Evidence") {
		t.Fatalf("título, Intent y Scope: %q", got)
	}
}
