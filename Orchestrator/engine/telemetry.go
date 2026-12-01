package orchestrator

// Telemetría de la factoría: un único events.jsonl para todos los proyectos
// (cada evento lleva su proyecto), fuera de los workdirs de cada repositorio,
// que se borran al terminar con él. No es conocimiento: no va a la bóveda.

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"blackfactory/pkg/bfcore"
)

// telemetryMu coordina las escrituras dentro de un proceso; lockTelemetry, entre
// procesos (varias ejecuciones de bf a la vez sobre la misma factoría).
var telemetryMu sync.Mutex

// lockTelemetry adquiere el cerrojo de archivo <telemetría>.lock, compartido por
// la escritura ordinaria y la migración: sin él, un evento añadido por otro
// proceso entre la lectura y el reemplazo de la migración se perdería.
func lockTelemetry(path string) (*bfcore.FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return bfcore.AcquireFileLock(path+".lock", 30*time.Second)
}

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
	lock, err := lockTelemetry(path)
	if err != nil {
		return // la telemetría nunca detiene la tubería
	}
	defer lock.Unlock()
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
	// Un lote se identifica por ruta y contenido: un workdir recreado en la misma
	// ruta con otro events.jsonl es otro lote y se migra.
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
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
	lock, err := lockTelemetry(telemetry)
	if err != nil {
		return 0, err
	}
	defer lock.Unlock()
	current, err := os.ReadFile(telemetry)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	migrated := 0
	if !migratedBefore(current, source, digest) {
		migrated = len(lines)
		marker, _ := json.Marshal(map[string]any{"stage": "migracion-telemetria", "source": source, "sha256": digest, "events": len(lines)})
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
	return migrated, nil // 0 si este mismo lote ya se había copiado
}

// migratedBefore: la telemetría ya tiene la marca de migración de ese lote
// (mismo origen y mismo contenido).
func migratedBefore(telemetry []byte, source, digest string) bool {
	sc := bufio.NewScanner(strings.NewReader(string(telemetry)))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		if !strings.Contains(sc.Text(), "migracion-telemetria") {
			continue
		}
		var ev struct {
			Stage, Source string
			SHA256        string `json:"sha256"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Stage == "migracion-telemetria" && ev.Source == source && ev.SHA256 == digest {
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
