package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestEstimateCostUSD(t *testing.T) {
	t.Parallel()
	pricing := map[string]ModelPricing{
		"gpt-*":     {InputPerM: 1},
		"gpt-5*":    {InputPerM: 4},
		"gpt-5-pro": {InputPerM: 2, CacheReadPerM: 0.5, CacheWritePerM: 3, OutputPerM: 5, ReasoningPerM: 7},
	}
	input := Usage{Input: 250_000}
	all := Usage{Input: 100, CacheRead: 40, CacheWrite: 30, Output: 20, Reasoning: 10}
	for _, tc := range []struct {
		name    string
		pricing map[string]ModelPricing
		model   string
		usage   Usage
		want    float64
		wantOK  bool
	}{
		{"exacta antes que prefijos", pricing, "GPT-5-PRO", input, 0.5, true},
		{"prefijo más largo", pricing, "GPT-5-mini", input, 1, true},
		{"prefijo general", pricing, "gpt-4", input, 0.25, true},
		{"cinco tipos de token", pricing, "gpt-5-pro", all, 0.00048, true},
		{"solo razonamiento", pricing, "gpt-5-pro", Usage{Reasoning: 1}, 0.000007, true},
		{"mapa nil", nil, "gpt-5-pro", input, 0, false},
		{"mapa vacío", map[string]ModelPricing{}, "gpt-5-pro", input, 0, false},
		{"sin tarifa", pricing, "otro-gpt-5", input, 0, false},
		{"sin tokens", pricing, "gpt-5-pro", Usage{}, 0, false},
		{"tarifa cero", pricing, "gpt-4", Usage{Output: 1}, 0, true},
		{"comodín universal", map[string]ModelPricing{"*": {InputPerM: 3}}, "otro", input, 0.75, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := EstimateCostUSD(tc.pricing, tc.model, tc.usage)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("EstimateCostUSD(%q) = (%g, %t), esperaba (%g, %t)", tc.model, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestPricingREADME(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, key := range []string{"cost_usd", "cost_estimated_usd", "bf stats --tasks"} {
		if !strings.Contains(doc, key) {
			t.Errorf("falta %q en Orchestrator/README.md", key)
		}
	}
	for _, block := range strings.Split(doc, "```json")[1:] {
		example, _, closed := strings.Cut(block, "```")
		if !closed || !strings.Contains(example, `"pricing"`) {
			continue
		}
		var cfg Config
		if err := json.Unmarshal([]byte(example), &cfg); err != nil {
			t.Fatalf("ejemplo de pricing inválido: %v", err)
		}
		got, ok := EstimateCostUSD(cfg.Pricing, "DEMO-PRO", Usage{Input: 100_000, Output: 10_000})
		if !ok || got != 0.25 {
			t.Errorf("ejemplo de pricing = (%g, %t), esperaba (0.25, true)", got, ok)
		}
		return
	}
	t.Fatal("falta el ejemplo JSON de pricing en Orchestrator/README.md")
}

func TestEstimateCostUSDLoadConfig(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "models.json")
	load := func(data string) Config {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := load(`{
		"roles":{"chef":{"provider":"codex","model":"gpt-5"}},
		"enforce_distinct_reviewer_family":true,
		"stale_after_days":7
	}`)
	wantRoles := map[string]RoleConfig{"chef": {Provider: "codex", Model: "gpt-5"}}
	if len(cfg.Pricing) != 0 || !reflect.DeepEqual(cfg.Roles, wantRoles) || !cfg.EnforceDistinctReviewerFamily || cfg.StaleAfterDays != 7 {
		t.Fatalf("configuración sin pricing alterada: %+v", cfg)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"pricing"`) {
		t.Errorf("pricing vacío debe omitirse: %s", raw)
	}

	cfg = load(`{"pricing":{"gpt-*":{
		"input_per_m":2,"cache_read_per_m":0.5,"cache_write_per_m":3,
		"output_per_m":5,"reasoning_per_m":7
	}}}`)
	want := ModelPricing{InputPerM: 2, CacheReadPerM: 0.5, CacheWritePerM: 3, OutputPerM: 5, ReasoningPerM: 7}
	if got := cfg.Pricing["gpt-*"]; got != want {
		t.Errorf("tarifa cargada = %+v, esperaba %+v", got, want)
	}
}

func TestNetworkProviderErrors(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{
		"Reconnecting... waiting for network", "CAN'T REACH THE API SERVER",
		"getaddrinfo enotfound", "read ECONNRESET", "connect ECONNREFUSED",
		"EAI_AGAIN", "Connection failed", "Connection Reset by peer",
		"Request timed out", "NETWORK IS UNREACHABLE", "lookup: no such host",
	} {
		if err := providerErr("codex", "chef", msg); !errors.Is(err, ErrNetwork) {
			t.Errorf("%q: esperaba ErrNetwork, recibí %v", msg, err)
		}
	}
	for _, msg := range []string{"Individual quota reached", "connection reset: HTTP 429"} {
		if err := providerErr("agy", "spec", msg); !errors.Is(err, ErrQuota) || errors.Is(err, ErrNetwork) {
			t.Errorf("%q: la cuota debe tener prioridad, recibí %v", msg, err)
		}
	}
	if err := providerErr("codex", "chef", "API Error: 529 overloaded_error"); err != nil {
		t.Errorf("sobrecarga mal clasificada: %v", err)
	}
}

func TestCLIAgentNetworkError(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "codex")
	body := `#!/bin/sh
echo '{"type":"error","message":"Reconnecting... waiting for network"}'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	agent := CLIAgent{Provider: "codex", Binary: script}
	err := retryTextBusy(func() error {
		_, err := agent.Run(context.Background(), AgentRequest{Role: "chef", WorkDir: dir, Edit: true})
		return err
	})
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("esperaba ErrNetwork, recibí %v", err)
	}
}

func runFakeAgy(t *testing.T, dir, prompt, response string) AgentResult {
	t.Helper()
	script := filepath.Join(t.TempDir(), "agy")
	body := "#!/bin/sh\necho '" + response + "'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	agent := CLIAgent{Provider: "agy", Binary: script, Model: "configurado"}
	var res AgentResult
	err := retryTextBusy(func() (err error) {
		res, err = agent.Run(context.Background(), AgentRequest{Role: "chef", WorkDir: dir, Edit: true, Prompt: prompt})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAgyRunUsageModel(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	for _, tc := range []struct{ name, response, want string }{
		{"omitido", `{"response":"ok"}`, "configurado"},
		{"vacío", `{"response":"ok","model":""}`, "configurado"},
		{"informado", `{"response":"ok","model":"otro"}`, "otro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := runFakeAgy(t, t.TempDir(), "hola", tc.response)
			if res.Usage.Model != tc.want {
				t.Errorf("Usage.Model = %q, esperaba %q", res.Usage.Model, tc.want)
			}
		})
	}
}

func TestAgyRunCleansOrphanedPromptFiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	dir := t.TempDir()
	old := filepath.Join(dir, ".bf-prompt-viejo.tmp")
	other := filepath.Join(dir, "otro.tmp")
	for _, path := range []string{old, other} {
		if err := os.WriteFile(path, []byte("datos"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, ".bf-prompt-enlace.tmp")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(dir, ".bf-prompt-directorio.tmp")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}

	runFakeAgy(t, dir, strings.Repeat("x", agyMaxPrompt(runtime.GOOS)+1), `{"response":"ok"}`)
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Errorf("el temporal huérfano debía desaparecer, Lstat devolvió %v", err)
	}
	for _, path := range []string{other, link, subdir} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("debía conservarse %s: %v", path, err)
		}
	}
}
