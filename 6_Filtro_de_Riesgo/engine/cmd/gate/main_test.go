package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func testEnv(tty bool, in string) (env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return env{in: strings.NewReader(in), out: &out, errOut: &errOut, now: func() time.Time { return time.Unix(0, 0) }, isTTY: tty}, &out, &errOut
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
