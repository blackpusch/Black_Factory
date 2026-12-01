package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	brain "blackfactory/brain"
	specwriter "blackfactory/specwriter"
)

var fixedNow = time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setFM(t *testing.T, path string, kv map[string]string) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	s := string(raw)
	for k, v := range kv {
		re := regexp.MustCompile(`(?m)^` + k + `:.*$`)
		s = re.ReplaceAllString(s, k+": "+v)
	}
	os.WriteFile(path, []byte(s), 0o644)
}

func replaceSection(path, heading, content string) {
	raw, _ := os.ReadFile(path)
	s := string(raw)
	i := strings.Index(s, heading+"\n")
	if i < 0 {
		return
	}
	end := len(s)
	if j := strings.Index(s[i+len(heading):], "\n## "); j >= 0 {
		end = i + len(heading) + j + 1
	}
	os.WriteFile(path, []byte(s[:i]+heading+"\n\n"+content+"\n\n"+s[end:]), 0o644)
}

var reChunkID = regexp.MustCompile(`Implementa el chunk (\S+) en tu`)

// mockFactory devuelve agentes simulados que hacen lo que haría cada rol.
// reworkFirst: el revisor de calidad pide una corrección en la primera ronda.
func mockFactory(t *testing.T, lane string, reworkFirst bool) (map[string]Agent, *int32) {
	var rounds int32
	same := func(id string, fn func(AgentRequest) (string, error)) Agent {
		return MockAgent{ID: id, Fam: "familia-a", Fn: fn}
	}
	other := func(id string, fn func(AgentRequest) (string, error)) Agent {
		return MockAgent{ID: id, Fam: "familia-b", Fn: fn}
	}
	agents := map[string]Agent{
		"intake": same("intake", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("intake debe ser de solo lectura")
			}
			auth := "yes"
			if lane == "CONSULTA" {
				auth = "no"
			}
			return `Aquí va: {"authorizes_change":"` + auth + `","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":[]}`, nil
		}),
		"spec": same("spec", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("spec debe ser de solo lectura")
			}
			return `{"intent":"Añadir la segunda línea al archivo.","scope":"Dentro: src/a.txt. Fuera: lo demás.","checklist":[{"task":"Añadir la línea dos","check":"el archivo contiene dos"}],"next":"Construir."}`, nil
		}),
		"prep": same("prep", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("prep debe ser de solo lectura")
			}
			ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
			var parts []string
			for _, m := range ids {
				if strings.Contains(m[1], "integracion") {
					parts = append(parts, `"`+m[1]+`":{"verify":["test -f src/a.txt"],"failure_proof":"sin el archivo, test sale con 1"}`)
				} else {
					parts = append(parts, `"`+m[1]+`":{"verify":["grep -q dos src/a.txt"],"red":["grep -q dos src/a.txt"],"failure_proof":"sin la línea, grep sale con 1"}`)
				}
			}
			return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
		}),
		"chef": same("chef", func(req AgentRequest) (string, error) {
			if !req.Edit || len(req.AddDirs) > 0 {
				t.Error("el chef edita solo su worktree, sin directorios adicionales")
			}
			m := reChunkID.FindStringSubmatch(req.Prompt)
			if m == nil {
				return "", nil
			}
			switch {
			case strings.HasPrefix(m[1], "01_"):
				os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\n"), 0o644)
			case strings.Contains(m[1], "_rework_"):
				os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\ntres\n"), 0o644)
			}
			return "hecho", nil
		}),
		"reviewer:quality": other("quality", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("un revisor debe ser de solo lectura")
			}
			n := atomic.AddInt32(&rounds, 1)
			if reworkFirst && n == 1 {
				return "- [P1] src/a.txt:2 — falta la línea tres — el consumidor espera tres líneas", nil
			}
			return "[✅ LGTM]", nil
		}),
	}
	for _, r := range []string{"reviewer:security", "reviewer:ux", "reviewer:ui"} {
		agents[r] = other(r, func(AgentRequest) (string, error) { return "[✅ LGTM]", nil })
	}
	return agents, &rounds
}

