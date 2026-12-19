package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
