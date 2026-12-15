package orchestrator

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"

	ring "gengiswap/ring"
)

const durationToken = `[0-9]+(?:\.[0-9]+)?(?:ms|s|m)`

var trailingDuration = regexp.MustCompile(`(?:^| )` + durationToken + `$| *\(` + durationToken + `\)$`)

func normalizedFailures(ev ring.Evidence) []string {
	var lines []string
	for _, raw := range ev.Failures {
		line := strings.Join(strings.Fields(raw), " ")
		if line = trailingDuration.ReplaceAllString(line, ""); line != "" {
			lines = append(lines, line)
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines)
}

func comparableFailure(ev ring.Evidence) bool {
	return ev.ExitCode != 0 && !strings.Contains(ev.Output, ring.TimeoutMarker)
}

// failureFingerprint devuelve "" cuando QA no dejó evidencia que comparar.
func failureFingerprint(att ring.Attempt) string {
	var parts []string
	for _, path := range att.ScopeViolations {
		parts = append(parts, fmt.Sprintf("scope %q", path))
	}
	for _, ev := range att.Evidence {
		if comparableFailure(ev) {
			parts = append(parts, fmt.Sprintf("command %q %d %q", ev.Command, ev.ExitCode, normalizedFailures(ev)))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Sort(parts)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}

const repeatedFailurePrefix = "bf: mismo fallo que el intento anterior"

// BCSX-R13: Reintento idéntico con ABORT
func repeatedFailureNote(c ring.Chunk, att ring.Attempt) string {
	if len(c.Attempts) < 2 {
		return ""
	}
	prev := c.Attempts[len(c.Attempts)-2]
	if prev.QAPassed && len(prev.ScopeViolations) == 0 {
		return ""
	}
	if fp := failureFingerprint(att); fp == "" || fp != failureFingerprint(prev) {
		return ""
	}
	var details []string
	for _, ev := range att.Evidence {
		if !comparableFailure(ev) {
			continue
		}
		lines := normalizedFailures(ev)
		if len(lines) == 0 {
			lines = []string{fmt.Sprintf("%s (salida %d)", ev.Command, ev.ExitCode)}
		}
		details = append(details, lines...)
	}
	for _, path := range att.ScopeViolations {
		details = append(details, "fuera de alcance: "+path)
	}
	slices.Sort(details)
	details = slices.Compact(details)
	summary := strings.Join(details[:min(3, len(details))], " | ")
	return repeatedFailurePrefix + " (" + strings.Join(strings.Fields(summary), " ") + "); no se reintenta: revisa el pedido o las pruebas"
}