func setup(t *testing.T) (repo, vault, work string) {
	t.Helper()
	base := t.TempDir()
	repo = filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("uno\n"), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")
	vault = filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	return repo, vault, filepath.Join(base, "bf")
}

func opts(repo, vault, work string, agents map[string]Agent, log *bytes.Buffer) Options {
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	return Options{FactoryRoot: root, Request: "Añade la línea dos a src/a.txt", Title: "Linea dos", Repo: repo, Vault: vault, Project: "demo",
		WorkDir: work, Telemetry: filepath.Join(work, "events.jsonl"), Target: "main", Tests: []string{"test -f src/a.txt"}, AutoDecide: true, Agents: agents, EnforceDistinct: true,
		Now: func() time.Time { return fixedNow }, Log: log}
}

// E2E 1→6 con un REWORK real: el panel pide una corrección, entra al anillo
// como chunk propio, el segundo panel aprueba y se integra en main.
func TestRunEndToEndWithRework(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, rounds := mockFactory(t, "FTD", true)
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if res.Stage != StageIntegrated || res.Cycles != 2 || *rounds != 2 {
		t.Fatalf("resultado: %+v (rondas %d)\n%s", res, *rounds, log.String())
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "src", "a.txt")); string(got) != "uno\ndos\ntres\n" {
		t.Fatalf("main debe tener la corrección integrada: %q", got)
	}
	ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
	if !strings.Contains(string(ev), `"project":"demo"`) {
		t.Fatalf("cada evento lleva su proyecto:\n%s", ev)
	}
	for _, w := range []string{`"stage":"1_Intake"`, `"stage":"5_Cycle_Approver"`, `"outcome":"REWORK"`, `"outcome":"APPROVE"`, `"stage":"6_Filtro_de_Riesgo"`} {
		if !strings.Contains(string(ev), w) {
			t.Fatalf("falta %s en events.jsonl:\n%s", w, ev)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "runs", filepath.Base(strings.TrimSuffix(res.WorkItem, ".md"))+".json")); err != nil {
		t.Fatal("debe quedar el registro de la ejecución")
	}
}

func TestRunStopsOnConsulta(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "CONSULTA", false)
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageConsulta {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRunRequiresAPersonWithoutAutoDecide(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.AutoDecide = false
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "requiere una persona") {
		t.Fatalf("sin --auto-decide ni persona debe detenerse: %v", err)
	}
}

func TestReviewerMustBeAnotherFamily(t *testing.T) {
	t.Parallel()
	agents, _ := mockFactory(t, "FTD", false)
	agents["reviewer:security"] = MockAgent{ID: "x", Fam: "familia-a"}
	if err := CheckDistinctFamilies(agents); err == nil || !strings.Contains(err.Error(), "reviewer:security") {
		t.Fatalf("un revisor de la familia del constructor debe rechazarse: %v", err)
	}
}

func TestCLIAgentCommands(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		a    CLIAgent
		edit bool
		want string
	}{
		{CLIAgent{Provider: "claude", Model: "opus"}, true, "--permission-mode acceptEdits --allowedTools Read,Edit,Write,Grep,Glob --disallowedTools Bash"},
		{CLIAgent{Provider: "claude"}, false, "--setting-sources user --no-session-persistence --allowedTools Read,Grep,Glob --disallowedTools Bash,Edit,Write"},
		{CLIAgent{Provider: "codex"}, true, "exec --json --skip-git-repo-check --sandbox workspace-write -C /w"},
		{CLIAgent{Provider: "codex"}, false, "--sandbox read-only"},
		{CLIAgent{Provider: "codex"}, false, "--ignore-user-config -"},
		{CLIAgent{Provider: "claude"}, false, `--strict-mcp-config --settings {"disableAllHooks":true} --disable-slash-commands`},
		{CLIAgent{Provider: "agy", Model: "gemini-pro"}, false, "-p hola --output-format json --settings {\"permissions\":{\"allow\":[]}} --add-dir /x --model gemini-pro"},
		{CLIAgent{Provider: "agy"}, true, "--mode accept-edits"},
		{CLIAgent{Provider: "agy"}, false, `--settings {"permissions":{"allow":[]}}`},
	} {
		req := AgentRequest{WorkDir: "/w", Prompt: "hola", Edit: c.edit}
		if !c.edit {
			req.AddDirs = []string{"/x"}
		}
		cmd, _, err := c.a.command(ctx, req)
		if err != nil || !strings.Contains(strings.Join(cmd.Args, " "), c.want) {
			t.Fatalf("%s: %v %v", c.a.Provider, cmd.Args, err)
		}
	}
	if _, _, err := (CLIAgent{Provider: "otro"}).command(ctx, AgentRequest{}); err == nil {
		t.Fatal("proveedor desconocido")
	}
}

