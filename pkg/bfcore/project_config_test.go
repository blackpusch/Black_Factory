package bfcore

import (
	"encoding/json"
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

// Los mensajes de los formateadores deben quedar identicos tras extraer validateExecArgv.
func TestValidateFormatterRule_CommandMessagesUnchanged(t *testing.T) {
	cases := []struct {
		cmd  []string
		want string
	}{
		{nil, "regla de formateador invalida: command no puede estar vacio"},
		{[]string{"  "}, "regla de formateador invalida: command[0] no puede estar vacio"},
		{[]string{"go fmt"}, `regla de formateador invalida: command[0] "go fmt" no puede contener espacios`},
		{[]string{"/usr/bin/gofmt"}, `regla de formateador invalida: command[0] "/usr/bin/gofmt" no puede contener rutas con '/' o '\'`},
		{[]string{`bin\gofmt`}, `regla de formateador invalida: command[0] "bin\\gofmt" no puede contener rutas con '/' o '\'`},
		{[]string{"Bash.EXE", "-c", "x"}, `regla de formateador invalida: interprete de shell prohibido "Bash.EXE"`},
	}
	for _, c := range cases {
		err := ValidateFormatterRule(FormatterRule{Extensions: []string{".go"}, Command: c.cmd})
		if err == nil || err.Error() != c.want {
			t.Errorf("command %q: error = %v, want %q", c.cmd, err, c.want)
		}
	}
}

func TestValidateExecArgv(t *testing.T) {
	out, err := validateExecArgv([]string{"gofmt", "-w"}, "p", "server")
	if err != nil || len(out) != 2 || out[0] != "gofmt" || out[1] != "-w" {
		t.Fatalf("validateExecArgv valido = %q, %v", out, err)
	}
	in := []string{"python3", "-m", "http.server"}
	out, _ = validateExecArgv(in, "p", "server")
	out[1] = "cambiado"
	if in[1] != "-m" {
		t.Fatal("validateExecArgv debe devolver una copia")
	}
	if _, err := validateExecArgv(nil, "iris invalido", "server"); err == nil || err.Error() != "iris invalido: server no puede estar vacio" {
		t.Fatalf("argv vacio: %v", err)
	}
	for _, bad := range [][]string{{"py thon"}, {"/usr/bin/python"}, {"sh", "-c", "x"}, {"bash"}, {"cmd.exe"}, {""}} {
		if _, err := validateExecArgv(bad, "p", "server"); err == nil || !strings.HasPrefix(err.Error(), "p: ") {
			t.Errorf("validateExecArgv(%q) = %v, want error con prefijo", bad, err)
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

func TestFreeReviewersOnlyFromBase(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{"free_providers": true, "free_reviewers": true}`))
	if err != nil || !cfg.FreeReviewers || !cfg.FreeProviders {
		t.Fatalf("parse: %+v %v", cfg, err)
	}
	// free_providers no concede el permiso de revisar.
	if cfg, err := ParseProjectConfig([]byte(`{"free_providers": true}`)); err != nil || cfg.FreeReviewers {
		t.Fatalf("ausente debe ser false: %+v %v", cfg, err)
	}
	if _, err := ParseProjectConfig([]byte(`{"free_providers": true, "free_reviewers": "si"}`)); err == nil {
		t.Fatal("un valor no booleano debe rechazarse")
	}
	// Las banderas de la CLI (overrides) nunca conceden ni retiran el permiso.
	both := ProjectConfig{FreeProviders: true, FreeReviewers: true}
	for _, base := range []ProjectConfig{{}, {FreeProviders: true}} {
		merged, err := MergeProjectConfig(base, both)
		if err != nil || merged.FreeReviewers {
			t.Fatalf("override sobre %+v: %+v %v", base, merged, err)
		}
	}
	merged, err := MergeProjectConfig(both, ProjectConfig{Maturity: "beta"})
	if err != nil || !merged.FreeReviewers {
		t.Fatalf("base: %+v %v", merged, err)
	}
}

func TestFreeReviewersRequireFreeProviders(t *testing.T) {
	for _, raw := range []string{`{"free_reviewers": true}`, `{"free_providers": false, "free_reviewers": true}`} {
		if _, err := ParseProjectConfig([]byte(raw)); err == nil || !strings.Contains(err.Error(), "free_providers") {
			t.Errorf("%s debe ser un error que nombre free_providers: %v", raw, err)
		}
	}
	// Un free_providers de los overrides no completa el permiso de la base.
	if _, err := MergeProjectConfig(ProjectConfig{FreeReviewers: true}, ProjectConfig{FreeProviders: true}); err == nil {
		t.Error("la base sin free_providers debe seguir siendo un error")
	}
	if _, err := ParseProjectConfig([]byte(`{"free_reviewers": false}`)); err != nil {
		t.Errorf("false sin free_providers es válido: %v", err)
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

func TestParseProjectConfigIrisDefaults(t *testing.T) {
	raw := []byte(`{
		"iris": {
			"server": ["node", "demo/server.js"],
			"ready": "/salud",
			"screens": [
				{"name": "inicio", "path": "/", "files": ["web/index.html"]}
			]
		}
	}`)
	cfg, err := ParseProjectConfig(raw)
	if err != nil {
		t.Fatalf("ParseProjectConfig: %v", err)
	}
	if cfg.Iris == nil {
		t.Fatal("cfg.Iris es nil")
	}
	if got := cfg.Iris.StartTimeoutSeconds; got != 60 {
		t.Errorf("start_timeout_seconds = %d, want 60", got)
	}
	if len(cfg.Iris.Screens) != 1 {
		t.Fatalf("screens = %d, want 1", len(cfg.Iris.Screens))
	}
	s := cfg.Iris.Screens[0]
	if s.Width != 1440 || s.Height != 1000 {
		t.Errorf("width x height = %dx%d, want 1440x1000", s.Width, s.Height)
	}
	if s.Name != "inicio" || s.Path != "/" || len(s.Files) != 1 || s.Files[0] != "web/index.html" {
		t.Errorf("pantalla inesperada: %+v", s)
	}
	if cfg.Iris.Ready != "/salud" || len(cfg.Iris.Server) != 2 || cfg.Iris.Server[0] != "node" {
		t.Errorf("iris inesperado: %+v", cfg.Iris)
	}

	// Sin bloque iris, el campo queda nil.
	if cfg, err := ParseProjectConfig([]byte(`{"maturity":"beta"}`)); err != nil || cfg.Iris != nil {
		t.Fatalf("sin iris: %+v %v", cfg, err)
	}
}

func TestNormalizeIrisRejectsInvalidPathsAndNames(t *testing.T) {
	screen := func(name, path string, files ...string) IrisScreen {
		return IrisScreen{Name: name, Path: path, Files: files}
	}
	base := func() IrisConfig {
		return IrisConfig{
			Server:  []string{"node", "demo/server.js"},
			Ready:   "/salud",
			Screens: []IrisScreen{screen("inicio", "/", "web/index.html")},
		}
	}

	// El bloque base es válido; sin esto, la tabla no probaría nada.
	if _, err := normalizeAndValidateIris(base()); err != nil {
		t.Fatalf("bloque base debe aceptarse: %v", err)
	}
	for _, ok := range []func(*IrisConfig){
		func(c *IrisConfig) { c.Ready = "/" },
		func(c *IrisConfig) { c.Ready = "/api/salud?x=1" },
		func(c *IrisConfig) { c.Screens[0].Path = "/panel/ajustes#top" },
		func(c *IrisConfig) { c.Screens[0].Name = strings.Repeat("a", 60) },
		func(c *IrisConfig) { c.Screens[0].Name = "panel-2" },
		func(c *IrisConfig) {
			c.Screens = append(c.Screens, screen("ajustes", "/ajustes", "web/ajustes/**"))
		},
	} {
		c := base()
		ok(&c)
		if _, err := normalizeAndValidateIris(c); err != nil {
			t.Errorf("variante valida rechazada (%+v): %v", c, err)
		}
	}

	cases := []struct {
		name string
		mut  func(*IrisConfig)
	}{
		{"ready sin barra", func(c *IrisConfig) { c.Ready = "salud" }},
		{"ready vacio", func(c *IrisConfig) { c.Ready = "" }},
		{"ready con doble barra inicial", func(c *IrisConfig) { c.Ready = "//h/salud" }},
		{"ready con doble barra interna", func(c *IrisConfig) { c.Ready = "/a//b" }},
		{"ready con esquema y dominio", func(c *IrisConfig) { c.Ready = "http://h/x" }},
		{"path sin barra", func(c *IrisConfig) { c.Screens[0].Path = "inicio" }},
		{"path vacio", func(c *IrisConfig) { c.Screens[0].Path = "" }},
		{"path con doble barra inicial", func(c *IrisConfig) { c.Screens[0].Path = "//h/x" }},
		{"path con doble barra interna", func(c *IrisConfig) { c.Screens[0].Path = "/a//b" }},
		{"path con esquema y dominio", func(c *IrisConfig) { c.Screens[0].Path = "http://h/x" }},
		{"path con barra invertida", func(c *IrisConfig) { c.Screens[0].Path = `/a\b` }},
		{"path con espacio", func(c *IrisConfig) { c.Screens[0].Path = "/a b" }},
		{"name con mayusculas", func(c *IrisConfig) { c.Screens[0].Name = "Inicio" }},
		{"name de 61 caracteres", func(c *IrisConfig) { c.Screens[0].Name = strings.Repeat("a", 61) }},
		{"name vacio", func(c *IrisConfig) { c.Screens[0].Name = "" }},
		{"name con punto", func(c *IrisConfig) { c.Screens[0].Name = "a.b" }},
		{"name repetido", func(c *IrisConfig) {
			c.Screens = append(c.Screens, screen("inicio", "/otra", "web/otra.html"))
		}},
		{"files vacio", func(c *IrisConfig) { c.Screens[0].Files = []string{} }},
		{"files nil", func(c *IrisConfig) { c.Screens[0].Files = nil }},
		{"files con patron vacio", func(c *IrisConfig) { c.Screens[0].Files = []string{"  "} }},
		{"files con traversal", func(c *IrisConfig) { c.Screens[0].Files = []string{"../x.html"} }},
		{"screens vacio", func(c *IrisConfig) { c.Screens = []IrisScreen{} }},
		{"screens nil", func(c *IrisConfig) { c.Screens = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.mut(&c)
			if _, err := normalizeAndValidateIris(c); err == nil {
				t.Fatalf("debe dar error: %+v", c)
			}
			// También por la vía pública: ParseProjectConfig.
			raw, err := json.Marshal(ProjectConfig{Iris: &c})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseProjectConfig(raw); err == nil {
				t.Fatalf("ParseProjectConfig debe dar error: %s", raw)
			}
		})
	}
}

// El nombre de pantalla empieza por letra o número: el programa de captura
// tomaría "-inicio" por una opción.
func TestIrisScreenNameStartsWithLetterOrDigit(t *testing.T) {
	cfg := func(name string) IrisConfig {
		return IrisConfig{
			Server:  []string{"node", "demo/server.js"},
			Ready:   "/salud",
			Screens: []IrisScreen{{Name: name, Path: "/", Files: []string{"web/index.html"}}},
		}
	}
	for _, name := range []string{"inicio-2", "2-inicio", "a", "0", "inicio-", strings.Repeat("a", 60)} {
		if _, err := normalizeAndValidateIris(cfg(name)); err != nil {
			t.Errorf("name %q debe aceptarse: %v", name, err)
		}
	}
	for _, name := range []string{"-inicio", "-", "--", "-" + strings.Repeat("a", 59), "a" + strings.Repeat("b", 60)} {
		c := cfg(name)
		if _, err := normalizeAndValidateIris(c); err == nil {
			t.Errorf("name %q debe rechazarse", name)
		}
		raw, err := json.Marshal(ProjectConfig{Iris: &c})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseProjectConfig(raw); err == nil {
			t.Errorf("ParseProjectConfig debe rechazar name %q", name)
		}
	}
}

func TestNormalizeIrisServerAndNoScreen(t *testing.T) {
	base := func() IrisConfig {
		return IrisConfig{
			Server:  []string{"node", "demo/server.js"},
			Ready:   "/salud",
			Screens: []IrisScreen{{Name: "inicio", Path: "/", Files: []string{"web/index.html"}}},
		}
	}
	noScreen := func(reason string, files ...string) func(*IrisConfig) {
		return func(c *IrisConfig) {
			c.NoScreen = []IrisNoScreen{{Reason: reason, Files: files}}
		}
	}
	server := func(argv ...string) func(*IrisConfig) {
		return func(c *IrisConfig) { c.Server = argv }
	}

	valid := []struct {
		name string
		mut  func(*IrisConfig)
	}{
		{"base", func(*IrisConfig) {}},
		{"no_screen *.html", noScreen("plantillas de correo", "*.html")},
		{"no_screen *.*", noScreen("sin pantalla propia", "*.*")},
	}
	for _, tc := range valid {
		t.Run("acepta/"+tc.name, func(t *testing.T) {
			c := base()
			tc.mut(&c)
			out, err := normalizeAndValidateIris(c)
			if err != nil {
				t.Fatalf("debe aceptarse: %v", err)
			}
			if len(c.NoScreen) > 0 && (len(out.NoScreen) != 1 || out.NoScreen[0].Files[0] != c.NoScreen[0].Files[0] || out.NoScreen[0].Reason != c.NoScreen[0].Reason) {
				t.Fatalf("no_screen alterado: %+v", out.NoScreen)
			}
		})
	}

	invalid := []struct {
		name string
		mut  func(*IrisConfig)
	}{
		{"server vacio", server()},
		{"server nil", func(c *IrisConfig) { c.Server = nil }},
		{"server con ruta", server("/usr/bin/python")},
		{"server con espacio", server("py thon")},
		{"server sh -c", server("sh", "-c", "x")},
		{"server bash", server("bash")},
		{"server cmd.exe", server("cmd.exe")},
		{"no_screen reason vacio", noScreen("", "web/correo.html")},
		{"no_screen reason en blanco", noScreen("   ", "web/correo.html")},
		{"no_screen files vacio", noScreen("motivo")},
		{"no_screen *", noScreen("motivo", "*")},
		{"no_screen **/*", noScreen("motivo", "**/*")},
		{"no_screen punto", noScreen("motivo", ".")},
		{"no_screen barra", noScreen("motivo", "/")},
		{"no_screen patron vacio", noScreen("motivo", "  ")},
	}
	for _, tc := range invalid {
		t.Run("rechaza/"+tc.name, func(t *testing.T) {
			c := base()
			tc.mut(&c)
			if _, err := normalizeAndValidateIris(c); err == nil {
				t.Fatalf("debe dar error: %+v", c)
			}
			raw, err := json.Marshal(ProjectConfig{Iris: &c})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ParseProjectConfig(raw); err == nil {
				t.Fatalf("ParseProjectConfig debe dar error: %s", raw)
			}
		})
	}
}

func TestParseProjectConfigIrisLimits(t *testing.T) {
	block := func(screen string, timeout string) []byte {
		return []byte(`{"iris": {"server": ["node", "s.js"], "ready": "/", ` + timeout +
			`"screens": [{"name": "inicio", "path": "/", "files": ["a.html"]` + screen + `}]}}`)
	}
	valid := []struct{ screen, timeout string }{
		{`, "width": 200, "height": 200`, `"start_timeout_seconds": 1, `},
		{`, "width": 4000, "height": 4000`, `"start_timeout_seconds": 300, `},
	}
	for _, v := range valid {
		if _, err := ParseProjectConfig(block(v.screen, v.timeout)); err != nil {
			t.Errorf("%q %q debe aceptarse: %v", v.screen, v.timeout, err)
		}
	}
	invalid := []struct{ screen, timeout string }{
		{`, "width": 199`, ``},
		{`, "width": 4001`, ``},
		{`, "height": 199`, ``},
		{`, "height": 4001`, ``},
		{`, "width": -1`, ``},
		{``, `"start_timeout_seconds": 301, `},
		{``, `"start_timeout_seconds": -1, `},
	}
	for _, v := range invalid {
		if _, err := ParseProjectConfig(block(v.screen, v.timeout)); err == nil {
			t.Errorf("%q %q debe rechazarse", v.screen, v.timeout)
		}
	}
}

func TestMergeProjectConfigIrisFromBase(t *testing.T) {
	base, err := ParseProjectConfig([]byte(`{"iris": {"server": ["node", "s.js"], "ready": "/salud",
		"screens": [{"name": "inicio", "path": "/", "files": ["web/index.html"]}],
		"no_screen": [{"files": ["web/correo/*.html"], "reason": "plantillas de correo"}]}}`))
	if err != nil {
		t.Fatalf("base: %v", err)
	}
	if base.Iris == nil {
		t.Fatal("la base debe tener iris")
	}
	marshal := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := marshal(base.Iris)

	otherScreen := &IrisConfig{
		Server: []string{"python3", "otro.py"}, Ready: "/", StartTimeoutSeconds: 5,
		Screens: []IrisScreen{{Name: "ajustes", Path: "/ajustes", Width: 800, Height: 600, Files: []string{"web/ajustes.html"}}},
	}
	extraNoScreen := cloneIris(base.Iris)
	extraNoScreen.NoScreen = append(extraNoScreen.NoScreen, IrisNoScreen{Files: []string{"web/*.html"}, Reason: "todo eximido"})

	cases := []struct {
		name string
		ov   *IrisConfig
	}{
		{"rama-sin-iris", nil},
		{"rama-con-otra-pantalla", otherScreen},
		{"rama-con-no-screen-extra", extraNoScreen},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, err := MergeProjectConfig(base, ProjectConfig{Iris: tc.ov})
			if err != nil {
				t.Fatalf("MergeProjectConfig: %v", err)
			}
			if merged.Iris == nil {
				t.Fatal("el resultado debe conservar el iris de la base")
			}
			if got := marshal(merged.Iris); got != want {
				t.Fatalf("iris fusionado = %s; quiero el de la base %s", got, want)
			}
			if merged.Iris == base.Iris {
				t.Fatal("MergeProjectConfig devuelve el mismo puntero que la base; debe ser una copia profunda")
			}
			// Mutar el resultado no debe alterar la base.
			merged.Iris.Server[0] = "mutado"
			merged.Iris.Ready = "/mutado"
			merged.Iris.Screens[0].Name = "mutado"
			merged.Iris.Screens[0].Files[0] = "mutado.html"
			merged.Iris.NoScreen[0].Files[0] = "mutado/*.html"
			merged.Iris.NoScreen[0].Reason = "mutado"
			if got := marshal(base.Iris); got != want {
				t.Fatalf("mutar el resultado cambió la base: %s", got)
			}
		})
	}

	t.Run("base-sin-iris", func(t *testing.T) {
		merged, err := MergeProjectConfig(ProjectConfig{}, ProjectConfig{Iris: otherScreen})
		if err != nil {
			t.Fatalf("MergeProjectConfig: %v", err)
		}
		if merged.Iris != nil {
			t.Fatalf("la rama no debe activar iris si la base no lo tiene: %s", marshal(merged.Iris))
		}
	})
}
