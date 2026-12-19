package bfcore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupTestRepoTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	dirs := []string{
		"client/addons",
		"client/assets",
		"client/scenes",
		"client/scripts/net",
		"client/shaders",
		"client/test",
		"client/tools",
		"server/match",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	files := []string{
		"go.mod",
		"client/test/helper.gd",
		"client/scripts/net/lobby.gd",
		"server/match/room.go",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(f)), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestValidateRepoCoverPaths_ValidCases(t *testing.T) {
	root := setupTestRepoTree(t)

	valid := []string{
		"client/test/",                 // directorio existente con barra
		"client/test",                  // directorio existente sin barra
		"client/test/helper.gd",        // archivo existente
		"main.go",                      // archivo nuevo en raiz
		"client/test/new_test.gd",      // archivo nuevo en dir existente
		"client/scripts/world/item.gd", // archivo nuevo con 1 nivel de subdir nuevo bajo padre existente
		"Makefile",                     // nombre estandar sin extension en raiz
		"server/match/Dockerfile",      // nombre estandar sin extension en dir existente
		"server/match/sub/Containerfile",
	}

	issues := ValidateRepoCoverPaths(root, valid)
	if len(issues) != 0 {
		t.Fatalf("expected no issues, got:\n%s", FormatRepoPathIssues(issues))
	}
}

func TestValidateRepoCoverPaths_RejectsInventedDirsAndSuggestsRealSiblings(t *testing.T) {
	root := setupTestRepoTree(t)

	issues := ValidateRepoCoverPaths(root, []string{
		"client/tests/",
		"client/scripts/online/",
		"client/tests",          // Caso B: sin barra final y sin extension
		"client/scripts/online", // Caso B: sin barra final y sin extension
	})

	if len(issues) != 4 {
		t.Fatalf("expected 4 issues, got %d:\n%s", len(issues), FormatRepoPathIssues(issues))
	}

	if issues[0].NearestDir != "client/" {
		t.Errorf("issue[0].NearestDir = %q, want %q", issues[0].NearestDir, "client/")
	}
	if !strings.Contains(issues[0].String(), "test/") {
		t.Errorf("issue[0] should suggest 'test/', got: %s", issues[0].String())
	}

	if issues[1].NearestDir != "client/scripts/" {
		t.Errorf("issue[1].NearestDir = %q, want %q", issues[1].NearestDir, "client/scripts/")
	}
	if !strings.Contains(issues[1].String(), "net/") {
		t.Errorf("issue[1] should suggest 'net/', got: %s", issues[1].String())
	}
}

func TestValidateRepoCoverPaths_FileWithTrailingSlashAndDeepMissing(t *testing.T) {
	root := setupTestRepoTree(t)

	issues := ValidateRepoCoverPaths(root, []string{
		"client/test/helper.gd/",          // archivo existente con barra final
		"client/scripts/a/b/portal.gd",    // 2 niveles de subdirectorio inexistente
		"newtop/portal.go",                // 1 nivel nuevo directo en raiz (grandparent == ".")
		"client/test/helper.gd/nested.gd", // padre es un archivo regular
	})

	if len(issues) != 4 {
		t.Fatalf("expected 4 issues, got %d:\n%s", len(issues), FormatRepoPathIssues(issues))
	}
	if !strings.Contains(issues[0].Reason, "es un archivo") {
		t.Errorf("expected file-with-slash reason, got: %s", issues[0].Reason)
	}
}

func TestValidateRepoCoverPaths_RejectsUnsafePaths(t *testing.T) {
	root := setupTestRepoTree(t)

	issues := ValidateRepoCoverPaths(root, []string{
		"",
		"../outside.go",
		"/etc/passwd",
		"client/*.gd",
		"client/test/?.gd",
	})

	if len(issues) != 5 {
		t.Fatalf("expected 5 issues, got %d:\n%s", len(issues), FormatRepoPathIssues(issues))
	}
}

func TestValidateRepoCoverPaths_CapsSuggestionsAt15(t *testing.T) {
	root := t.TempDir()
	manyDir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(manyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if err := os.MkdirAll(filepath.Join(manyDir, fmt.Sprintf("mod%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	issues := ValidateRepoCoverPaths(root, []string{"pkg/missing/"})
	if len(issues) != 1 {
		t.Fatalf("expected 1 issue, got %d", len(issues))
	}
	if len(issues[0].Available) != 15 {
		t.Fatalf("expected 15 capped suggestions, got %d (%v)", len(issues[0].Available), issues[0].Available)
	}
}

// Un directorio nuevo sigue rechazándose (atrapa inventados como «client/tests/»),
// pero si su padre existe el motivo explica cómo listar un paquete nuevo; un
// archivo nuevo con extensión en ese directorio sí es válido.
func TestValidateRepoCoverPaths_NewDirHintsFiles(t *testing.T) {
	root := setupTestRepoTree(t)

	issues := ValidateRepoCoverPaths(root, []string{"client/store/", "client/nope/deep/"})
	if len(issues) != 2 {
		t.Fatalf("expected 2 issues, got %d:\n%s", len(issues), FormatRepoPathIssues(issues))
	}
	if want := "«client/store/archivo.ext»"; !strings.Contains(issues[0].String(), want) || issues[0].Hint == "" {
		t.Errorf("issue[0] should hint %s, got: %s", want, issues[0].String())
	}
	if issues[1].Hint != "" {
		t.Errorf("issue[1] has no existing parent and must not hint, got: %s", issues[1].Hint)
	}
	if got := ValidateRepoCoverPaths(root, []string{"client/store/progress.gd"}); len(got) != 0 {
		t.Fatalf("a new file in a new dir under an existing one must pass, got:\n%s", FormatRepoPathIssues(got))
	}
}