func TestEditRoleRejectsExtraDirs(t *testing.T) {
	t.Parallel()
	if _, _, err := (CLIAgent{Provider: "codex"}).command(context.Background(), AgentRequest{Role: "chef", WorkDir: "/w", Edit: true, AddDirs: []string{"/tarea"}}); err == nil {
		t.Fatal("un rol de edición con directorios adicionales podría escribir en ellos")
	}
}

func TestApplyHelpersSanitize(t *testing.T) {
	t.Parallel()
	if inline("# Encabezado\n- [x] hecho") != "Encabezado - [ ] hecho" {
		t.Fatalf("%q", inline("# Encabezado\n- [x] hecho"))
	}
	if _, err := cmdValue("echo `id`"); err == nil {
		t.Fatal("un comando con acentos graves no es válido")
	}
	var a intakeAnswer
	if err := extractJSON(`{"authorizes_change":"yes","otro":1}`, &a); err == nil {
		t.Fatal("claves desconocidas deben rechazarse")
	}
}

func TestASDDStopsForApprovalThenResumes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":["Formato de la línea — condiciona: el test de aceptación"]}`, nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, "plan ASDD") {
			return `{"approach":"Añadir la línea en src/a.txt.","tasks":[{"task":"Añadir la línea dos","check":"el archivo contiene dos"}]}`, nil
		}
		return `{"what_user_can_do":"Leer dos líneas.","expected_result":"El archivo tiene la línea dos.","reference":"ejemplo acordado","must_respect":"El formato actual.","proves":"grep de la línea.","out_of_scope":"Otras líneas."}`, nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageSpecApproval {
		t.Fatalf("ASDD debe detenerse para la aprobación humana: %+v %v\n%s", res, err, log.String())
	}
	raw, _ := os.ReadFile(res.Doc)
	if strings.Contains(string(raw), "status: approved") {
		t.Fatal("ningún agente puede aprobar la spec")
	}
	// Una persona resuelve la decisión y aprueba.
	os.WriteFile(res.Doc, []byte(strings.Replace(string(raw), "- [ ] Formato de la línea (condiciona: el test de aceptación)", "- [x] Formato de la línea (condiciona: el test de aceptación) — texto plano", 1)), 0o644)
	if err := specwriter.Approve(res.Doc, "Ana", fixedNow); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res2, err := Resume(context.Background(), o, rec)
	if err != nil || res2.Stage != StageIntegrated || !strings.Contains(filepath.ToSlash(res2.Doc), "/plans/") {
		t.Fatalf("resume: %+v %v\n%s", res2, err, log.String())
	}
}

func TestParseOutputUsageAndQuota(t *testing.T) {
	t.Parallel()
	txt, u, perr := parseOutput("claude", `{"result":"hola","is_error":false,"total_cost_usd":0.08,"usage":{"input_tokens":2,"output_tokens":4,"cache_read_input_tokens":9,"cache_creation_input_tokens":10},"modelUsage":{"claude-opus-5-5":{}}}`)
	if txt != "hola" || u.Output != 4 || u.CostUSD != 0.08 || u.Model != "claude-opus-5-5" || perr != "" {
		t.Fatalf("claude: %q %+v %q", txt, u, perr)
	}
	txt, u, _ = parseOutput("codex", "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"ok\"}}\n{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":100,\"cached_input_tokens\":80,\"output_tokens\":5,\"reasoning_output_tokens\":2}}")
	if txt != "ok" || u.Input != 100 || u.CacheRead != 80 || u.Reasoning != 2 {
		t.Fatalf("codex: %q %+v", txt, u)
	}
	_, _, perr = parseOutput("claude", `{"result":"You've hit your 5-hour limit · resets 11am (America/Bogota)","is_error":true,"subtype":"success"}`)
	if !errors.Is(quotaErr("claude", "spec", perr), ErrQuota) {
		t.Fatalf("el límite de 5 horas de Claude es cuota: %q", perr)
	}
	_, _, perr = parseOutput("agy", `{"status":"ERROR","response":"","error":"Individual quota reached. Resets in 1h2m10s.","usage":{"input_tokens":0}}`)
	if err := quotaErr("agy", "reviewer:quality", perr); !errors.Is(err, ErrQuota) {
		t.Fatalf("la cuota agotada debe reconocerse: %v", err)
	}
}

