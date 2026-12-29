package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	builder "blackfactory/builder"
	riskgate "blackfactory/riskgate"
	ring "gengiswap/ring"
)

// telemetryEvents lee los eventos de una etapa ("" = todos), en orden.
func telemetryEvents(t *testing.T, path, stage string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("evento inválido %q: %v", line, err)
		}
		if stage == "" || ev["stage"] == stage {
			out = append(out, ev)
		}
	}
	return out
}

// eventCommands devuelve la lista «comandos» de un evento.
func eventCommands(t *testing.T, ev map[string]any) []map[string]any {
	t.Helper()
	list, ok := ev["comandos"].([]any)
	if !ok {
		t.Fatalf("evento sin comandos: %v", ev)
	}
	var out []map[string]any
	for _, x := range list {
		out = append(out, x.(map[string]any))
	}
	return out
}

func checkCounts(t *testing.T, ev map[string]any, executed, reused, failed, timedOut int) {
	t.Helper()
	for k, want := range map[string]int{"ejecutados": executed, "reutilizados": reused, "fallidos": failed, "vencidos": timedOut} {
		if got, ok := ev[k].(float64); !ok || int(got) != want {
			t.Errorf("%v: %s = %v, esperaba %d", ev["actor"], k, ev[k], want)
		}
	}
	if n := len(eventCommands(t, ev)); n != executed+reused {
		t.Errorf("%v: %d comandos en la lista, esperaba %d", ev["actor"], n, executed+reused)
	}
}

// Una corrida completa deja un evento por fase y la duración real de los pasos
// que trabajan. La salida de los comandos no llega a la telemetría.
func TestTiemposUnEventoPorFase(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	// La salida («SALIDA-COMPLETA») no coincide con ningún trozo del comando.
	o.Tests = []string{"printf 'SALIDA%s' -COMPLETA"}
	var ticks atomic.Int64 // cada lectura del reloj avanza un segundo
	o.Now = func() time.Time { return fixedNow.Add(time.Duration(ticks.Add(1)) * time.Second) }
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}

	evs := telemetryEvents(t, o.Telemetry, stageChecks)
	var phases []string
	for _, ev := range evs {
		phases = append(phases, ev["actor"].(string))
		if _, ok := ev["role"]; ok {
			t.Errorf("el evento no lleva role: %v", ev)
		}
		if _, ok := ev["duration_ms"].(float64); !ok {
			t.Errorf("evento sin duración total: %v", ev)
		}
		_, hasChunk := ev["chunk"]
		_, hasAttempt := ev["attempt"]
		if isChunk := ev["actor"] == checksChunk; hasChunk != isChunk || hasAttempt != isChunk {
			t.Errorf("chunk e intento solo van en la fase chunk: %v", ev)
		}
	}
	if got := strings.Join(phases, " "); got != "plan chunk chunk reverify integrate" {
		t.Fatalf("fases: %s\n%s", got, log.String())
	}
	checkCounts(t, evs[0], 3, 0, 1, 0) // grep aún falla; test y printf pasan
	checkCounts(t, evs[1], 2, 0, 1, 0) // verificación y roja, que debe fallar
	checkCounts(t, evs[2], 2, 0, 0, 0)
	checkCounts(t, evs[3], 0, 3, 0, 0) // todo reutilizado del anillo
	// La prueba del proyecto va primero y se repite en el chunk de integración
	// (withProjectTests): RunChecks la ejecuta una vez y reutiliza la segunda.
	checkCounts(t, evs[4], 3, 1, 0, 0)
	sum, reusedText := 0.0, ""
	for _, c := range eventCommands(t, evs[4]) {
		if c["reutilizado"] == true {
			reusedText, _ = c["texto"].(string)
			if _, ok := c["duration_ms"]; ok {
				t.Errorf("un reutilizado no lleva duración: %v", c)
			}
			continue
		}
		d, _ := c["duration_ms"].(float64)
		sum += d
	}
	if reusedText != o.Tests[0] || evs[4]["duration_ms"] != sum {
		t.Errorf("integrate: reutilizado %q, total %v, suma de lo ejecutado %v", reusedText, evs[4]["duration_ms"], sum)
	}
	if id, _ := evs[1]["chunk"].(string); !strings.HasPrefix(id, "01_") || evs[1]["attempt"] != float64(1) {
		t.Errorf("chunk e intento: %v", evs[1])
	}
	if id, _ := evs[2]["chunk"].(string); !strings.HasSuffix(id, "_integracion") {
		t.Errorf("segundo chunk: %v", evs[2])
	}
	if cmds := eventCommands(t, evs[1]); cmds[0]["roja"] != nil || cmds[1]["roja"] != true || cmds[1]["exit_code"] != float64(1) {
		t.Errorf("la comprobación roja va marcada: %v", cmds)
	}
	if evs[3]["duration_ms"] != float64(0) {
		t.Errorf("los reutilizados no suman: %v", evs[3])
	}

	measured := map[string]bool{}
	for _, ev := range telemetryEvents(t, o.Telemetry, "") {
		actor, _ := ev["actor"].(string)
		switch actor {
		case "reverify", "packet", "gate", "integrate":
			if ev["stage"] == stageChecks {
				continue
			}
			measured[actor] = true
			if d, _ := ev["duration_ms"].(float64); d <= 0 {
				t.Errorf("%s guarda duración %v", actor, ev["duration_ms"])
			}
		}
	}
	if len(measured) != 4 {
		t.Errorf("faltan eventos medidos: %v", measured)
	}
	raw, _ := os.ReadFile(o.Telemetry)
	if strings.Contains(string(raw), "SALIDA-COMPLETA") {
		t.Errorf("la salida de un comando llegó a la telemetría:\n%s", raw)
	}
	for _, phase := range []string{checksPlan, checksChunk, checksReverify, checksIntegrate} {
		start := strings.Index(log.String(), "comprobaciones ("+phase+"): empiezan, ")
		end := strings.Index(log.String(), "comprobaciones ("+phase+"): terminan en ")
		if start < 0 || end < start {
			t.Errorf("%s: faltan los avisos de inicio y fin:\n%s", phase, log.String())
		}
	}
	if !strings.Contains(log.String(), "comprobaciones (plan): empiezan, 3 comando(s)") {
		t.Errorf("el aviso de inicio dice cuántos comandos son:\n%s", log.String())
	}
}

