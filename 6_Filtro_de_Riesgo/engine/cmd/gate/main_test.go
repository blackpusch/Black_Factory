package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"blackfactory/approver"
	"blackfactory/builder/buildtest"
	"blackfactory/reviewers"
)

func testEnv(tty bool, in string) (env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return env{in: strings.NewReader(in), out: &out, errOut: &errOut, now: func() time.Time { return time.Unix(0, 0) }, isTTY: tty}, &out, &errOut
}

func TestCheckSoftNotesAndApprove(t *testing.T) {
	t.Parallel()
	b := buildtest.Built(t, buildtest.Options{
		Files:  map[string]string{"src/x.go": "package x\n", "src/x_test.go": "package x\nvar run = exec.Command\n"},
		Covers: []string{"src/"},
	})
	p, err := reviewers.Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "lgtm.md")
	if err := os.WriteFile(report, []byte("[✅ LGTM]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, report, buildtest.Now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, buildtest.Now); err != nil {
		t.Fatal(err)
	}
	e, out, errOut := testEnv(true, "aprobar\n")
	if code := run([]string{"check", b.TaskDir}, e); code != exitOK {
		t.Fatalf("gate check: %d, %s%s", code, out, errOut)
	}
	if len(p.SoftReasons) != 1 || !strings.Contains(out.String(), "Notas del filtro (no bloquean)\n  - "+p.SoftReasons[0]) {
		t.Fatalf("faltan las notas del paquete %v: %s", p.SoftReasons, out)
	}
	if code := run([]string{"check", b.TaskDir, "--hitl", "revisión solicitada"}, e); code != exitPending {
		t.Fatalf("gate check --hitl: %d, %s", code, errOut)
	}
	if code := run([]string{"approve", b.TaskDir, "--by", "Ana"}, e); code != exitOK {
		t.Fatalf("gate approve: %d, %s", code, errOut)
	}
}

func TestUsageAndGuards(t *testing.T) {
	e, _, _ := testEnv(true, "")
	if c := run(nil, e); c != exitUsage {
		t.Fatalf("sin argumentos: %d", c)
	}
	if c := run([]string{"approve", t.TempDir()}, e); c != exitUsage {
		t.Fatalf("approve sin --by: %d", c)
	}
	e, _, errOut := testEnv(false, "aprobar\n")
	if c := run([]string{"approve", t.TempDir(), "--by", "Ana"}, e); c != exitError || !strings.Contains(errOut.String(), "terminal") {
		t.Fatalf("approve sin terminal debe fallar: %d %s", c, errOut.String())
	}
	e, _, errOut = testEnv(true, "")
	if c := run([]string{"check", t.TempDir(), "--hitl", "x"}, e); c != exitError || !strings.Contains(errOut.String(), "5_Cycle_Approver") {
		t.Fatalf("check sin decisión: %d %s", c, errOut.String())
	}
	if c := run([]string{"integrate", t.TempDir()}, e); c != exitUsage {
		t.Fatalf("integrate sin --target: %d", c)
	}
	if c := run([]string{"status", t.TempDir()}, e); c != exitError {
		t.Fatalf("status sin comprobación: %d", c)
	}
}
