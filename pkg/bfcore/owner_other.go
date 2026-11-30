//go:build !unix && !windows

package bfcore

import "os"

// ownedByRoot no puede determinarse fuera de Unix: ningún enlace es de confianza.
func ownedByRoot(os.FileInfo) bool { return false }
