package orchestrator

// Telemetría de la factoría: un único events.jsonl para todos los proyectos
// (cada evento lleva su proyecto), fuera de los workdirs de cada repositorio,
// que se borran al terminar con él. No es conocimiento: no va a la bóveda.

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var telemetryMu sync.Mutex

// DefaultTelemetry es <factoría>/Orchestrator/telemetria/events.jsonl (ignorado por git).
func DefaultTelemetry(factoryRoot string) string {
	return filepath.Join(factoryRoot, "Orchestrator", "telemetria", "events.jsonl")
}

// appendEvent añade un evento (una línea JSON) al archivo de telemetría.
func appendEvent(path string, ev map[string]any) {
	if path == "" {
		return
	}
	js, err := json.Marshal(ev)
	if err != nil {
		return
	}
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(js, '\n'))
}

// workdirProject lee el proyecto de las ejecuciones registradas en el workdir.
func workdirProject(workdir string) string {
	files, _ := filepath.Glob(filepath.Join(workdir, "runs", "*.json"))
	for _, f := range files {
		var rec struct {
			Project string `json:"project"`
		}
		if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &rec) == nil && rec.Project != "" {
			return rec.Project
		}
	}
	return ""
}

// MigrateLegacyEvents pasa el events.jsonl de un workdir (versiones anteriores)
// a la telemetría central, añadiendo el proyecto a cada evento que no lo lleve.
// Es todo o nada: los eventos y una marca con el origen se escriben de una vez
// (archivo temporal + rename) y el origen solo se renombra a events.jsonl.migrado
// tras confirmar la copia. Si algo falla, devuelve el error sin tocar el origen;
// si se interrumpe entre la copia y el renombrado, el reintento ve la marca y no
// duplica. Devuelve los eventos migrados.
func MigrateLegacyEvents(workdir, telemetry, project string) (int, error) {
	if workdir == "" || telemetry == "" {
		return 0, nil
	}
	legacy := filepath.Join(workdir, "events.jsonl")
	if a, b := filepath.Clean(legacy), filepath.Clean(telemetry); strings.EqualFold(a, b) {
		return 0, nil
	}
	raw, err := os.ReadFile(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	source, err := filepath.Abs(legacy)
	if err != nil {
		return 0, err
	}
	if project == "" {
		project = workdirProject(workdir)
	}
	var lines [][]byte
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		var ev map[string]any
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if _, ok := ev["project"]; !ok && project != "" {
			ev["project"] = project
		}
		js, err := json.Marshal(ev)
		if err != nil {
			return 0, err
		}
		lines = append(lines, js)
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}

	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	current, err := os.ReadFile(telemetry)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if !migratedBefore(current, source) {
		marker, _ := json.Marshal(map[string]any{"stage": "migracion-telemetria", "source": source, "events": len(lines)})
		var buf []byte
		buf = append(buf, current...)
		if len(buf) > 0 && buf[len(buf)-1] != '\n' {
			buf = append(buf, '\n')
		}
		for _, l := range lines {
			buf = append(append(buf, l...), '\n')
		}
		buf = append(append(buf, marker...), '\n')
		if err := writeFileAtomic(telemetry, buf); err != nil {
			return 0, err
		}
	}
	if err := os.Rename(legacy, legacy+".migrado"); err != nil {
		return 0, err
	}
	return len(lines), nil
}

// migratedBefore: la telemetría ya tiene la marca de migración de ese origen.
func migratedBefore(telemetry []byte, source string) bool {
	sc := bufio.NewScanner(strings.NewReader(string(telemetry)))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		if !strings.Contains(sc.Text(), "migracion-telemetria") {
			continue
		}
		var ev struct {
			Stage, Source string
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Stage == "migracion-telemetria" && ev.Source == source {
			return true
		}
	}
	return false
}

// writeFileAtomic escribe en un temporal del mismo directorio, sincroniza y renombra.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".events-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
