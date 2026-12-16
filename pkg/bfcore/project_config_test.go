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

func TestParseProjectConfig_LevelsValid(t *testing.T) {
	raw := []byte(`{
		"levels": {
			"A": [" docs/** ", "README.md"],
			"C": ["pkg/bfcore", "**"],
			"D": ["**/*", ".github/workflows/*.yml"]
		}
	}`)
	cfg, err := ParseProjectConfig(raw)
	if err != nil {
		t.Fatalf("ParseProjectConfig unexpected error: %v", err)
	}
	if len(cfg.Levels) != 3 {
		t.Fatalf("expected 3 level keys, got %v", cfg.Levels)
	}
	if got := cfg.Levels["A"]; len(got) != 2 || got[0] != "docs/**" || got[1] != "README.md" {
		t.Errorf("unexpected levels A (trimmed): %v", got)
	}
	if got := cfg.Levels["C"]; len(got) != 2 || got[0] != "pkg/bfcore" || got[1] != "**" {
		t.Errorf("unexpected levels C: %v", got)
	}
	if got := cfg.Levels["D"]; len(got) != 2 || got[0] != "**/*" {
		t.Errorf("unexpected levels D: %v", got)
	}

	noLevels, err := ParseProjectConfig([]byte(`{"maturity":"beta"}`))
	if err != nil {
		t.Fatalf("ParseProjectConfig without levels: %v", err)
	}
	if noLevels.Levels != nil {
		t.Errorf("expected nil Levels without levels key, got %v", noLevels.Levels)
	}
}

func TestParseProjectConfig_LevelsWholeRepoOnlyRejectedInA(t *testing.T) {
	for _, pat := range []string{"**", "*", "**/*", "*/**", "./**"} {
		for _, key := range []string{"C", "D"} {
			js := `{"levels":{"` + key + `":["` + pat + `"]}}`
			if _, err := ParseProjectConfig([]byte(js)); err != nil {
				t.Errorf("level %s with %q: unexpected error %v", key, pat, err)
			}
		}
		js := `{"levels":{"A":["docs/**","` + pat + `"]}}`
		if _, err := ParseProjectConfig([]byte(js)); err == nil {
			t.Errorf("level A with whole-repo pattern %q: expected error, got nil", pat)
		}
	}
	// Patrones acotados con comodines siguen siendo validos en A.
	if _, err := ParseProjectConfig([]byte(`{"levels":{"A":["docs/**","**/*.md"]}}`)); err != nil {
		t.Errorf("level A with bounded patterns: unexpected error %v", err)
	}
}

