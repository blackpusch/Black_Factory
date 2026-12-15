package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Salida real de opencode run --format json (1.19.6), recortada: dos pasos, el
// texto final es el del último.
const openCodeEvents = `{"type":"step_start","part":{}}
{"type":"text","part":{"text":"pensando en voz alta"}}
{"type":"step_finish","part":{"cost":0,"tokens":{"input":100,"output":5,"reasoning":7,"cache":{"read":10,"write":0}}}}
{"type":"step_start","part":{}}
{"type":"text","part":{"text":"{\"veredicto\":"}}
{"type":"text","part":{"text":"\"ok\"}"}}
{"type":"step_finish","part":{"cost":0.5,"tokens":{"input":200,"output":20,"reasoning":3,"cache":{"read":30,"write":1}}}}
`

func TestParseOpenCode(t *testing.T) {
	t.Parallel()
	text, u, perr := parseOutput("opencode", openCodeEvents)
	if text != `{"veredicto":"ok"}` || perr != "" {
		t.Fatalf("texto %q, error %q", text, perr)
	}
	if u.Input != 300 || u.Output != 25 || u.Reasoning != 10 || u.CacheRead != 40 || u.CacheWrite != 1 || u.CostUSD != 0.5 {
		t.Fatalf("consumo: %+v", u)
	}
	errEv := `{"type":"error","error":{"name":"UnknownError","data":{"message":"Unexpected server error."}}}`
	if _, _, perr := parseOutput("opencode", errEv); !strings.Contains(perr, "Unexpected server error.") {
		t.Fatalf("error del proveedor: %q", perr)
	}
	if text, _, perr := parseOutput("opencode", "no es json"); text != "no es json" || perr != "" {
		t.Fatalf("salida no JSON: %q %q", text, perr)
	}
}

func TestParseGrok(t *testing.T) {
	t.Parallel()
	// Salida real de grok --output-format json (2.0.15), recortada.
	ok := `{"text":"LISTO","type":"result","subtype":"success","is_error":false,"result":"LISTO",
"usage":{"input_tokens":8958,"cache_read_input_tokens":2560,"cache_creation_input_tokens":0,"output_tokens":83},
"modelUsage":{"grok-4.7":{"inputTokens":8958}}}`
	text, u, perr := parseOutput("grok", ok)
	if text != "LISTO" || perr != "" || u.Input != 8958 || u.Output != 83 || u.CacheRead != 2560 || u.Model != "grok-4.7" {
		t.Fatalf("grok: %q %+v %q", text, u, perr)
	}
	bad := `{"type":"error","message":"Couldn't create session: Invalid params"}`
	if _, _, perr := parseOutput("grok", bad); !strings.Contains(perr, "Invalid params") {
		t.Fatalf("error de grok: %q", perr)
	}
}

