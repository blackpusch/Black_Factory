//go:build !windows

package bfcore

// winReparseSys no aplica fuera de Windows (no hay atributos Win32).
func winReparseSys() any { return nil }
