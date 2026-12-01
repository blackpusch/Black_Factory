package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	builder "blackfactory/builder"
	reviewers "blackfactory/reviewers"
)

func TestCLI_Usage(t *testing.T) {
	for _, args := range [][]string{{}, {"packet"}, {"submit", "x"}, {"submit", "x", "--reviewer", "quality"}, {"status"}, {"otro"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut, time.Now); code != exitUsage {
			t.Fatalf("%v debía ser uso incorrecto, code=%d", args, code)
		}
	}
}

func TestCLI_StatusWithoutPacketFails(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"status", t.TempDir()}, &out, &errOut, time.Now); code != exitError || !strings.Contains(errOut.String(), "review packet") {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
}

func TestCLI_SuccessPath(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"}, {"add", "-A"}, {"commit", "-qm", "i"}} {
		exec.Command("git", append([]string{"-C", repo}, args...)...).Run()
	}
	wt := filepath.Join(base, "wt")
	exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "bf/x", wt).Run()
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a\n// cambio\n"), 0o644)
	head, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	task := filepath.Join(base, "task")
	os.MkdirAll(task, 0o755)
	js, _ := json.Marshal(builder.Manifest{Repo: repo, Worktree: wt, Branch: "bf/x", BaseCommit: strings.TrimSpace(string(head))})
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)
	vault := filepath.Join(base, "vault")
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), []byte("# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n"), 0o644)
	rep := filepath.Join(base, "q.md")
	os.WriteFile(rep, []byte("[✅ LGTM]\n"), 0o644)

	var pout, perr bytes.Buffer
	if code := run([]string{"packet", task, "--vault", vault}, &pout, &perr, time.Now); code != exitOK || !strings.Contains(pout.String(), "ID del paquete: ") {
		t.Fatalf("packet: %d %s %s", code, pout.String(), perr.String())
	}
	var p reviewers.PacketInfo
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	json.Unmarshal(raw, &p)
	steps := []struct {
		args []string
		code int
	}{
		{[]string{"status", task}, exitError},
		{[]string{"submit", task, "--reviewer", "quality", "--file", rep}, exitUsage},
		{[]string{"submit", task, "--packet", "otro", "--reviewer", "quality", "--file", rep}, exitError},
		{[]string{"submit", task, "--packet", p.ID, "--reviewer", "quality", "--file", rep}, exitOK},
		{[]string{"status", task, "--json"}, exitOK},
	}
	for _, s := range steps {
		var out, errOut bytes.Buffer
		if code := run(s.args, &out, &errOut, time.Now); code != s.code {
			t.Fatalf("%v: code=%d (esperado %d) out=%s err=%s", s.args, code, s.code, out.String(), errOut.String())
		}
	}
}