func TestQuotaRegexNoFalsePositives(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"API Error: 529 overloaded_error", "panic at main.go:429", "request id req_429abc failed"} {
		if quotaErr("x", "spec", msg) != nil {
			t.Errorf("no es cuota: %q", msg)
		}
	}
	for _, msg := range []string{"HTTP 429", "status: 429", "error 429 Too Many Requests", "Rate limit exceeded"} {
		if !errors.Is(quotaErr("x", "spec", msg), ErrQuota) {
			t.Errorf("es cuota: %q", msg)
		}
	}
}

func TestAgyRejectsOversizedPrompt(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", agyMaxPrompt(runtime.GOOS)+1)
	_, _, err := CLIAgent{Provider: "agy"}.command(context.Background(), AgentRequest{Role: "reviewer:ux", WorkDir: t.TempDir(), Prompt: big})
	if err == nil || errors.Is(err, ErrQuota) || !strings.Contains(err.Error(), "supera el máximo") {
		t.Fatalf("un prompt demasiado grande para agy debe rechazarse con un error claro: %v", err)
	}
	if agyMaxPrompt("windows") >= 32_767 {
		t.Fatal("en Windows el tope debe quedar por debajo de 32 767 caracteres")
	}
}

func TestQuotaPausesAndFallbackResumes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	ok := agents["reviewer:quality"]
	agents["reviewer:quality"] = MockAgent{ID: "sin-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		return "", fmt.Errorf("agy: %w: Individual quota reached", ErrQuota)
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StagePaused || res.ResumeStage != StageBuilding || !strings.Contains(res.Message, "bf resume") {
		t.Fatalf("sin cuota y sin respaldo debe pausar: %+v %v", res, err)
	}
	// Un respaldo de la misma familia que el chef se descarta; uno válido continúa.
	o.Fallbacks = map[string]Agent{"reviewer:quality": MockAgent{ID: "mala", Fam: "familia-a", Fn: func(AgentRequest) (string, error) { return "[✅ LGTM]", nil }}}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	if res2, _ := Resume(context.Background(), o, rec); res2.Stage != StagePaused {
		t.Fatalf("un respaldo de la familia del chef no debe usarse: %+v", res2)
	}
	o.Fallbacks = map[string]Agent{"reviewer:quality": ok}
	res3, err := Resume(context.Background(), o, rec)
	if err != nil || res3.Stage != StageIntegrated {
		t.Fatalf("con un respaldo válido debe terminar: %+v %v\n%s", res3, err, log.String())
	}
	ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
	if !strings.Contains(string(ev), `"outcome":"quota"`) || !strings.Contains(string(ev), `"tokens_in"`) {
		t.Fatalf("events.jsonl debe registrar la cuota y los tokens:\n%s", ev)
	}
}

func TestFamilyFollowsModel(t *testing.T) {
	t.Parallel()
	if (CLIAgent{Provider: "agy", Model: "claude-opus-5-5-high"}).Family() != FamilyAnthropic {
		t.Fatal("agy con un modelo Claude es de la familia Anthropic")
	}
	if (CLIAgent{Provider: "agy", Model: "gemini-4-neon-high"}).Family() != FamilyGoogle || (CLIAgent{Provider: "codex"}).Family() != FamilyOpenAI {
		t.Fatal("familias por defecto")
	}
	agents := map[string]Agent{"chef": CLIAgent{Provider: "agy", Model: "claude-sonnet-5-5-low"}, "reviewer:security": CLIAgent{Provider: "claude"}}
	if CheckDistinctFamilies(agents) == nil {
		t.Fatal("un revisor Claude no es independiente de un chef Claude servido por agy")
	}
}