func TestTiemposPlanCuentaFalloYVencido(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	const red = "grep -q dos src/a.txt"
	const slow = red + " || exec sleep 5"
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{red, slow}, red: []string{red}})
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target, o.Tests = "", nil
	o.prepTimeout = time.Second
	if res, err := Run(t.Context(), o); err != nil || res.Stage != StageReady {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	evs := telemetryEvents(t, o.Telemetry, stageChecks)
	if len(evs) == 0 || evs[0]["actor"] != checksPlan || evs[0]["outcome"] != "fallo" {
		t.Fatalf("falta el evento del plan: %v", evs)
	}
	checkCounts(t, evs[0], 3, 0, 1, 1)
	sum, timedOut := 0.0, 0
	for _, c := range eventCommands(t, evs[0]) {
		sum += c["duration_ms"].(float64)
		if c["vencido"] == true {
			timedOut++
			if c["texto"] != slow || c["duration_ms"].(float64) < 900 {
				t.Errorf("comando vencido: %v", c)
			}
		}
	}
	if timedOut != 1 || evs[0]["duration_ms"] != sum {
		t.Errorf("vencidos %d, total %v, suma %v", timedOut, evs[0]["duration_ms"], sum)
	}
}

func TestTiemposCarrilCorto(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	const cfg = `{"short_lane": true}` + "\n"
	r, log, _ := shortLaneRun(t, cfg, cfg, "dest")
	r.o.Tests = append(r.o.Tests, r.o.Tests[0]) // repetida: se reutiliza
	if done, err := r.shortLane(context.Background()); err != nil || !done {
		t.Fatalf("done=%v err=%v\n%s", done, err, log.String())
	}
	evs := telemetryEvents(t, r.o.Telemetry, stageChecks)
	if len(evs) != 1 || evs[0]["actor"] != checksShortLane || evs[0]["role"] != nil {
		t.Fatalf("esperaba un evento del carril corto: %v", evs)
	}
	checkCounts(t, evs[0], 1, 1, 0, 0)
	if !strings.Contains(log.String(), "comprobaciones (carril-corto): empiezan, 1 comando(s)") ||
		!strings.Contains(log.String(), "comprobaciones (carril-corto): terminan en ") {
		t.Errorf("faltan los avisos:\n%s", log.String())
	}
}

