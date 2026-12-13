package orchestrator

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	ring "gengiswap/ring"
)

const formatterTimeout = 60 * time.Second

type gitStatusEntry struct {
	xy      string
	path    string
	oldPath string
}

// parseGitStatusZ parsea la salida de `git status --porcelain=v1 -z`.
func parseGitStatusZ(raw []byte) []gitStatusEntry {
	var out []gitStatusEntry
	i := 0
	for i < len(raw) {
		nul := bytes.IndexByte(raw[i:], 0)
		if nul < 0 {
			break
		}
		rec := raw[i : i+nul]
		i += nul + 1
		if len(rec) < 4 || rec[2] != ' ' {
			continue
		}
		xy := string(rec[:2])
		p := string(rec[3:])
		entry := gitStatusEntry{xy: xy, path: p}
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			if nextNul := bytes.IndexByte(raw[i:], 0); nextNul >= 0 {
				entry.oldPath = string(raw[i : i+nextNul])
				i += nextNul + 1
			}
		}
		out = append(out, entry)
	}
	return out
}

func gitStatusPorcelainZ(worktree string) ([]gitStatusEntry, error) {
	cmd := exec.Command("git", "-C", worktree, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseGitStatusZ(out), nil
}

// autoFormat ejecuta los formateadores congelados en build.json sobre los
// archivos modificados o nuevos que estén directamente dentro de CanModify.
func (r *run) autoFormat(ctx context.Context, man builder.Manifest, taskScope, chunkScope ring.Scope) {
	if len(man.Formatters) == 0 || strings.TrimSpace(man.Worktree) == "" {
		return
	}
	entries, err := gitStatusPorcelainZ(man.Worktree)
	if err != nil {
		r.logf("autoFormat: no se pudo listar el estado de git: %v", err)
		return
	}

	taskNoSidecars := taskScope
	taskNoSidecars.Sidecars = nil
	chunkNoSidecars := chunkScope
	chunkNoSidecars.Sidecars = nil

	var candidates []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.xy[0] == 'D' || e.xy[1] == 'D' {
			continue
		}
		clean, reason := bfcore.SanitizeRelativePaths([]string{e.path}, man.Worktree, bfcore.PathSanitizeOpts{AllowDir: false})
		if reason != "" || len(clean) != 1 {
			continue
		}
		rel := clean[0]
		if seen[rel] {
			continue
		}
		absPath := filepath.Join(man.Worktree, filepath.FromSlash(rel))
		if err := bfcore.CheckNoReparseChain(man.Worktree, absPath); err != nil {
			continue
		}
		fi, err := os.Lstat(absPath)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if !ring.AllowsInChunk(taskNoSidecars, chunkNoSidecars, rel) {
			continue
		}
		if taskScope.IsIgnoredGenerated(rel) || chunkScope.IsIgnoredGenerated(rel) {
			continue
		}
		seen[rel] = true
		candidates = append(candidates, rel)
	}
	if len(candidates) == 0 {
		return
	}

	for _, rule := range man.Formatters {
		if err := bfcore.ValidateFormatterRule(rule); err != nil {
			r.logf("autoFormat: regla inválida (%v); se omite", err)
			continue
		}
		extSet := make(map[string]bool, len(rule.Extensions))
		for _, ext := range rule.Extensions {
			extSet[strings.ToLower(ext)] = true
		}
		var matched []string
		for _, rel := range candidates {
			if extSet[strings.ToLower(filepath.Ext(rel))] {
				matched = append(matched, rel)
			}
		}
		if len(matched) == 0 {
			continue
		}

		start := r.o.Now()
		bin, err := exec.LookPath(rule.Command[0])
		if err != nil {
			r.event("3_Builder", "formatter:"+rule.Command[0], "error", r.o.Now().Sub(start), map[string]any{"files": len(matched)})
			r.logf("autoFormat: ejecutable %q no encontrado: %v", rule.Command[0], err)
			continue
		}

		args := make([]string, 0, len(rule.Command)-1+len(matched))
		args = append(args, rule.Command[1:]...)
		args = append(args, matched...)

		fctx, cancel := context.WithTimeout(ctx, formatterTimeout)
		cmd := commandContext(fctx, bin, args...)
		cmd.Dir = man.Worktree
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &outBuf, &errBuf
		runErr := cmd.Run()
		cancel()

		dur := r.o.Now().Sub(start)
		outcome := "ok"
		if runErr != nil {
			outcome = "error"
			detail := strings.TrimSpace(errBuf.String())
			if detail == "" {
				detail = strings.TrimSpace(outBuf.String())
			}
			r.logf("autoFormat (%s): %v (%s)", rule.Command[0], runErr, tailStr(detail, 300))
		}
		r.event("3_Builder", "formatter:"+rule.Command[0], outcome, dur, map[string]any{"files": len(matched)})
	}
}

// cleanOutOfScopeOnTimeout revierte o elimina únicamente los archivos fuera del
// alcance permitido del chunk tras un timeout del chef, conservando el estado
// de git y los cambios dentro de alcance.
func (r *run) cleanOutOfScopeOnTimeout(worktree string) {
	if strings.TrimSpace(worktree) == "" || strings.TrimSpace(r.res.TaskDir) == "" {
		return
	}
	st, err := loadState(r.res.TaskDir)
	if err != nil || st.Index < 0 || st.Index >= len(st.Chunks) {
		return
	}
	chunkScope := st.Chunks[st.Index].Scope
	entries, err := gitStatusPorcelainZ(worktree)
	if err != nil {
		return
	}
	for _, e := range entries {
		clean, reason := bfcore.SanitizeRelativePaths([]string{e.path}, worktree, bfcore.PathSanitizeOpts{AllowDir: false})
		if reason != "" || len(clean) != 1 {
			continue
		}
		rel := clean[0]
		if ring.AllowsInChunk(st.Scope, chunkScope, rel) {
			continue
		}
		absPath := filepath.Join(worktree, filepath.FromSlash(rel))
		if err := bfcore.CheckNoReparseChain(worktree, filepath.Dir(absPath)); err != nil {
			continue
		}
		if e.xy == "??" {
			if fi, lerr := os.Lstat(absPath); lerr == nil && !fi.IsDir() {
				_ = os.Remove(absPath)
			}
			continue
		}
		if e.xy[0] == 'A' {
			_ = exec.Command("git", "-C", worktree, "reset", "-q", "HEAD", "--", rel).Run()
			if fi, lerr := os.Lstat(absPath); lerr == nil && !fi.IsDir() {
				_ = os.Remove(absPath)
			}
			continue
		}
		if err := exec.Command("git", "-C", worktree, "checkout", "HEAD", "--", rel).Run(); err != nil {
			r.logf("timeout cleanup: no se pudo revertir %s: %v", rel, err)
		}
	}
}