// bf resume desde una parada en la integración no repite los revisores si la
// aprobación del ciclo sigue valiendo para el código actual.
func TestResumeFromIntegrationSkipsReviewersWhileApprovalHolds(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var mu sync.Mutex
	reviews := 0
	for role, a := range agents {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		inner := a.(MockAgent)
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) {
			mu.Lock()
			reviews++
			mu.Unlock()
			return fn(req)
		}
		agents[role] = inner
	}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{"false"} // la prueba del proyecto falla: parada en la integración
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageNeedsAction {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	before := reviews
	if before == 0 {
		t.Fatal("el panel debe haber revisado una vez")
	}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	o.Tests = []string{"test -f src/a.txt"}
	res2, err := Resume(context.Background(), o, rec)
	if err != nil || res2.Stage != StageIntegrated {
		t.Fatalf("%+v %v\n%s", res2, err, log.String())
	}
	if reviews != before {
		t.Fatalf("con la aprobación vigente no se repiten los revisores: %d → %d", before, reviews)
	}
	if !strings.Contains(log.String(), "sin repetir los revisores") {
		t.Fatalf("el registro debe decirlo:\n%s", log.String())
	}
}

// Si el código cambió tras la aprobación, la aprobación ya no vale y bf resume
// vuelve a pasar por el panel.
func TestResumeReviewsAgainWhenCodeChangedAfterApproval(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var mu sync.Mutex
	reviews := 0
	for role, a := range agents {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		inner := a.(MockAgent)
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) {
			mu.Lock()
			reviews++
			mu.Unlock()
			return fn(req)
		}
		agents[role] = inner
	}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{"false"}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageNeedsAction {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	before := reviews
	// Una persona cambia el código revisado en el worktree de la tarea.
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(man.Worktree, "src", "a.txt"), []byte("uno\ndos\ntres\n"), 0o644)
	git(t, man.Worktree, "commit", "-qam", "cambio tras la aprobación")
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	o.Tests = []string{"test -f src/a.txt"}
	if _, err := Resume(context.Background(), o, rec); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if reviews == before {
		t.Fatalf("con el código cambiado hay que volver a revisar (revisores: %d)", reviews)
	}
	// El paquete de la nueva revisión conserva la identidad de la tarea al reanudar.
	var pk struct {
		Project string `json:"project"`
	}
	raw, _ := os.ReadFile(filepath.Join(res.TaskDir, "review", "packet.json"))
	if json.Unmarshal(raw, &pk); pk.Project != "demo" {
		t.Fatalf("al reanudar, el paquete sigue siendo del proyecto demo: %q", pk.Project)
	}
}

func TestProjectFromRepo(t *testing.T) {
	t.Parallel()
	for repo, want := range map[string]string{
		"/x/ecomfy-call-distribution":  "ecomfy-call-distribution",
		"/x/Ecomfy Call Distribution/": "ecomfy-call-distribution",
		"/x/Mi_Repo.v2":                "mi_repo-v2",
		"/x/!!!":                       "default",
	} {
		if got := ProjectFromRepo(repo); got != want {
			t.Errorf("%q → %q, esperaba %q", repo, got, want)
		}
	}
}

// Sin --project, la identidad es el nombre del repositorio (no un «default»
// común), y viaja al WorkItem y al registro de la ejecución.
func TestRunWithoutProjectUsesRepoName(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Project = ""
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	wi, _ := os.ReadFile(res.WorkItem)
	if !strings.Contains(string(wi), `project: "app"`) {
		t.Fatalf("el WorkItem lleva el proyecto deducido del repositorio:\n%s", wi)
	}
	if !strings.Contains(res.Doc, filepath.Join("projects", "app")) || !strings.Contains(log.String(), `proyecto "app" (deducido del repositorio`) {
		t.Fatalf("documento en projects/app y aviso en el registro: %s\n%s", res.Doc, log.String())
	}
}