func TestComprobacionesReutilizadosNoSuman(t *testing.T) {
	t.Parallel()
	outcome, total, extra := checksEvent(timedResults([]builder.CheckResult{
		{Command: "pasa", DurationMs: 100},
		{Command: "falla", DurationMs: 20, ExitCode: 1},
		{Command: "vence", DurationMs: 3, ExitCode: -1, TimedOut: true},
		// Aunque un registro trajera duración, un reutilizado no suma ni cuenta como fallo.
		{Command: "falla", DurationMs: 5000, ExitCode: 1, Reused: true},
	}), "")
	if outcome != "fallo" || total != 123*time.Millisecond {
		t.Fatalf("resultado %s, total %s", outcome, total)
	}
	for k, want := range map[string]int{"ejecutados": 3, "reutilizados": 1, "fallidos": 1, "vencidos": 1} {
		if extra[k] != want {
			t.Errorf("%s = %v, esperaba %d", k, extra[k], want)
		}
	}
	entries := extra["comandos"].([]checkEntry)
	if len(entries) != 4 || entries[0].DurationMs == nil || *entries[0].DurationMs != 100 || entries[3].DurationMs != nil || !entries[3].Reused {
		t.Errorf("comandos: %+v", entries)
	}
	if entries[1].Hash != entries[3].Hash || entries[0].Hash == entries[1].Hash || len(entries[0].Hash) != 12 {
		t.Errorf("huellas: %+v", entries)
	}
}

// Los datos con forma sensible se arman aquí para no escribirlos en el repositorio.
func TestComprobacionesRedactaComandos(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil || len(strings.TrimRight(home, `/\`)) == 0 {
		t.Skip("sin carpeta personal")
	}
	token := "gh" + "p_" + strings.Repeat("a1B2", 6)
	other := "/ho" + "me/" + "persona-ficticia"
	tel := filepath.Join(t.TempDir(), "events.jsonl")
	r := &run{o: Options{Telemetry: tel, Project: "demo", Log: &bytes.Buffer{}, Now: func() time.Time { return fixedNow }}, res: Result{WorkItem: "WI-1.md"}}
	r.checksDone(checksChunk, timedEvidence([]ring.Evidence{{
		Command: home + "/bin/prueba --token " + token + " --dir " + other + "/datos", Output: "texto-de-la-salida", DurationMs: 7,
	}}, false), map[string]any{"chunk": "01_x", "attempt": 2})

	raw, err := os.ReadFile(tel)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{token, other, "texto-de-la-salida", jsonText(home + "/bin")[1:]} {
		if strings.Contains(string(raw), strings.TrimSuffix(leak, `"`)) {
			t.Errorf("%q llegó a la telemetría:\n%s", leak, raw)
		}
	}
	evs := telemetryEvents(t, tel, stageChecks)
	if len(evs) != 1 || evs[0]["chunk"] != "01_x" || evs[0]["attempt"] != float64(2) || evs[0]["duration_ms"] != float64(7) {
		t.Fatalf("evento: %v", evs)
	}
	if text, _ := eventCommands(t, evs[0])[0]["texto"].(string); !strings.HasPrefix(text, "~/bin/prueba --token [REDACTED:G4:known_token]") {
		t.Errorf("texto: %q", text)
	}
}

