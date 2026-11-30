//go:build unix

package bfcore

import (
	"os"
	"syscall"
)

// ownedByRoot indica si el propio enlace (Lstat) pertenece a root. Un usuario
// sin privilegios no puede crear ni modificar un enlace de root, así que los
// enlaces del sistema (/var, /tmp y /etc en macOS) son de confianza.
func ownedByRoot(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
