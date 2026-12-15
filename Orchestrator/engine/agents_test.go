package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