func TestComprobacionesTextoDelComando(t *testing.T) {
	t.Parallel()
	const home = "/srv/ana"
	for in, want := range map[string]string{
		"ls /srv/ana":                 "ls ~",
		"cc -I/srv/ana/inc":           "cc -I~/inc",
		"cat '/srv/ana/x' /srv/ana/y": "cat '~/x' ~/y",
		"ls /srv/anabel/x":            "ls /srv/anabel/x", // otra carpeta con el mismo principio
		"  go test ./...  ":           "go test ./...",
	} {
		if got, _ := commandText(in, home); got != want {
			t.Errorf("%q → %q, esperaba %q", in, got, want)
		}
	}
	if got, _ := commandText("ls /srv/ana", ""); got != "ls /srv/ana" {
		t.Errorf("sin carpeta personal no hay cambios: %q", got)
	}
	long := "echo " + strings.Repeat("ñ", 300)
	a, hashA := commandText(long+"a", home)
	b, hashB := commandText(long+"b", home)
	if utf8.RuneCountInString(a) != maxCommandText || !utf8.ValidString(a) || a != b {
		t.Errorf("corte a %d caracteres: %q", maxCommandText, a)
	}
	if hashA == hashB {
		t.Error("la huella distingue comandos largos con el mismo principio")
	}
}

// ---------------------------------------------------------------- esperas

// waitClock es un reloj que solo avanza cuando la prueba lo dice.
type waitClock struct{ ns atomic.Int64 }

func (c *waitClock) now() time.Time          { return fixedNow.Add(time.Duration(c.ns.Load())) }
func (c *waitClock) advance(d time.Duration) { c.ns.Add(int64(d)) }

func recordOf(work string, res Result) string {
	return filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
}

func checkPaused(t *testing.T, record, reason string, at time.Time) {
	t.Helper()
	rec, err := ReadRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	want := ""
	if reason != "" {
		want = at.Format(time.RFC3339Nano)
	}
	if rec.PausedReason != reason || rec.PausedAt != want {
		t.Fatalf("record: motivo %q desde %q, esperaba %q desde %q", rec.PausedReason, rec.PausedAt, reason, want)
	}
}

// checkWaits comprueba los eventos de espera: motivo y duración, en orden.
func checkWaits(t *testing.T, telemetry, reason string, durations ...time.Duration) {
	t.Helper()
	evs := telemetryEvents(t, telemetry, stageWait)
	if len(evs) != len(durations) {
		t.Fatalf("%d eventos de espera, esperaba %d: %v", len(evs), len(durations), evs)
	}
	for i, d := range durations {
		if evs[i]["motivo"] != reason || evs[i]["duration_ms"] != float64(d.Milliseconds()) || evs[i]["role"] != nil {
			t.Errorf("espera %d: %v, esperaba %s durante %s", i, evs[i], reason, d)
		}
	}
}

