package orchestrator

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// Si no se puede escribir el destino, la migración falla sin tocar el origen;
// al reintentar, los eventos entran una sola vez. Si se interrumpe tras la copia
// (sin renombrar el origen), el reintento no duplica.
func TestMigrateLegacyEventsIsAllOrNothing(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	os.WriteFile(filepath.Join(wd, "events.jsonl"), []byte(`{"role":"chef","actor":"codex","project":"p"}`+"\n"+`{"role":"spec","actor":"claude","project":"p"}`+"\n"), 0o644)
	dir := t.TempDir()
	blocked := filepath.Join(dir, "telemetria") // un archivo donde debería haber un directorio
	os.WriteFile(blocked, []byte("x"), 0o644)
	central := filepath.Join(blocked, "events.jsonl")
	if n, err := MigrateLegacyEvents(wd, central, ""); err == nil || n != 0 {
		t.Fatalf("un destino que no se puede escribir es un error: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(wd, "events.jsonl")); err != nil {
		t.Fatalf("el origen no se toca si la copia falla: %v", err)
	}
	os.Remove(blocked)
	if n, err := MigrateLegacyEvents(wd, central, ""); err != nil || n != 2 {
		t.Fatalf("el reintento migra: %d %v", n, err)
	}
	// Simula una interrupción entre la copia y el renombrado del origen.
	os.Rename(filepath.Join(wd, "events.jsonl.migrado"), filepath.Join(wd, "events.jsonl"))
	if _, err := MigrateLegacyEvents(wd, central, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(central)
	if c := strings.Count(string(raw), `"role":"chef"`); c != 1 {
		t.Fatalf("los eventos entran una sola vez (%d):\n%s", c, raw)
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

// La migración y la escritura ordinaria comparten un cerrojo entre procesos:
// con el cerrojo tomado por «otro proceso», ambas esperan, y al soltarlo cada
// evento queda registrado exactamente una vez.
func TestTelemetryLockSerializesMigrationAndWrites(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	os.WriteFile(filepath.Join(wd, "events.jsonl"), []byte(`{"role":"chef","actor":"viejo","project":"p"}`+"\n"), 0o644)
	central := filepath.Join(t.TempDir(), "events.jsonl")
	other, err := lockTelemetry(central) // «otro proceso» en mitad de una escritura
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { _, err := MigrateLegacyEvents(wd, central, ""); done <- err }()
	go func() {
		appendEvent(central, map[string]any{"role": "spec", "actor": "nuevo", "project": "p"})
		done <- nil
	}()
	time.Sleep(200 * time.Millisecond)
	if raw, _ := os.ReadFile(central); len(raw) != 0 {
		t.Fatalf("con el cerrojo tomado nadie escribe:\n%s", raw)
	}
	other.Unlock()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(central)
	for _, w := range []string{`"actor":"viejo"`, `"actor":"nuevo"`} {
		if strings.Count(string(raw), w) != 1 {
			t.Fatalf("%s debe estar exactamente una vez:\n%s", w, raw)
		}
	}
}

// Un lote se identifica por ruta y contenido: reintentar el mismo no duplica;
// otro events.jsonl en la misma ruta (workdir recreado) sí se migra.
func TestMigrateLegacyEventsDistinctBatchesSamePath(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	central := filepath.Join(t.TempDir(), "events.jsonl")
	legacy := filepath.Join(wd, "events.jsonl")
	os.WriteFile(legacy, []byte(`{"role":"chef","actor":"lote1","project":"p"}`+"\n"), 0o644)
	if n, err := MigrateLegacyEvents(wd, central, ""); err != nil || n != 1 {
		t.Fatalf("primer lote: %d %v", n, err)
	}
	// Reintento del mismo lote (interrupción antes de renombrar): no duplica.
	os.Rename(legacy+".migrado", legacy)
	if n, err := MigrateLegacyEvents(wd, central, ""); err != nil || n != 0 {
		t.Fatalf("el mismo lote no se vuelve a copiar: %d %v", n, err)
	}
	// Workdir recreado en la misma ruta con otro contenido: se migra.
	os.WriteFile(legacy, []byte(`{"role":"spec","actor":"lote2","project":"p"}`+"\n"), 0o644)
	if n, err := MigrateLegacyEvents(wd, central, ""); err != nil || n != 1 {
		t.Fatalf("un lote distinto en la misma ruta se migra: %d %v", n, err)
	}
	raw, _ := os.ReadFile(central)
	if strings.Count(string(raw), `"actor":"lote1"`) != 1 || strings.Count(string(raw), `"actor":"lote2"`) != 1 {
		t.Fatalf("cada lote exactamente una vez:\n%s", raw)
	}
}
