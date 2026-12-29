package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	ring "gengiswap/ring"
)

// ReverifyTimeout limita cada comando de reverificación.
const ReverifyTimeout = 10 * time.Minute

// CheckResult es el resultado de un comando de verificación (sin su salida,
// que puede contener datos sensibles).
type CheckResult struct {
	Chunk    string `json:"chunk"`
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	// Reused indica que el resultado procede del anillo o de una entrada anterior del mismo comando.
	Reused bool `json:"reused,omitempty"`
	// DurationMs es lo que tardó el comando, según su evidencia. Un resultado
	// reutilizado no gastó tiempo aquí y no la lleva; tampoco la llevan los
	// registros anteriores a este campo.
	DurationMs int64 `json:"duration_ms,omitempty"`
	// TimedOut indica que el comando venció su tiempo límite.
	TimedOut bool `json:"timed_out,omitempty"`
	// Failures son las líneas de fallo de la salida (qué prueba falló), si las hay.
	Failures []string `json:"failures,omitempty"`
	// FailuresTruncated: hubo más líneas de fallo que las conservadas.
	FailuresTruncated bool `json:"failures_truncated,omitempty"`
	// Diagnosis clasifica un fallo al repetirlo en copias limpias (ver
	// 6_Filtro_de_Riesgo): regresion, preexistente, intermitente o reproducible.
	Diagnosis string `json:"diagnosis,omitempty"`
	// DiagnosisNote concreta el diagnóstico (p. ej. qué pruebas fallan solo con el cambio).
	DiagnosisNote string `json:"diagnosis_note,omitempty"`
}

// Reverification registra los resultados de la tarea sobre el HEAD actual (reverify.json).
type Reverification struct {
	Head    string        `json:"head"`
	Results []CheckResult `json:"results"`
	Passed  bool          `json:"passed"`
	At      string        `json:"at"`
}

// VerifyCommands devuelve los comandos de verificación de los chunks vigentes
// de la tarea (los de .ring/state.json, incluidos los subchunks de un RESPLIT).
func VerifyCommands(taskDir string) ([]CheckResult, error) {
	checks, _, err := readChecks(taskDir)
	return checks, err
}

// readChecks obtiene los comandos y sus chunks de la misma lectura del estado.
func readChecks(taskDir string) ([]CheckResult, []ring.Chunk, error) {
	var st ring.State
	raw, err := os.ReadFile(filepath.Join(taskDir, ".ring", "state.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("leyendo .ring/state.json: %w", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, nil, err
	}
	var out []CheckResult
	for _, c := range st.Chunks {
		for _, cmd := range c.VerifyCommands {
			out = append(out, CheckResult{Chunk: c.ID, Command: cmd})
		}
	}
	if len(out) == 0 {
		return nil, nil, errors.New("la tarea no tiene comandos de verificación")
	}
	return out, st.Chunks, nil
}

func evidenceAtHead(chunks []ring.Chunk, head string) map[string]ring.Evidence {
	known := make(map[string]ring.Evidence)
	for _, c := range chunks {
		if len(c.Attempts) == 0 {
			continue
		}
		att := c.Attempts[len(c.Attempts)-1]
		if !att.QAPassed || att.CommitRef != head {
			continue
		}
		for _, ev := range att.Evidence {
			if ev.ExitCode != 0 || ev.TimedOut {
				continue
			}
			key := strings.TrimSpace(ev.Command)
			if _, exists := known[key]; !exists {
				known[key] = ev
			}
		}
	}
	return known
}

// RunChecks ejecuta en dir cada comando distinto una vez, en orden de aparición,
// con el mismo intérprete que gengis (sh -c, o cmd.exe en Windows). Devuelve
// un resultado y una salida por entrada, incluidas las repeticiones.
func RunChecks(dir string, checks []CheckResult) ([]CheckResult, []string, error) {
	return RunChecksWithKnown(dir, checks, nil)
}

// RunChecksWithKnown funciona como RunChecks y reutiliza la evidencia de known
// para los comandos que ya se verificaron, identificados con strings.TrimSpace.
func RunChecksWithKnown(dir string, checks []CheckResult, known map[string]ring.Evidence) ([]CheckResult, []string, error) {
	runner := ring.ShellRunner{Dir: dir, Timeout: ReverifyTimeout}
	out := make([]CheckResult, len(checks))
	outputs := make([]string, len(checks))
	first := make(map[string]int)
	for i, c := range checks {
		key := strings.TrimSpace(c.Command)
		if j, ok := first[key]; ok {
			out[i] = out[j]
			out[i].Chunk, out[i].Command = c.Chunk, c.Command
			out[i].Failures = slices.Clone(out[j].Failures)
			out[i].Reused = true
			out[i].DurationMs = 0
			outputs[i] = outputs[j]
			continue
		}
		first[key] = i
		ev, reused := known[key]
		if reused {
			ev.Failures = slices.Clone(ev.Failures)
		} else {
			var err error
			ev, err = runner.Run(context.Background(), c.Command)
			if err != nil {
				return nil, nil, fmt.Errorf("no se pudo ejecutar %q: %w", c.Command, err)
			}
		}
		out[i] = CheckResult{
			Chunk: c.Chunk, Command: c.Command, ExitCode: ev.ExitCode, Reused: reused,
			Failures: ev.Failures, FailuresTruncated: ev.FailuresTruncated, TimedOut: ev.TimedOut,
		}
		if !reused {
			out[i].DurationMs = ev.DurationMs
		}
		outputs[i] = ev.Output
	}
	return out, outputs, nil
}

func gitOut(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// Reverify verifica la tarea sobre el HEAD limpio y registra los resultados
// en reverify.json. Reutiliza la evidencia válida del anillo para ese commit.
func Reverify(taskDir string, now time.Time) (Reverification, []string, error) {
	var man Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return Reverification{}, nil, fmt.Errorf("leyendo build.json: %w", err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		return Reverification{}, nil, err
	}
	if s, err := gitOut(man.Worktree, "status", "--porcelain"); err != nil || s != "" {
		return Reverification{}, nil, errors.New("el worktree tiene cambios sin commitear (o no es un repo): commitéalos antes de reverificar")
	}
	head, err := gitOut(man.Worktree, "rev-parse", "HEAD")
	if err != nil {
		return Reverification{}, nil, err
	}
	checks, chunks, err := readChecks(taskDir)
	if err != nil {
		return Reverification{}, nil, err
	}
	known := evidenceAtHead(chunks, head)
	res, outputs, err := RunChecksWithKnown(man.Worktree, checks, known)
	if err != nil {
		return Reverification{}, nil, err
	}
	rv := Reverification{Head: head, Results: res, Passed: true, At: now.Format(time.RFC3339)}
	for _, r := range res {
		if r.ExitCode != 0 {
			rv.Passed = false
		}
	}
	js, _ := json.MarshalIndent(rv, "", "  ")
	return rv, outputs, os.WriteFile(filepath.Join(taskDir, "reverify.json"), append(js, '\n'), 0o644)
}
