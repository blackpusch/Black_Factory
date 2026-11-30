package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAuditUserConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), `{"hooks":{"PreToolUse":[],"Stop":[]},"enabledPlugins":{"ecc@ecc":true,"off@x":false},
		"env":{"ANTHROPIC_BASE_URL":"https://secreto.example","FOO":"1"},"permissions":{"allow":["Bash(rm:*)"],"defaultMode":"bypassPermissions","additionalDirectories":["/x"]},"apiKeyHelper":"/bin/k"}`)
	writeFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"github":{}}}`)
	writeFile(t, filepath.Join(home, ".claude", "CLAUDE.md"), "Siempre responde en inglés")
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), "[tui]\nnotify = [\"x\"]\n[mcp_servers.docs]\ncommand = \"x\"\n")
	writeFile(t, filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), `{"permissions":{"allow":["command(git config)"]}}`)
	writeFile(t, filepath.Join(home, ".gemini", "config", "config.json"), `{"plugins":{"swarm":{"enabled":true}}}`)

	fs := AuditUserConfig(home, []string{"agy", "claude", "codex"})
	var all strings.Builder
	levels := map[string]string{}
	for _, f := range fs {
		all.WriteString(f.Provider + "|" + f.Level + "|" + f.Item + "|" + f.Detail + "\n")
		levels[f.Provider+"/"+f.Item] = f.Level
	}
	got := all.String()
	if strings.Contains(got, "secreto.example") || strings.Contains(got, "Bash(rm") {
		t.Fatalf("la auditoría no debe mostrar valores:\n%s", got)
	}
	want := map[string]string{
		"claude/hooks en settings.json":    AuditInfo,
		"claude/plugins habilitados":       AuditInfo,
		"claude/env en settings.json":      AuditRisk,
		"claude/permissions.defaultMode":   AuditRisk,
		"claude/servidores MCP de usuario": AuditInfo,
		"claude/~/.claude/CLAUDE.md":       AuditWarn,
		"codex/config.toml":                AuditInfo,
		"agy/permissions.allow de agy":     AuditInfo,
		"agy/plugins de agy":               AuditWarn,
	}
	for k, lvl := range want {
		if levels[k] != lvl {
			t.Errorf("%s: esperaba %s, got %q\n%s", k, lvl, levels[k], got)
		}
	}
	if !strings.Contains(got, "ecc@ecc") || strings.Contains(got, "off@x") || !strings.Contains(got, "MCP docs") || !strings.Contains(got, "notify") {
		t.Errorf("detalle incompleto:\n%s", got)
	}
	if fs := AuditUserConfig(t.TempDir(), []string{"claude", "codex", "agy"}); len(fs) != 0 {
		t.Fatalf("un home vacío no hereda nada: %+v", fs)
	}
}

func TestAuditEnvNamesOnly(t *testing.T) {
	t.Parallel()
	benign := []string{"CLAUDE_CODE_MAX_OUTPUT_TOKENS=64000", "MAX_THINKING_TOKENS=1", "CLAUDE_CODE_MESSAGING_TOKEN=x", "CLAUDE_CODE_SESSION_ID=y", "PATH=/bin", "HOME=/h"}
	if fs := AuditEnv(benign); len(fs) != 0 {
		t.Fatalf("falsos positivos: %+v", fs)
	}
	fs := AuditEnv(append(benign, "ANTHROPIC_BASE_URL=https://x", "ANTHROPIC_API_KEY=sk-secreto", "HTTPS_PROXY=http://p", "NODE_OPTIONS=--require x", "CLAUDE_CODE_USE_BEDROCK=1", "OPENAI_BASE_URL=u"))
	if len(fs) != 1 || fs[0].Level != AuditRisk {
		t.Fatalf("esperaba un riesgo: %+v", fs)
	}
	for _, n := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "HTTPS_PROXY", "NODE_OPTIONS", "CLAUDE_CODE_USE_BEDROCK", "OPENAI_BASE_URL"} {
		if !strings.Contains(fs[0].Detail, n) {
			t.Errorf("falta %s: %s", n, fs[0].Detail)
		}
	}
	if strings.Contains(fs[0].Detail, "sk-secreto") || strings.Contains(fs[0].Detail, "TOKENS") {
		t.Fatalf("valores o falsos positivos en el detalle: %s", fs[0].Detail)
	}
}
