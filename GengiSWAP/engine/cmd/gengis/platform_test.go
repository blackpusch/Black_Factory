package main

import (
	"path/filepath"
	"runtime"
)

// containsCmd devuelve un comando de verificación portable que termina con
// código 0 si relPath contiene word y distinto de 0 en caso contrario.
func containsCmd(word, relPath string) string {
	if runtime.GOOS == "windows" {
		return "findstr " + word + " " + filepath.FromSlash(relPath)
	}
	return "grep -q " + word + " " + relPath
}
