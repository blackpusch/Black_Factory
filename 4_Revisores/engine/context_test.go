package reviewers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"blackfactory/builder/buildtest"
)

// El paquete muestra la función completa alrededor de cada cambio (git diff
// -W), pero G4, el tamaño y las señales siguen midiendo el diff plano.
func TestPacketFunctionContext(t *testing.T) {
	t.Parallel()
	var body strings.Builder
	body.WriteString("package src\n\nfunc Larga() int {\n\tx := 0\n")
	for i := 0; i < 12; i++ {
		body.WriteString("\tx++ // paso\n")
	}
	body.WriteString("\treturn x\n}\n\nfunc Otra() {}\n")
	orig := body.String()
	changed := strings.Replace(orig, "\treturn x\n", "\treturn x + 1\n", 1)
	b := buildtest.Built(t, buildtest.Options{
		InitFiles: map[string]string{"src/a.go": orig},
		Files:     map[string]string{"src/z.go": "package src\n"},
		Covers:    []string{"src/"},
	})
	// Cambio sin commitear en un archivo que ya existía en la base.
	if err := os.WriteFile(filepath.Join(b.Worktree, "src", "a.go"), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(b.TaskDir, "review", "packet.md"))
	if !strings.Contains(string(md), " func Larga() int {") || !strings.Contains(string(md), "git diff -W") {
		t.Fatalf("falta el contexto de función:\n%s", md)
	}
	plain, err := git(b.Worktree, "diff", "--no-renames", p.Base)
	if err != nil {
		t.Fatal(err)
	}
	if p.DiffBytes != len(plain) {
		t.Fatalf("el tamaño debe medirse sobre el diff plano: %d vs %d", p.DiffBytes, len(plain))
	}
	// Por encima del límite, o sin worktree, se usa el diff plano.
	if got := functionContextDiff(PacketInfo{}, "plano"); got != "plano" {
		t.Fatalf("sin worktree: %q", got)
	}
}
