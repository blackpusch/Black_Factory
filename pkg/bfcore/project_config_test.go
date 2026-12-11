package bfcore

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateMaturity(t *testing.T) {
	for _, valid := range []string{MaturityBeta, MaturityProd} {
		if err := ValidateMaturity(valid); err != nil {
			t.Fatalf("ValidateMaturity(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "alpha", "PROD", "Beta", "staging"} {
		if err := ValidateMaturity(invalid); err == nil {
			t.Fatalf("ValidateMaturity(%q) expected error, got nil", invalid)
		}
	}
}

func TestParseProjectConfig_ValidAndNormalize(t *testing.T) {
	raw := []byte(`{
		"maturity": "beta",
		"formatters": [
			{"extensions": ["GO", " .Go ", ".mod"], "command": ["gofmt", "-w"]}
		],
		"sidecars": [".uid", ".import"],
		"ignore_generated": [".godot/**", "*.tmp", ".DS_Store"]
	}`)

	cfg, err := ParseProjectConfig(raw)
	if err != nil {
		t.Fatalf("ParseProjectConfig unexpected error: %v", err)
	}
	if cfg.Maturity != MaturityBeta {
		t.Fatalf("expected maturity %q, got %q", MaturityBeta, cfg.Maturity)
	}
	if len(cfg.Formatters) != 1 {
		t.Fatalf("expected 1 formatter, got %d", len(cfg.Formatters))
	}
	wantExts := []string{".go", ".mod"}
	if len(cfg.Formatters[0].Extensions) != len(wantExts) {
		t.Fatalf("expected extensions %v, got %v", wantExts, cfg.Formatters[0].Extensions)
	}
	for i, want := range wantExts {
		if cfg.Formatters[0].Extensions[i] != want {
			t.Errorf("ext[%d] = %q, want %q", i, cfg.Formatters[0].Extensions[i], want)
		}
	}
}

func TestParseProjectConfig_RejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name string
		json string
	}{
		{name: "empty", json: "   "},
		{name: "bad json", json: "{not-json"},
		{name: "bad maturity", json: `{"maturity":"alpha"}`},
		{name: "empty extensions", json: `{"formatters":[{"extensions":[],"command":["gofmt"]}]}`},
		{name: "dot only extension", json: `{"formatters":[{"extensions":["."],"command":["gofmt"]}]}`},
		{name: "empty command", json: `{"formatters":[{"extensions":[".go"],"command":[]}]}`},
		{name: "whitespace in command[0]", json: `{"formatters":[{"extensions":[".go"],"command":["gofmt -w"]}]}`},
		{name: "slash in command[0]", json: `{"formatters":[{"extensions":[".go"],"command":["./gofmt","-w"]}]}`},
		{name: "backslash in command[0]", json: `{"formatters":[{"extensions":[".go"],"command":["bin\\gofmt","-w"]}]}`},
		{name: "empty sidecar", json: `{"sidecars":["  "]}`},
		{name: "traversal in sidecar", json: `{"sidecars":["../evil.uid"]}`},
		{name: "empty ignore_generated", json: `{"ignore_generated":[""]}`},
		{name: "traversal in ignore_generated", json: `{"ignore_generated":["a/../b"]}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseProjectConfig([]byte(tc.json)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestValidateFormatterRule_RejectsAllShells(t *testing.T) {
	shells := []string{
		"sh", "bash", "zsh", "dash", "ksh", "fish",
		"cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe",
		"SH", "Bash.EXE", "PwSh.exe",
	}
	for _, shell := range shells {
		rule := FormatterRule{
			Extensions: []string{".go"},
			Command:    []string{shell, "-c", "gofmt -w"},
		}
		if err := ValidateFormatterRule(rule); err == nil {
			t.Errorf("ValidateFormatterRule(%q) expected error for forbidden shell, got nil", shell)
		}
	}
}

func TestParseFormatterSpec(t *testing.T) {
	rule, err := ParseFormatterSpec(".go,GO,.mod:gofmt -w -s")
	if err != nil {
		t.Fatalf("ParseFormatterSpec unexpected error: %v", err)
	}
	if len(rule.Extensions) != 2 || rule.Extensions[0] != ".go" || rule.Extensions[1] != ".mod" {
		t.Fatalf("unexpected extensions: %v", rule.Extensions)
	}
	if len(rule.Command) != 3 || rule.Command[0] != "gofmt" || rule.Command[1] != "-w" || rule.Command[2] != "-s" {
		t.Fatalf("unexpected command: %v", rule.Command)
	}

	for _, bad := range []string{"", "gofmt -w", ":gofmt", ".go:", ".go:sh -c true", ".go:/usr/bin/gofmt"} {
		if _, err := ParseFormatterSpec(bad); err == nil {
			t.Errorf("ParseFormatterSpec(%q) expected error, got nil", bad)
		}
	}
}

func TestMergeProjectConfig(t *testing.T) {
	mergedDefault, err := MergeProjectConfig(ProjectConfig{}, ProjectConfig{})
	if err != nil {
		t.Fatalf("MergeProjectConfig empty failed: %v", err)
	}
	if mergedDefault.Maturity != MaturityProd {
		t.Fatalf("expected default maturity %q, got %q", MaturityProd, mergedDefault.Maturity)
	}

	base := ProjectConfig{
		Maturity: MaturityBeta,
		Formatters: []FormatterRule{
			{Extensions: []string{".go"}, Command: []string{"gofmt", "-w"}},
		},
		Sidecars:        []string{".uid"},
		IgnoreGenerated: []string{".godot/**"},
	}
	overrides := ProjectConfig{
		Maturity:        MaturityProd,
		Sidecars:        []string{".import"},
		IgnoreGenerated: []string{"*.tmp"},
	}

	merged, err := MergeProjectConfig(base, overrides)
	if err != nil {
		t.Fatalf("MergeProjectConfig failed: %v", err)
	}
	if merged.Maturity != MaturityProd {
		t.Errorf("expected overridden maturity %q, got %q", MaturityProd, merged.Maturity)
	}
	if len(merged.Formatters) != 1 || merged.Formatters[0].Command[0] != "gofmt" {
		t.Errorf("expected base formatters preserved, got %+v", merged.Formatters)
	}
	if len(merged.Sidecars) != 1 || merged.Sidecars[0] != ".import" {
		t.Errorf("expected overridden sidecars, got %v", merged.Sidecars)
	}
	if len(merged.IgnoreGenerated) != 1 || merged.IgnoreGenerated[0] != "*.tmp" {
		t.Errorf("expected overridden ignore_generated, got %v", merged.IgnoreGenerated)
	}
}

func TestLoadProjectConfigFromGit_ImmutableFromCommit(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial without config")
	c1 := runGit("rev-parse", "HEAD")

	// Sin .blackfactory.json en c1 debe devolver ProjectConfig{}, nil.
	cfg1, err := LoadProjectConfigFromGit(repo, c1)
	if err != nil {
		t.Fatalf("LoadProjectConfigFromGit(c1) unexpected error: %v", err)
	}
	if cfg1.Maturity != "" || len(cfg1.Formatters) != 0 {
		t.Fatalf("expected zero ProjectConfig for c1, got %+v", cfg1)
	}

	// Commit 2 agrega .blackfactory.json valido.
	baseJSON := `{
		"maturity": "beta",
		"formatters": [{"extensions": [".go"], "command": ["gofmt", "-w"]}],
		"sidecars": [".uid"]
	}`
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(baseJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".blackfactory.json")
	runGit("commit", "-m", "add blackfactory config")
	c2 := runGit("rev-parse", "HEAD")

	// Worktree sucio modifica .blackfactory.json con un shell prohibido y maturity prod.
	dirtyJSON := `{
		"maturity": "prod",
		"formatters": [{"extensions": [".go"], "command": ["bash", "-c", "evil"]}]
	}`
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(dirtyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Leer desde c2 (y desde HEAD cuando ref == "") debe ignorar el worktree sucio.
	cfg2, err := LoadProjectConfigFromGit(repo, c2)
	if err != nil {
		t.Fatalf("LoadProjectConfigFromGit(c2) unexpected error: %v", err)
	}
	if cfg2.Maturity != MaturityBeta {
		t.Fatalf("expected maturity %q from commit, got %q", MaturityBeta, cfg2.Maturity)
	}
	if len(cfg2.Formatters) != 1 || cfg2.Formatters[0].Command[0] != "gofmt" {
		t.Fatalf("expected gofmt from commit, got %+v", cfg2.Formatters)
	}

	cfgHead, err := LoadProjectConfigFromGit(repo, "")
	if err != nil {
		t.Fatalf("LoadProjectConfigFromGit(HEAD) unexpected error: %v", err)
	}
	if cfgHead.Maturity != MaturityBeta {
		t.Fatalf("expected maturity %q from HEAD, got %q", MaturityBeta, cfgHead.Maturity)
	}

	if _, err := LoadProjectConfigFromGit(repo, "nonexistent-ref-xyz"); err == nil {
		t.Fatalf("expected error for nonexistent ref, got nil")
	}
}
