package orchestrator

// Tiempos de las comprobaciones (un evento por cada grupo de comandos que
// ejecuta la factoría) y de las esperas (un evento al reanudar una corrida
// detenida). Solo miden: ninguna decisión depende de ellos.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	ring "gengiswap/ring"
)

// stageChecks es el «stage» de los eventos de comprobaciones. No llevan «role»,
// para no mezclarse con el consumo de los agentes.
const stageChecks = "comprobaciones"

// Fases de las comprobaciones: el «actor» del evento.
const (
	checksPlan      = "plan"         // comprobación previa de los comandos del Preparador
	checksChunk     = "chunk"        // verificación y comprobación roja de un intento
	checksReverify  = "reverify"     // reverificación final
	checksIntegrate = "integrate"    // pruebas sobre el resultado de la fusión
	checksShortLane = "carril-corto" // pruebas del carril corto
)

// maxCommandText es el máximo de caracteres del texto de un comando en el evento.
const maxCommandText = 160

// timedCheck es un comando de un grupo. No guarda su salida, para que no pueda
// llegar a la telemetría.
type timedCheck struct {
	command    string
	exitCode   int
	durationMs int64
	timedOut   bool
	reused     bool
	red        bool // comprobación roja: se espera que falle
}

// checkEntry es un comando en la lista «comandos» del evento.
type checkEntry struct {
	Hash       string `json:"hash"`
	DurationMs *int64 `json:"duration_ms,omitempty"` // ausente si es reutilizado
	ExitCode   int    `json:"exit_code"`
	Text       string `json:"texto"`
	Reused     bool   `json:"reutilizado,omitempty"`
	TimedOut   bool   `json:"vencido,omitempty"`
	Red        bool   `json:"roja,omitempty"`
}

func timedEvidence(evs []ring.Evidence, red bool) []timedCheck {
	out := make([]timedCheck, 0, len(evs))
	for _, ev := range evs {
		out = append(out, timedCheck{command: ev.Command, exitCode: ev.ExitCode, durationMs: ev.DurationMs, timedOut: ev.TimedOut, red: red})
	}
	return out
}

func timedResults(results []builder.CheckResult) []timedCheck {
	out := make([]timedCheck, 0, len(results))
	for _, c := range results {
		out = append(out, timedCheck{command: c.Command, exitCode: c.ExitCode, durationMs: c.DurationMs, timedOut: c.TimedOut, reused: c.Reused})
	}
	return out
}

// distinctCommands cuenta los comandos distintos, como los agrupa builder.RunChecks.
func distinctCommands(checks []builder.CheckResult) int {
	seen := map[string]bool{}
	for _, c := range checks {
		seen[strings.TrimSpace(c.Command)] = true
	}
	return len(seen)
}

// commandText prepara un comando para la telemetría: la carpeta personal pasa a
// «~», RedactAllG4 quita los datos sensibles y el texto se corta. La huella se
// calcula sobre el texto ya redactado y sin cortar: distingue comandos largos
// con el mismo principio y no permite adivinar lo redactado.
func commandText(command, home string) (text, hash string) {
	// La carpeta personal va antes: RedactAllG4 también la taparía, sin «~».
	text = bfcore.RedactAllG4(homeToTilde(strings.TrimSpace(command), home))
	sum := sha256.Sum256([]byte(text))
	if r := []rune(text); len(r) > maxCommandText {
		text = string(r[:maxCommandText-1]) + "…"
	}
	return text, hex.EncodeToString(sum[:])[:12]
}

