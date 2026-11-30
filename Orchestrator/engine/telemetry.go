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
// a la telemetría central, añadiendo el proyecto a cada evento que no lo lleve;
// el archivo antiguo queda como events.jsonl.migrado. Devuelve los eventos migrados.
func MigrateLegacyEvents(workdir, telemetry, project string) (int, error) {
	if workdir == "" || telemetry == "" {
		return 0, nil
	}
	legacy := filepath.Join(workdir, "events.jsonl")
	if a, b := filepath.Clean(legacy), filepath.Clean(telemetry); strings.EqualFold(a, b) {
		return 0, nil
	}
	f, err := os.Open(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if project == "" {
		project = workdirProject(workdir)
	}
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		var ev map[string]any
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if _, ok := ev["project"]; !ok && project != "" {
			ev["project"] = project
		}
		appendEvent(telemetry, ev)
		n++
	}
	f.Close()
	if err := sc.Err(); err != nil {
		return n, err
	}
	return n, os.Rename(legacy, legacy+".migrado")
}
