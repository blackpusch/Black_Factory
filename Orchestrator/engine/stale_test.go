package orchestrator

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStaleBinaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(rel string, mod time.Time) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	old, mid, now := time.Now().Add(-3*time.Hour), time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
	// gate: binario más viejo que una dependencia local (pkg/core vía replace).
	write("Gate/engine/go.mod", old)
	if err := os.WriteFile(filepath.Join(root, "Gate/engine/go.mod"), []byte("module g\n\nreplace core => ../../pkg/core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(filepath.Join(root, "Gate/engine/go.mod"), old, old)
	write("Gate/engine/cmd/gate/main.go", old)
	write("pkg/core/core.go", now)
	write("Gate/gate", mid)
	// review: al día; una prueba más nueva no cuenta.
	write("Review/engine/cmd/review/main.go", old)
	write("Review/engine/x_test.go", now)
	write("Review/review", mid)
	// spec: sin binario compilado → no se informa.
	write("Spec/engine/cmd/spec/main.go", now)

	got := StaleBinaries(root)
	if len(got) != 1 || got[0].Binary != "Gate/gate" || got[0].Source != "pkg/core/core.go" {
		t.Fatalf("StaleBinaries = %+v", got)
	}
}
