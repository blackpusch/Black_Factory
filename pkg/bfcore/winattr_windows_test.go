//go:build windows

package bfcore

import "syscall"

// winReparseSys devuelve un Sys() con FILE_ATTRIBUTE_REPARSE_POINT (0x400).
func winReparseSys() any { return &syscall.Win32FileAttributeData{FileAttributes: 0x00000400} }
