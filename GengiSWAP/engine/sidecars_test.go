package ring

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeSidecarSuffix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{".uid", ".uid"},
		{"*.uid", ".uid"},
		{"  `*.import` ", ".import"},
		{".gd.uid", ".gd.uid"},
		{"", ""},
		{"*", ""},
		{".", ""},
		{"uid", ""},
		{"dir/.uid", ""},
		{"*.tmp*", ""},
	}
	for _, tc := range cases {
		if got := NormalizeSidecarSuffix(tc.in); got != tc.want {
			t.Errorf("NormalizeSidecarSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestScopeAllowsWithSidecarsAndChunkNarrowing(t *testing.T) {
	task := Scope{
		CanModify: []string{"client/scripts/", "assets/icon.png"},
		ReadOnly:  []string{"client/scripts/locked.gd"},
		Forbidden: []string{"client/scripts/secret.gd", "client/scripts/blocked.gd.uid"},
		Sidecars:  []string{"*.uid", ".import"},
	}

	// Direct and task-level sidecar allowance.
	if !task.Allows("client/scripts/hero.gd") {
		t.Fatal("expected hero.gd to be allowed")
	}
	if !task.AllowsWithSidecars("client/scripts/hero.gd.uid") {
		t.Fatal("expected hero.gd.uid to be allowed via *.uid sidecar")
	}
	if !task.Allows("assets/icon.png.import") {
		t.Fatal("expected icon.png.import to be allowed via .import sidecar")
	}

	// Traversal, empty base, and forbidden/read-only blocking.
	for _, denied := range []string{
		"",
		".",
		"..",
		"../hero.gd.uid",
		".uid",
		"other/.uid",
		"client/scripts/secret.gd",
		"client/scripts/blocked.gd.uid",
		"client/scripts/locked.gd",
		"other/foo.gd.uid",
	} {
		if task.Allows(denied) {
			t.Errorf("expected %q to be denied by task scope", denied)
		}
	}

	// Base in Forbidden/ReadOnly blocks its sidecar when CanModify is exact.
	exactTask := Scope{
		CanModify: []string{"client/scripts/secret.gd", "client/scripts/locked.gd", "client/scripts/hero.gd"},
		ReadOnly:  []string{"client/scripts/locked.gd"},
		Forbidden: []string{"client/scripts/secret.gd"},
		Sidecars:  []string{".uid"},
	}
	if exactTask.Allows("client/scripts/secret.gd.uid") {
		t.Error("expected secret.gd.uid to be blocked because base is in Forbidden")
	}
	if exactTask.Allows("client/scripts/locked.gd.uid") {
		t.Error("expected locked.gd.uid to be blocked because base is in ReadOnly")
	}
	if !exactTask.Allows("client/scripts/hero.gd.uid") {
		t.Error("expected hero.gd.uid to be allowed when base is in CanModify")
	}

	// Narrowed chunk: chunk.CanModify restricts to hero.gd, sidecar hero.gd.uid must pass.
	chunk := Scope{
		CanModify: []string{"client/scripts/hero.gd"},
		ReadOnly:  []string{"client/scripts/ro.gd.uid"},
		Forbidden: []string{"client/scripts/fb.gd"},
	}
	if !AllowsInChunk(task, chunk, "client/scripts/hero.gd.uid") {
		t.Error("expected hero.gd.uid to be allowed in narrowed chunk")
	}
	if AllowsInChunk(task, chunk, "client/scripts/other.gd.uid") {
		t.Error("expected other.gd.uid to be denied by narrowed chunk")
	}
	if AllowsInChunk(task, chunk, "client/scripts/ro.gd.uid") {
		t.Error("expected ro.gd.uid to be denied by chunk ReadOnly")
	}
	if AllowsInChunk(task, Scope{CanModify: []string{"client/scripts/fb.gd"}, Forbidden: []string{"client/scripts/fb.gd"}}, "client/scripts/fb.gd.uid") {
		t.Error("expected fb.gd.uid to be denied when base is in chunk Forbidden")
	}

	violations := scopeViolations(task, chunk, []string{
		"client/scripts/hero.gd",
		"client/scripts/hero.gd.uid",
		"client/scripts/other.gd.uid",
	})
	if !slices.Equal(violations, []string{"client/scripts/other.gd.uid"}) {
		t.Fatalf("scopeViolations = %v, want [client/scripts/other.gd.uid]", violations)
	}
}

func TestScopeIsIgnoredGenerated(t *testing.T) {
	sc := Scope{
		IgnoreGenerated: []string{".godot/**", "*.tmp", ".DS_Store", "build/*.log"},
	}

	for _, ignored := range []string{
		".godot/uid_cache.bin",
		".godot/imported/hero.ctex",
		"scratch.tmp",
		"client/sub/scratch.tmp",
		".DS_Store",
		"client/assets/.DS_Store",
		"build/out.log",
	} {
		if !sc.IsIgnoredGenerated(ignored) {
			t.Errorf("IsIgnoredGenerated(%q) = false, want true", ignored)
		}
	}

	for _, kept := range []string{
		"",
		".",
		"..",
		"../.DS_Store",
		"a/../../scratch.tmp",
		"/tmp/.DS_Store",
		"client/scripts/hero.gd",
		"client/scripts/hero.gd.uid",
		"build/sub/out.log",
	} {
		if sc.IsIgnoredGenerated(kept) {
			t.Errorf("IsIgnoredGenerated(%q) = true, want false", kept)
		}
	}
}

func TestScopeJSONBackwardsCompatibility(t *testing.T) {
	legacy := `{"can_modify":["a.go"],"read_only":[],"forbidden":[]}`
	var sc Scope
	if err := json.Unmarshal([]byte(legacy), &sc); err != nil {
		t.Fatalf("unmarshal legacy scope: %v", err)
	}
	if len(sc.Sidecars) != 0 || len(sc.IgnoreGenerated) != 0 {
		t.Fatalf("expected empty sidecars/ignore_generated, got %+v", sc)
	}
	b, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal legacy scope: %v", err)
	}
	if strings.Contains(string(b), "sidecars") || strings.Contains(string(b), "ignore_generated") {
		t.Fatalf("expected omitempty on empty fields, got %s", b)
	}
}

func TestBridgeScopeRoundTripAndCompatibility(t *testing.T) {
	dir := t.TempDir()
	chunksDir := filepath.Join(dir, "chunks")
	if err := os.MkdirAll(chunksDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sc := Scope{
		CanModify:       []string{"client/scripts/hero.gd"},
		ReadOnly:        []string{"docs"},
		Forbidden:       []string{".env"},
		Sidecars:        []string{".uid", ".import"},
		IgnoreGenerated: []string{".godot/**", "*.tmp", ".DS_Store"},
	}

	indexContent := "# Tarea: T1\n\n## Objetivo\nProbar sidecars.\n\n" + FormatScopeSection(sc)
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(indexContent), 0o644); err != nil {
		t.Fatal(err)
	}
	chunkContent := "# Chunk 1\n- **Spec:** Hacer cambio\n- **Criterios de aceptación:** Pasa test\n- **Comandos de verificación:** `echo ok`\n- **Prueba de que puede fallar:** Sin cambio falla\n"
	if err := os.WriteFile(filepath.Join(chunksDir, "01.md"), []byte(chunkContent), 0o644); err != nil {
		t.Fatal(err)
	}

	_, parsedScope, _, _, err := ParseTaskFromDir(dir)
	if err != nil {
		t.Fatalf("ParseTaskFromDir: %v", err)
	}
	if !slices.Equal(parsedScope.CanModify, sc.CanModify) ||
		!slices.Equal(parsedScope.ReadOnly, sc.ReadOnly) ||
		!slices.Equal(parsedScope.Forbidden, sc.Forbidden) ||
		!slices.Equal(parsedScope.Sidecars, sc.Sidecars) ||
		!slices.Equal(parsedScope.IgnoreGenerated, sc.IgnoreGenerated) {
		t.Fatalf("round-trip mismatch:\n got: %+v\nwant: %+v", parsedScope, sc)
	}

	// Legacy scope without Sidecars or IgnoreGenerated must not emit those lines.
	legacyScope := Scope{CanModify: []string{"main.go"}}
	formattedLegacy := FormatScopeSection(legacyScope)
	if strings.Contains(formattedLegacy, "Sidecars") || strings.Contains(formattedLegacy, "Ignorar generados") {
		t.Fatalf("unexpected sidecars/ignore lines in legacy format:\n%s", formattedLegacy)
	}
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	if err := os.MkdirAll(filepath.Join(repo, "client", "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "client", "scripts", "hero.gd"), []byte("extends Node\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "init")
	return repo
}

func setupBridgeTaskForRepo(t *testing.T, repo string, sc Scope) CLIConfig {
	t.Helper()
	gengisRoot := t.TempDir()
	taskDir := filepath.Join(gengisRoot, "tasks", "t-sidecar")
	chunksDir := filepath.Join(taskDir, "chunks")
	if err := os.MkdirAll(chunksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexMD := "# Tarea: t-sidecar\n\n## Directorio de destino\n- **Repositorio destino:** `" + repo + "`\n\n## Objetivo\nProbar sidecars.\n\n" + FormatScopeSection(sc)
	if err := os.WriteFile(filepath.Join(taskDir, "index.md"), []byte(indexMD), 0o644); err != nil {
		t.Fatal(err)
	}
	chunkMD := "# Chunk 01\n- **Spec:** Actualizar hero\n- **Criterios de aceptación:** Pasa\n- **Comandos de verificación:** `git status --porcelain`\n- **Prueba de que puede fallar:** Si hay sucios falla\n- **Comprobación roja:** `ninguna — prueba de integración de CheckChunk`\n- **Puede modificar:** `client/scripts/hero.gd`\n"
	if err := os.WriteFile(filepath.Join(chunksDir, "01.md"), []byte(chunkMD), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := CLIConfig{
		GengisRoot: gengisRoot,
		TaskDir:    taskDir,
		In:         strings.NewReader("s\n"),
		Out:        &bytes.Buffer{},
		Now:        func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
	}
	if err := PlanTask(context.Background(), cfg); err != nil {
		t.Fatalf("PlanTask: %v", err)
	}
	return cfg
}

func TestCheckChunk_SidecarsCommittedAndIgnoreGeneratedCleaned(t *testing.T) {
	repo := initTempGitRepo(t)
	cfg := setupBridgeTaskForRepo(t, repo, Scope{
		CanModify:       []string{"client/scripts/hero.gd"},
		Sidecars:        []string{".uid"},
		IgnoreGenerated: []string{".godot/**", "*.tmp", ".DS_Store"},
	})

	// Simulate Chef edits + sidecar + ephemeral generated artifacts.
	if err := os.WriteFile(filepath.Join(repo, "client", "scripts", "hero.gd"), []byte("extends Node2D\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "client", "scripts", "hero.gd.uid"), []byte("uid://abc123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".godot"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".godot", "uid_cache.bin"), []byte("cache"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "scratch.tmp"), []byte("tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "client", ".DS_Store"), []byte("ds"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CheckChunk(context.Background(), cfg); err != nil {
		t.Fatalf("CheckChunk: %v", err)
	}

	st, err := cfg.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	att := st.Chunks[0].Attempts[0]
	if !att.QAPassed {
		t.Fatalf("expected QA PASS, got FAIL (notes=%q, violations=%v)", att.QANotes, att.ScopeViolations)
	}
	if len(att.ScopeViolations) != 0 {
		t.Fatalf("expected 0 scope violations, got %v", att.ScopeViolations)
	}
	if !slices.Contains(att.ChangedFiles, "client/scripts/hero.gd") || !slices.Contains(att.ChangedFiles, "client/scripts/hero.gd.uid") {
		t.Fatalf("expected hero.gd and hero.gd.uid in ChangedFiles, got %v", att.ChangedFiles)
	}
	for _, ignored := range []string{".godot/uid_cache.bin", "scratch.tmp", "client/.DS_Store"} {
		if slices.Contains(att.ChangedFiles, ignored) {
			t.Errorf("ignored file %q should not be in ChangedFiles", ignored)
		}
	}

	// Empty .godot directory and ignored files must be removed from worktree.
	if _, err := os.Stat(filepath.Join(repo, ".godot")); !os.IsNotExist(err) {
		t.Errorf("expected empty .godot directory to be removed, stat err=%v", err)
	}

	// git status --porcelain must be completely clean.
	statusOut, err := exec.Command("git", "-C", repo, "status", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("expected clean git status, got:\n%s", statusOut)
	}

	// Verify both hero.gd and hero.gd.uid are in the delivery commit.
	showOut, err := exec.Command("git", "-C", repo, "show", "--name-only", "--format=", att.CommitRef).CombinedOutput()
	if err != nil {
		t.Fatalf("git show: %v", err)
	}
	committed := string(showOut)
	if !strings.Contains(committed, "client/scripts/hero.gd\n") || !strings.Contains(committed, "client/scripts/hero.gd.uid\n") {
		t.Fatalf("expected hero.gd and hero.gd.uid in commit %s, got:\n%s", att.CommitRef, committed)
	}
}

func TestCheckChunk_TrackedIgnoreGeneratedIsPreservedAndChecked(t *testing.T) {
	repo := initTempGitRepo(t)
	// Commit .godot/uid_cache.bin in BaseRef so it is tracked.
	if err := os.MkdirAll(filepath.Join(repo, ".godot"), 0o755); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(repo, ".godot", "uid_cache.bin")
	if err := os.WriteFile(cachePath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", ".godot/uid_cache.bin"},
		{"commit", "-m", "track cache"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	cfg := setupBridgeTaskForRepo(t, repo, Scope{
		CanModify:       []string{"client/scripts/hero.gd"},
		IgnoreGenerated: []string{".godot/**"},
	})

	// Modify the already-tracked .godot/uid_cache.bin.
	if err := os.WriteFile(cachePath, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckChunk(context.Background(), cfg); err != nil {
		t.Fatalf("CheckChunk: %v", err)
	}

	st, err := cfg.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	att := st.Chunks[0].Attempts[0]
	if att.QAPassed {
		t.Fatal("expected QA FAIL when tracked file matching IgnoreGenerated is modified outside CanModify")
	}
	if !slices.Contains(att.ScopeViolations, ".godot/uid_cache.bin") {
		t.Fatalf("expected .godot/uid_cache.bin in ScopeViolations, got %v", att.ScopeViolations)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("tracked file should NOT be deleted from worktree: %v", err)
	}
}

func TestRemoveUntrackedIgnoredFile_RejectsSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.tmp")
	if err := os.WriteFile(secret, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".godot")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	err := removeUntrackedIgnoredFile(root, ".godot/secret.tmp")
	if err == nil {
		t.Fatal("expected error when traversing symlink in worktree")
	}
	if _, statErr := os.Stat(secret); statErr != nil {
		t.Fatalf("outside file must not be deleted: %v", statErr)
	}
}