func TestFreeProviderCommands(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	req := AgentRequest{Role: "intake", Prompt: "hola", WorkDir: dir}

	oc := CLIAgent{Provider: "opencode", Binary: "opencode", Model: "opencode/big-pickle"}
	cmd, stdin, err := oc.command(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if stdin != "hola" || !slices.Equal(cmd.Args[1:], []string{"run", "--pure", "--format", "json", "--dir", dir, "-m", "opencode/big-pickle"}) {
		t.Fatalf("opencode: %q stdin %q", cmd.Args, stdin)
	}
	if !slices.Contains(cmd.Env, "OPENCODE_CONFIG_CONTENT="+OpenCodeReadOnlyConfig) {
		t.Fatal("opencode debe recibir la configuración de solo lectura")
	}
	for _, perm := range []string{`"edit":"deny"`, `"bash":"deny"`, `"webfetch":"deny"`, `"external_directory":"deny"`} {
		if !strings.Contains(OpenCodeReadOnlyConfig, perm) {
			t.Errorf("falta %s en la configuración de opencode", perm)
		}
	}

	gk := CLIAgent{Provider: "grok", Binary: "grok"}
	cmd, stdin, err = gk.command(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args[1:], " ")
	if stdin != "hola" || !strings.Contains(args, "--output-format json") || !strings.Contains(args, "--tools Read,Grep,Glob") ||
		!strings.Contains(args, "--disable-web-search") || !strings.Contains(args, "--no-memory") {
		t.Fatalf("grok: %s stdin %q", args, stdin)
	}

	for _, a := range []CLIAgent{oc, gk} {
		if _, _, err := a.command(context.Background(), AgentRequest{Role: "intake", WorkDir: dir, Edit: true}); err == nil {
			t.Errorf("%s: el modo edición debe rechazarse", a.Provider)
		}
		if _, _, err := a.command(context.Background(), AgentRequest{Role: "intake", WorkDir: dir, AddDirs: []string{dir}}); err == nil {
			t.Errorf("%s: los directorios adicionales deben rechazarse", a.Provider)
		}
	}
	if gk.Family() != FamilyXAI || oc.Family() != FamilyOpenCode || (CLIAgent{Provider: "opencode", Model: "grok-4.7"}).Family() != FamilyXAI {
		t.Fatalf("familias: %s %s", gk.Family(), oc.Family())
	}
}

func TestFreeProvidersOnlyInIntakeAndRetro(t *testing.T) {
	t.Parallel()
	free := RoleConfig{Provider: "opencode", Binary: "/bin/opencode"}
	paid := RoleConfig{Provider: "claude", Binary: "/bin/claude"}
	base := func() Config {
		c := Config{Roles: map[string]RoleConfig{}}
		for _, r := range RequiredRoles {
			c.Roles[r] = paid
		}
		return c
	}
	c := base()
	c.Roles["chef"] = free
	if _, err := BuildAgents(c); err == nil || !strings.Contains(err.Error(), "intake y retro") {
		t.Fatalf("chef gratuito: %v", err)
	}
	c = base()
	rq := paid
	rq.Fallbacks = []RoleConfig{{Provider: "grok", Binary: "/bin/grok"}}
	c.Roles["reviewer:quality"] = rq
	if _, err := BuildFallbackChains(c); err == nil {
		t.Fatal("un revisor no admite respaldo gratuito")
	}
	c = base()
	in := paid
	in.Fallbacks = []RoleConfig{free, {Provider: "grok", Binary: "/bin/grok"}}
	c.Roles["intake"] = in
	c.Roles["retro"] = RoleConfig{Provider: "opencode", Binary: "/bin/opencode", Fallbacks: []RoleConfig{{Provider: "grok", Binary: "/bin/grok"}, paid}}
	if _, err := BuildAgents(c); err != nil {
		t.Fatalf("intake con respaldos gratuitos: %v", err)
	}
	if _, err := BuildFallbackChains(c); err != nil {
		t.Fatalf("cadenas: %v", err)
	}
	chain, err := BuildRoleChain(c, "retro", "intake")
	if err != nil || len(chain) != 3 || !IsFreeAgent(chain[0]) || !IsFreeAgent(chain[1]) || IsFreeAgent(chain[2]) {
		t.Fatalf("cadena de retro: %v %v", chain, err)
	}
	if got := WithoutFreeAgents(chain); len(got) != 1 || got[0].Name() != chain[2].Name() {
		t.Fatalf("sin gratuitos: %v", got)
	}
}

func TestChainAgent(t *testing.T) {
	t.Parallel()
	fail := MockAgent{ID: "a", Fn: func(AgentRequest) (string, error) { return "", ErrNetwork }}
	ok := MockAgent{ID: "b", Fn: func(AgentRequest) (string, error) { return "hecho", nil }}
	var log bytes.Buffer
	res, err := ChainAgent{Agents: []Agent{fail, ok}, Log: &log}.Run(context.Background(), AgentRequest{Role: "retro"})
	if err != nil || res.Output != "hecho" || !strings.Contains(log.String(), "uso mock:b") {
		t.Fatalf("cadena: %q %v log=%q", res.Output, err, log.String())
	}
	if _, err := (ChainAgent{Agents: []Agent{fail, fail}}).Run(context.Background(), AgentRequest{Role: "retro"}); !errors.Is(err, ErrNetwork) {
		t.Fatalf("todos fallan: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	stop := MockAgent{ID: "c", Fn: func(AgentRequest) (string, error) { calls++; cancel(); return "", ctx.Err() }}
	if _, err := (ChainAgent{Agents: []Agent{stop, ok}}).Run(ctx, AgentRequest{Role: "retro"}); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancelación: %v llamadas=%d", err, calls)
	}
}

func TestFreeProvidersAllowed(t *testing.T) {
	t.Parallel()
	repo, _, _ := setup(t)
	if FreeProvidersAllowed(repo, "HEAD") || FreeProvidersAllowed("", "HEAD") {
		t.Fatal("sin declaración no se permiten")
	}
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"free_providers": true}`+"\n"), 0o644)
	if FreeProvidersAllowed(repo, "HEAD") {
		t.Fatal("solo cuenta el commit, no el árbol de trabajo")
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "permite gratuitos")
	if !FreeProvidersAllowed(repo, "HEAD") {
		t.Fatal("el commit lo permite")
	}
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"free_providers": "si"}`+"\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "inválido")
	if FreeProvidersAllowed(repo, "HEAD") {
		t.Fatal("un .blackfactory.json inválido no permite (fallo cerrado)")
	}
}

// En el pipeline, un candidato gratuito se descarta fuera de intake/retro o sin
// permiso del repositorio; con permiso, intake lo usa como respaldo.
func TestPipelineFiltersFreeAgents(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	repo, _, _ := setup(t)
	dir := t.TempDir()
	fake := filepath.Join(dir, "opencode")
	body := "#!/bin/sh\ncat >/dev/null\necho '{\"type\":\"step_start\",\"part\":{}}'\necho '{\"type\":\"text\",\"part\":{\"text\":\"gratis\"}}'\n"
	if err := os.WriteFile(fake, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	free := CLIAgent{Provider: "opencode", Binary: fake}
	down := MockAgent{ID: "sin-cuota", Fn: func(AgentRequest) (string, error) { return "", ErrQuota }}
	newRun := func(role string) (*run, *bytes.Buffer) {
		var log bytes.Buffer
		return &run{o: Options{Repo: repo, Now: time.Now, Log: &log,
			Agents:    map[string]Agent{role: down},
			Fallbacks: map[string]Agent{role: free}}}, &log
	}

	r, log := newRun("intake")
	if _, err := r.agent(context.Background(), "intake", AgentRequest{WorkDir: repo}); !errors.Is(err, ErrQuota) || !strings.Contains(log.String(), "no permitido") {
		t.Fatalf("intake sin permiso del repo: %v\n%s", err, log.String())
	}

	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"free_providers": true}`+"\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "permite gratuitos")
	r, log = newRun("intake")
	if out, err := retryTextBusyOut(func() (string, error) {
		return r.agent(context.Background(), "intake", AgentRequest{WorkDir: repo})
	}); err != nil || out != "gratis" {
		t.Fatalf("intake con permiso: %q %v\n%s", out, err, log.String())
	}
	r, log = newRun("spec")
	if _, err := r.agent(context.Background(), "spec", AgentRequest{WorkDir: repo}); !errors.Is(err, ErrQuota) || !strings.Contains(log.String(), "no permitido") {
		t.Fatalf("spec nunca usa gratuitos: %v\n%s", err, log.String())
	}
}

// retryTextBusyOut reintenta como retryTextBusy, devolviendo la salida.
func retryTextBusyOut(fn func() (string, error)) (string, error) {
	var out string
	err := retryTextBusy(func() error {
		var err error
		out, err = fn()
		return err
	})
	return out, err
}