func TestEsperaFirma(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"levels":{"C":["src/"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".blackfactory.json")
	git(t, repo, "commit", "-qm", "nivel C en src")
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	var clock waitClock
	o := opts(repo, vault, work, agents, &log)
	o.Now = clock.now
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageHITL {
		t.Fatalf("esperaba HITL: %+v %v\n%s", res, err, log.String())
	}
	record := recordOf(work, res)
	checkPaused(t, record, waitSignature, fixedNow)

	// Reanudar sin la aprobación no termina la espera ni cambia su inicio.
	clock.advance(30 * time.Minute)
	if _, err := Resume(t.Context(), o, record); err == nil {
		t.Fatal("sin aprobación no se debe continuar")
	}
	checkPaused(t, record, waitSignature, fixedNow)
	checkWaits(t, o.Telemetry, waitSignature)

	st, err := riskgate.GetStatus(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := riskgate.Approve(res.TaskDir, "Ana", st.Result, clock.now()); err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Hour)
	if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StageIntegrated {
		t.Fatalf("reanudación tras aprobar: %+v %v\n%s", res, err, log.String())
	}
	checkWaits(t, o.Telemetry, waitSignature, 90*time.Minute)
	checkPaused(t, record, "", time.Time{}) // tarea terminada: no espera nada
}

// La corrida se detiene en el triaje por un fallo del proveedor. La segunda
// reanudación parte del record tal como queda si la primera se interrumpe.
func TestEsperaProveedorSeCuentaUnaVez(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason string
		cause  error
		wait   time.Duration
	}{
		{waitQuota, ErrQuota, 45 * time.Minute},
		{waitNetwork, ErrNetwork, 7*time.Minute + 1500*time.Millisecond},
		{waitOther, ErrTimeout, time.Minute},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "CONSULTA", false)
			ok := agents["intake"].(MockAgent)
			agents["intake"] = MockAgent{ID: "caido", Fn: func(AgentRequest) (string, error) {
				return "", fmt.Errorf("proveedor: %w", tc.cause)
			}}
			var log bytes.Buffer
			var clock waitClock
			o := opts(repo, vault, work, agents, &log)
			o.Now = clock.now
			ready := make(chan time.Time)
			close(ready)
			o.NetworkAfter = func(time.Duration) <-chan time.Time { return ready }
			res, err := Run(t.Context(), o)
			if err != nil || res.Stage != StagePaused {
				t.Fatalf("esperaba una pausa: %+v %v\n%s", res, err, log.String())
			}
			record := recordOf(work, res)
			checkPaused(t, record, tc.reason, fixedNow)

			var midway []byte // el record mientras trabaja la primera reanudación
			agents["intake"] = MockAgent{ID: ok.ID, Fam: ok.Fam, Fn: func(req AgentRequest) (string, error) {
				if midway == nil {
					midway, _ = os.ReadFile(record)
				}
				return ok.Fn(req)
			}}
			clock.advance(tc.wait)
			if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StageConsulta {
				t.Fatalf("primera reanudación: %+v %v\n%s", res, err, log.String())
			}
			checkWaits(t, o.Telemetry, tc.reason, tc.wait)

			if err := os.WriteFile(record, midway, 0o644); err != nil {
				t.Fatal(err)
			}
			if rec, err := ReadRecord(record); err != nil || rec.Stage != StagePaused || rec.ResumeStage != StageIntake {
				t.Fatalf("cerrar la espera solo borra su marca: %+v %v", rec, err)
			}
			clock.advance(time.Hour)
			if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StageConsulta {
				t.Fatalf("segunda reanudación: %+v %v\n%s", res, err, log.String())
			}
			checkWaits(t, o.Telemetry, tc.reason, tc.wait)
		})
	}
}

// Si la corrida vuelve a detenerse, empieza otra espera con su propia duración.
func TestEsperaNuevaTrasOtraParada(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "CONSULTA", false)
	ok := agents["intake"]
	agents["intake"] = MockAgent{ID: "sin-cuota", Fn: func(AgentRequest) (string, error) { return "", ErrQuota }}
	var log bytes.Buffer
	var clock waitClock
	o := opts(repo, vault, work, agents, &log)
	o.Now = clock.now
	res, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	record := recordOf(work, res)
	clock.advance(10 * time.Minute)
	if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StagePaused {
		t.Fatalf("esperaba otra pausa: %+v %v", res, err)
	}
	checkPaused(t, record, waitQuota, fixedNow.Add(10*time.Minute))
	agents["intake"] = ok
	clock.advance(5 * time.Minute)
	if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StageConsulta {
		t.Fatalf("reanudación: %+v %v\n%s", res, err, log.String())
	}
	checkWaits(t, o.Telemetry, waitQuota, 10*time.Minute, 5*time.Minute)
}

