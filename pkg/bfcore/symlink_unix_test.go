//go:build unix

package bfcore

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Un enlace creado por el usuario se rechaza en cualquier punto de la cadena;
// solo los enlaces propiedad de root (los del sistema) son de confianza.
func TestUserSymlinkRejectedRootSymlinkTrusted(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(link, "doc.json")
	for _, root := range []string{"", base} {
		if err := CheckNoReparseChain(root, target); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("root=%q: un enlace del usuario debe rechazarse: %v", root, err)
		}
		if err := CheckNoReparseUpToNearestExisting(root, filepath.Join(link, "x", "y.json")); !errors.Is(err, ErrReparsePoint) {
			t.Errorf("root=%q: un enlace del usuario debe rechazarse (ancestro existente): %v", root, err)
		}
	}

	// Enlace del sistema: /var en macOS es un enlace de root a /private/var.
	fi, err := os.Lstat("/var")
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Skip("/var no es un enlace simbólico en este sistema")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		t.Skip("/var no pertenece a root")
	}
	if err := CheckNoReparseChain("", "/var/no-existe/x.json"); err != nil {
		t.Fatalf("un enlace del sistema propiedad de root debe aceptarse: %v", err)
	}
}