func TestParseProjectConfig_LevelsRejected(t *testing.T) {
	tests := []struct {
		name string
		json string
	}{
		{name: "key B", json: `{"levels":{"B":["src/**"]}}`},
		{name: "key X", json: `{"levels":{"X":["src/**"]}}`},
		{name: "lowercase key", json: `{"levels":{"a":["docs/**"]}}`},
		{name: "empty pattern in A", json: `{"levels":{"A":[""]}}`},
		{name: "blank pattern in C", json: `{"levels":{"C":["   "]}}`},
		{name: "empty pattern in D", json: `{"levels":{"D":["src/x.go",""]}}`},
		{name: "dot pattern", json: `{"levels":{"C":["."]}}`},
		{name: "traversal", json: `{"levels":{"C":["../x"]}}`},
		{name: "A whole repo", json: `{"levels":{"A":["**"]}}`},
		{name: "valid keys plus B", json: `{"levels":{"A":["docs/**"],"B":["src/**"]}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseProjectConfig([]byte(tc.json)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestMergeProjectConfig_LevelsOnlyFromFile(t *testing.T) {
	base := ProjectConfig{
		Levels: map[string][]string{
			"A": {"docs/**"},
			"C": {"pkg/bfcore"},
		},
	}
	overrides := ProjectConfig{
		Maturity: MaturityBeta,
		Levels: map[string][]string{
			"A": {"src/**"},
			"D": {"**"},
		},
	}
	merged, err := MergeProjectConfig(base, overrides)
	if err != nil {
		t.Fatalf("MergeProjectConfig failed: %v", err)
	}
	if len(merged.Levels) != 2 {
		t.Fatalf("expected file levels only, got %v", merged.Levels)
	}
	if got := merged.Levels["A"]; len(got) != 1 || got[0] != "docs/**" {
		t.Errorf("expected file levels A, got %v", got)
	}
	if got := merged.Levels["C"]; len(got) != 1 || got[0] != "pkg/bfcore" {
		t.Errorf("expected file levels C, got %v", got)
	}
	if _, ok := merged.Levels["D"]; ok {
		t.Errorf("levels D from overrides must be ignored, got %v", merged.Levels)
	}

	// Sin Levels en el archivo, los overrides tampoco aportan niveles.
	onlyOverrides, err := MergeProjectConfig(ProjectConfig{}, overrides)
	if err != nil {
		t.Fatalf("MergeProjectConfig failed: %v", err)
	}
	if onlyOverrides.Levels != nil {
		t.Errorf("expected nil Levels when file has none, got %v", onlyOverrides.Levels)
	}

	// El resultado no comparte memoria con base.
	merged.Levels["A"][0] = "mutated"
	if base.Levels["A"][0] != "docs/**" {
		t.Errorf("merge aliased base levels: %v", base.Levels)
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

func TestFreeProvidersOnlyFromBase(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{"free_providers": true}`))
	if err != nil || !cfg.FreeProviders {
		t.Fatalf("parse: %+v %v", cfg, err)
	}
	if cfg, err := ParseProjectConfig([]byte(`{"maturity":"beta"}`)); err != nil || cfg.FreeProviders {
		t.Fatalf("ausente debe ser false: %+v %v", cfg, err)
	}
	if _, err := ParseProjectConfig([]byte(`{"free_providers": "si"}`)); err == nil {
		t.Fatal("un valor no booleano debe rechazarse")
	}
	// Las banderas de la CLI (overrides) nunca conceden el permiso.
	merged, err := MergeProjectConfig(ProjectConfig{}, ProjectConfig{FreeProviders: true})
	if err != nil || merged.FreeProviders {
		t.Fatalf("override: %+v %v", merged, err)
	}
	merged, err = MergeProjectConfig(ProjectConfig{FreeProviders: true}, ProjectConfig{Maturity: "beta"})
	if err != nil || !merged.FreeProviders {
		t.Fatalf("base: %+v %v", merged, err)
	}
}

func TestApproverKeys(t *testing.T) {
	// Clave pública P-256 real escrita por bf-llave (DER SubjectPublicKeyInfo).
	const key = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE9Q6cimAc2oIjdJHSm3GGZKj2xSVrMJSG2NqmUQFlsII/I51KYfe/ZT/6gHrQuN6sl7oGBN7dJid52T4NEyNl5Q=="
	cfg, err := ParseProjectConfig([]byte(`{"approver_keys": [" ` + key + ` "]}`))
	if err != nil || len(cfg.ApproverKeys) != 1 || cfg.ApproverKeys[0] != key {
		t.Fatalf("parse: %+v %v", cfg, err)
	}
	if id := ApproverKeyID(key); len(id) != 16 {
		t.Fatalf("huella: %q", id)
	}
	for _, bad := range []string{`"no-es-base64!"`, `"aG9sYQ=="`} {
		if _, err := ParseProjectConfig([]byte(`{"approver_keys": [` + bad + `]}`)); err == nil {
			t.Errorf("%s debe rechazarse", bad)
		}
	}
	merged, err := MergeProjectConfig(ProjectConfig{}, ProjectConfig{ApproverKeys: []string{key}})
	if err != nil || len(merged.ApproverKeys) != 0 {
		t.Fatalf("las llaves no llegan por override: %+v %v", merged, err)
	}
	merged, err = MergeProjectConfig(ProjectConfig{ApproverKeys: []string{key}}, ProjectConfig{})
	if err != nil || len(merged.ApproverKeys) != 1 {
		t.Fatalf("base: %+v %v", merged, err)
	}
}

func TestShortLaneOnlyFromBase(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{"short_lane": true}`))
	if err != nil || !cfg.ShortLane {
		t.Fatalf("parse: %+v %v", cfg, err)
	}
	if m, _ := MergeProjectConfig(ProjectConfig{}, ProjectConfig{ShortLane: true}); m.ShortLane {
		t.Fatal("short_lane no llega por override")
	}
	if m, _ := MergeProjectConfig(ProjectConfig{ShortLane: true}, ProjectConfig{}); !m.ShortLane {
		t.Fatal("short_lane de la base")
	}
}