// Un record sin fecha, con una fecha no válida o posterior a ahora se reanuda
// igual, pero no emite ninguna espera.
func TestEsperaRecordSinFechaValida(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]string{
		"antiguo":  "",
		"ilegible": "ayer",
		"futura":   fixedNow.Add(48 * time.Hour).Format(time.RFC3339Nano),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "CONSULTA", false)
			ok := agents["intake"]
			agents["intake"] = MockAgent{ID: "sin-cuota", Fn: func(AgentRequest) (string, error) { return "", ErrQuota }}
			var log bytes.Buffer
			var clock waitClock
			o := opts(repo, vault, work, agents, &log)
			o.Now = clock.now
			res, err := Run(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			record := recordOf(work, res)
			rec, err := ReadRecord(record)
			if err != nil {
				t.Fatal(err)
			}
			rec.PausedAt = at
			if at == "" {
				rec.PausedReason = ""
			}
			if err := writeRecord(record, rec); err != nil {
				t.Fatal(err)
			}
			if raw, _ := os.ReadFile(record); at == "" && strings.Contains(string(raw), "paused_") {
				t.Fatalf("un record antiguo no lleva la marca:\n%s", raw)
			}
			agents["intake"] = ok
			clock.advance(time.Hour)
			if res, err := Resume(t.Context(), o, record); err != nil || res.Stage != StageConsulta {
				t.Fatalf("reanudación: %+v %v\n%s", res, err, log.String())
			}
			checkWaits(t, o.Telemetry, "")
		})
	}
}

func TestEsperaMotivos(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		stage string
		cause error
		want  string
	}{
		{StageHITL, nil, "persona:firma"},
		{StageSpecApproval, nil, "persona:especificacion"},
		{StageAclarar, nil, "persona:aclaracion"},
		{StagePaused, ErrQuota, "cuota"},
		{StagePaused, fmt.Errorf("%w: %w", ErrNetwork, ErrQuota), "cuota"},
		{StagePaused, ErrNetwork, "red"},
		{StagePaused, ErrTimeout, "otra"},
		{StageBuilding, errors.New("fallo"), "otra"},
		{StageHITL, errors.New("fallo al integrar"), "otra"},
		{StageIncomplete, nil, "otra"},
		{StageEscalated, nil, "otra"},
		{StageNeedsAction, nil, "otra"},
		{StageReady, nil, "otra"},
		{StageIntegrated, nil, ""},
		{StageShortPR, nil, ""},
		{StageConsulta, nil, ""},
		{StageAborted, nil, ""},
	} {
		if got := waitReason(tc.stage, tc.cause); got != tc.want {
			t.Errorf("%s (%v): %q, esperaba %q", tc.stage, tc.cause, got, tc.want)
		}
	}
}

// Una telemetría que no se puede escribir no cambia el resultado.
func TestTiemposTelemetriaNoEscribible(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	exec := func(blocked bool) Result {
		repo, vault, work := setup(t)
		agents, _ := mockFactory(t, "FTD", true)
		var log bytes.Buffer
		o := opts(repo, vault, work, agents, &log)
		if blocked {
			file := filepath.Join(t.TempDir(), "ocupado") // un archivo donde iría la carpeta
			if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			o.Telemetry = filepath.Join(file, "events.jsonl")
		}
		res, err := Run(t.Context(), o)
		if err != nil {
			t.Fatalf("%v\n%s", err, log.String())
		}
		if got := git(t, repo, "show", "main:src/a.txt"); got != "uno\ndos\ntres" {
			t.Errorf("contenido integrado: %q", got)
		}
		if _, err := os.Stat(o.Telemetry); (err == nil) == blocked {
			t.Errorf("telemetría en %s: %v", o.Telemetry, err)
		}
		return res
	}
	want, got := exec(false), exec(true)
	if want.Stage != StageIntegrated || got.Stage != want.Stage || got.Cycles != want.Cycles || len(got.Missing) != len(want.Missing) {
		t.Fatalf("la telemetría cambió el resultado: %+v, esperaba %+v", got, want)
	}
}
