package buildtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	builder "blackfactory/builder"
)

func TestBuiltIsComplete(t *testing.T) {
	b := New(t, Options{Files: map[string]string{"docs/guia.md": "# Guía\n"}, Covers: []string{"docs/"}})
	if c, _ := builder.Completion(b.TaskDir); c.Complete {
		t.Fatal("sin construir no puede estar completa")
	}
	b.Finish(t)
	if c, err := builder.Completion(b.TaskDir); err != nil || !c.Complete {
		t.Fatalf("%+v %v", c, err)
	}
}

func missing(t *testing.T, dir string) string {
	t.Helper()
	c, err := builder.Completion(dir)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(c.Missing, "\n")
}

func TestPostRingChangesNeedReverify(t *testing.T) {
	b := Built(t, Options{Files: map[string]string{"src/a.txt": "a\n"}, Covers: []string{"src/"}})
	// Cambio sin commitear: sin evidencia.
	os.WriteFile(filepath.Join(b.Worktree, "src", "a.txt"), []byte("b\n"), 0o644)
	if m := missing(t, b.TaskDir); !strings.Contains(m, "sin commitear") {
		t.Fatalf("un cambio sin commitear debe impedir la aprobación: %q", m)
	}
	if _, _, err := builder.Reverify(b.TaskDir, Now); err == nil {
		t.Fatal("reverify con cambios sin commitear debe fallar")
	}
	// Commit manual (corrección de un REWORK): exige reverify.
	git(t, b.Worktree, "commit", "-qam", "fix")
	if m := missing(t, b.TaskDir); !strings.Contains(m, "sin reverificar") {
		t.Fatalf("un commit posterior a gengis debe exigir reverify: %q", m)
	}
	rv, _, err := builder.Reverify(b.TaskDir, Now)
	if err != nil || !rv.Passed || len(rv.Results) != 2 {
		t.Fatalf("%+v %v", rv, err)
	}
	if m := missing(t, b.TaskDir); m != "" {
		t.Fatalf("tras reverify debe estar completa: %q", m)
	}
	// Otro commit invalida la reverificación; si falla, se indica el comando.
	git(t, b.Worktree, "rm", "-q", "src/a.txt")
	git(t, b.Worktree, "commit", "-qm", "rompe")
	if m := missing(t, b.TaskDir); !strings.Contains(m, "otro commit") {
		t.Fatalf("la reverificación debe quedar ligada a su commit: %q", m)
	}
	if rv, _, err := builder.Reverify(b.TaskDir, Now); err != nil || rv.Passed {
		t.Fatalf("debía fallar: %+v %v", rv, err)
	}
	if m := missing(t, b.TaskDir); !strings.Contains(m, "git ls-files --error-unmatch src/a.txt` salió con código") {
		t.Fatalf("debe indicar el comando que falla: %q", m)
	}

}
