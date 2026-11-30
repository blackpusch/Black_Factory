package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestUsageAndErrors(t *testing.T) {
	now := func() time.Time { return time.Unix(0, 0) }
	var out, errOut bytes.Buffer
	if c := run(nil, &out, &errOut, now); c != exitUsage {
		t.Fatalf("sin argumentos: %d", c)
	}
	if c := run([]string{"decide"}, &out, &errOut, now); c != exitUsage {
		t.Fatalf("decide sin tarea: %d", c)
	}
	errOut.Reset()
	if c := run([]string{"decide", t.TempDir(), "--max-cycles", "2"}, &out, &errOut, now); c != exitError || !strings.Contains(errOut.String(), "paquete") {
		t.Fatalf("tarea sin paquete: %d %s", c, errOut.String())
	}
	if c := run([]string{"status", t.TempDir()}, &out, &errOut, now); c != exitError {
		t.Fatalf("status sin decisión: %d", c)
	}
	if exitFor("APPROVE") != 0 || exitFor("REWORK") != 3 || exitFor("ESCALATE") != 4 || exitFor("?") != 1 {
		t.Fatal("códigos de salida")
	}
}
