package orchestrator

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateLegacyEventsToFactoryTelemetry(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	central := filepath.Join(t.TempDir(), "telemetria", "events.jsonl")
	writeJSONFile(t, filepath.Join(wd, "runs", "WI-1.json"), map[string]string{"project": "ecomfy"})
	legacy := `{"stage":"intake","role":"intake","actor":"claude","tokens_in":10,"tokens_out":2}
no es json
{"stage":"spec","role":"spec","actor":"claude","project":"otro","tokens_in":5}
`
	os.WriteFile(filepath.Join(wd, "events.jsonl"), []byte(legacy), 0o644)
	n, err := MigrateLegacyEvents(wd, central, "")
	if err != nil || n != 2 {
		t.Fatalf("migrados=%d err=%v", n, err)
	}
	raw, _ := os.ReadFile(central)
	if strings.Count(string(raw), `"project":"ecomfy"`) != 1 || strings.Count(string(raw), `"project":"otro"`) != 1 {
		t.Fatalf("el proyecto sale del registro de ejecuciones y no pisa uno existente:\n%s", raw)
	}
	if _, err := os.Stat(filepath.Join(wd, "events.jsonl.migrado")); err != nil {
		t.Fatalf("el archivo antiguo debe quedar como .migrado: %v", err)
	}
	if n, err := MigrateLegacyEvents(wd, central, ""); err != nil || n != 0 {
		t.Fatalf("repetir no migra nada: %d %v", n, err)
	}
}

func TestStatsFiltersByProject(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	appendEvent(path, map[string]any{"project": "a", "role": "chef", "actor": "codex", "tokens_in": 100, "tokens_out": 1})
	appendEvent(path, map[string]any{"project": "b", "role": "chef", "actor": "codex", "tokens_in": 7, "tokens_out": 1})
	appendEvent(path, map[string]any{"project": "a", "stage": "1_Intake", "actor": "intake"}) // evento de motor: no cuenta
	var all, onlyB bytes.Buffer
	if err := Stats(path, "", &all); err != nil {
		t.Fatal(err)
	}
	if err := Stats(path, "b", &onlyB); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all.String(), "2 llamadas") || !strings.Contains(all.String(), "107 tokens de entrada") {
		t.Fatalf("todos los proyectos:\n%s", all.String())
	}
	if !strings.Contains(onlyB.String(), "1 llamadas") || !strings.Contains(onlyB.String(), "7 tokens de entrada") {
		t.Fatalf("solo el proyecto b:\n%s", onlyB.String())
	}
}