// homeToTilde sustituye la carpeta personal, no otra cuyo nombre empiece igual.
func homeToTilde(s, home string) string {
	home = strings.TrimRight(strings.TrimSpace(home), `/\`)
	if home == "" {
		return s
	}
	re, err := regexp.Compile(`(?i)(?:` + regexp.QuoteMeta(home) + `|` + regexp.QuoteMeta(filepath.ToSlash(home)) + `)([^A-Za-z0-9._-]|$)`)
	if err != nil {
		return s
	}
	return re.ReplaceAllString(s, "~${1}")
}

// checksEvent resume un grupo: resultado, duración total y campos del evento.
// Las cantidades de fallidos (código distinto de 0) y vencidos no se solapan y,
// como la duración, solo cuentan lo ejecutado. Las comprobaciones rojas que
// fallan, como se espera de ellas, cuentan como fallidas y van marcadas.
func checksEvent(checks []timedCheck, home string) (outcome string, total time.Duration, extra map[string]any) {
	executed, reused, failed, timedOut := 0, 0, 0, 0
	entries := make([]checkEntry, 0, len(checks))
	for _, c := range checks {
		text, hash := commandText(c.command, home)
		e := checkEntry{Hash: hash, ExitCode: c.exitCode, Text: text, Reused: c.reused, TimedOut: c.timedOut, Red: c.red}
		if c.reused {
			reused++
		} else {
			executed++
			ms := c.durationMs
			e.DurationMs = &ms
			total += time.Duration(ms) * time.Millisecond
			switch {
			case c.timedOut:
				timedOut++
			case c.exitCode != 0:
				failed++
			}
		}
		entries = append(entries, e)
	}
	outcome = "ok"
	if failed+timedOut > 0 {
		outcome = "fallo"
	}
	return outcome, total, map[string]any{"ejecutados": executed, "reutilizados": reused, "fallidos": failed, "vencidos": timedOut, "comandos": entries}
}

// checksStart avisa en el registro de que empieza un grupo de n comandos: una
// comprobación larga no debe parecer una corrida colgada.
func (r *run) checksStart(phase string, n int) {
	r.logf("comprobaciones (%s): empiezan, %d comando(s)", phase, n)
}

// checksDone avisa del final de un grupo y añade su evento a la telemetría.
// Sin comandos (por ejemplo, un conflicto antes de las pruebas) no hay evento.
func (r *run) checksDone(phase string, checks []timedCheck, fields map[string]any) {
	if len(checks) == 0 {
		r.logf("comprobaciones (%s): terminan sin ejecutar ningún comando", phase)
		return
	}
	home, _ := os.UserHomeDir()
	outcome, total, extra := checksEvent(checks, home)
	for k, v := range fields {
		extra[k] = v
	}
	r.logf("comprobaciones (%s): terminan en %s (%d ejecutados, %d reutilizados, %d fallidos, %d vencidos)",
		phase, total, extra["ejecutados"], extra["reutilizados"], extra["fallidos"], extra["vencidos"])
	r.event(stageChecks, phase, outcome, total, extra)
}

// ---------------------------------------------------------------- esperas

// stageWait es el «stage» del evento que emite bf resume con lo que estuvo
// detenida la corrida. El motivo va en el campo «motivo»; tampoco lleva «role».
const stageWait = "espera"

// Motivos de una espera: «paused_reason» del record y «motivo» del evento.
const (
	waitSignature     = "persona:firma"
	waitSpec          = "persona:especificacion"
	waitClarification = "persona:aclaracion"
	waitQuota         = "cuota"
	waitNetwork       = "red"
	waitOther         = "otra"
)

// waitReason dice por qué se detuvo una corrida: la etapa en la que quedó y el
// error que la detuvo (nil si paró de forma controlada). Devuelve "" si la tarea
// terminó y no espera nada.
func waitReason(stage string, cause error) string {
	switch stage {
	case StageIntegrated, StageShortPR, StageConsulta, StageAborted:
		return ""
	}
	switch {
	case errors.Is(cause, ErrQuota): // tiene prioridad sobre la red, como en finish
		return waitQuota
	case errors.Is(cause, ErrNetwork):
		return waitNetwork
	case cause != nil:
		return waitOther
	}
	switch stage {
	case StageHITL:
		return waitSignature
	case StageSpecApproval:
		return waitSpec
	case StageAclarar:
		return waitClarification
	}
	return waitOther
}

// markStop anota en el record cuándo y por qué se detuvo la corrida, sin tocar
// el resto de sus campos. Un fallo solo se avisa: la medida no cambia el resultado.
func (r *run) markStop(cause error) {
	if r.waiting != nil || strings.TrimSpace(r.res.WorkItem) == "" {
		return // bf resume no llegó a continuar: sigue la espera anterior
	}
	reason := waitReason(r.res.Stage, cause)
	if reason == "" {
		return
	}
	rec, err := ReadRecord(r.recordPath())
	if err == nil {
		rec.PausedAt, rec.PausedReason = r.o.Now().Format(time.RFC3339Nano), reason
		err = writeRecord(r.recordPath(), rec)
	}
	if err != nil {
		r.logf("aviso: no se pudo anotar el inicio de la espera (%s): %v", reason, err)
	}
}

// endWait cierra la espera que trae el record cuando la reanudación continúa de
// verdad (una que se rechaza por falta de aprobación no la termina). Borra la
// marca antes de emitir el evento: si no se puede borrar, no se emite, para no
// contar dos veces la misma espera. Un record sin fecha no emite nada.
func (r *run) endWait() {
	if r.waiting == nil {
		return
	}
	rec := *r.waiting
	r.waiting = nil
	if rec.PausedAt == "" {
		return
	}
	since, reason := rec.PausedAt, rec.PausedReason
	if reason == "" {
		reason = waitOther
	}
	rec.PausedAt, rec.PausedReason = "", ""
	if err := writeRecord(r.waitingPath, rec); err != nil {
		r.logf("aviso: no se pudo cerrar la espera (%s) en el registro: %v", reason, err)
		return
	}
	start, err := time.Parse(time.RFC3339Nano, since)
	if err != nil {
		r.logf("aviso: fecha de espera no válida en el registro; no se mide")
		return
	}
	elapsed := r.o.Now().Sub(start)
	if elapsed < 0 {
		r.logf("aviso: la espera (%s) empieza después de ahora; no se mide", reason)
		return
	}
	r.logf("espera (%s): %s", reason, elapsed.Round(time.Second))
	r.event(stageWait, "resume", "ok", elapsed, map[string]any{"motivo": reason})
}
