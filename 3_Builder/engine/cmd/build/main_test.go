package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCLI(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut, func() time.Time { return time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC) })
	return code, out.String(), errOut.String()
}

func TestCLI_Usage(t *testing.T) {
	for _, args := range [][]string{{}, {"plan"}, {"task", "x.md"}, {"ready"}, {"evidence"}, {"otro"}} {
		if code, _, _ := runCLI(args...); code != exitUsage {
			t.Fatalf("%v debía ser uso incorrecto, code=%d", args, code)
		}
	}
}

func TestCLI_ReadyReportsPlaceholders(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "chunks"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.md"), []byte("# Mapa de Tarea: x\n\n## Alcance\n- Puede modificar: `src/`\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chunks", "01_a.md"), []byte("# Chunk 01: a\n- *Descripción:* a\n- *Criterio de aceptación:* b\n- *Verificación:* `<COMANDO_VERIFICACION>`\n- *Prueba de que puede fallar:* <PRUEBA_DE_FALLO>\n"), 0o644)
	code, out, _ := runCLI("ready", dir, "--json")
	if code != exitError || !strings.Contains(out, `"ready": false`) || !strings.Contains(out, "PRUEBA_DE_FALLO") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestCLI_EvidenceWithoutManifestFails(t *testing.T) {
	if code, _, errOut := runCLI("evidence", t.TempDir()); code != exitError || !strings.Contains(errOut, "build.json") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
}
