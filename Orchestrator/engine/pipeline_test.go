package orchestrator

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	approver "blackfactory/approver"
	brain "blackfactory/brain"
	builder "blackfactory/builder"
	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
	"blackfactory/riskgate"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

var fixedNow = time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

var reChunkID = regexp.MustCompile(`Implementa el chunk (\S+) en tu`)

// mockFactory devuelve agentes simulados que hacen lo que haría cada rol.
// reworkFirst: el revisor de calidad pide una corrección en la primera ronda.
func mockFactory(t *testing.T, lane string, reworkFirst bool) (map[string]Agent, *int32) {
	var rounds int32
	same := func(id string, fn func(AgentRequest) (string, error)) Agent {
		return MockAgent{ID: id, Fam: "familia-a", Fn: fn}
	}
	other := func(id string, fn func(AgentRequest) (string, error)) Agent {
		return MockAgent{ID: id, Fam: "familia-b", Fn: fn}
	}
	agents := map[string]Agent{
		"intake": same("intake", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("intake debe ser de solo lectura")
			}
			auth := "yes"
			if lane == "CONSULTA" {
				auth = "no"
			}
			return `Aquí va: {"authorizes_change":"` + auth + `","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":[]}`, nil
		}),
		"spec": same("spec", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("spec debe ser de solo lectura")
			}
			return `{"intent":"Añadir la segunda línea al archivo.","scope":"Dentro: src/a.txt. Fuera: lo demás.","checklist":[{"task":"Añadir la línea dos","check":"el archivo contiene dos"}],"next":"Construir."}`, nil
		}),
		"prep": same("prep", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("prep debe ser de solo lectura")
			}
			ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
			var parts []string
			for _, m := range ids {
				if strings.Contains(m[1], "integracion") {
					parts = append(parts, `"`+m[1]+`":{"verify":["test -f src/a.txt"],"failure_proof":"sin el archivo, test sale con 1"}`)
				} else {
					parts = append(parts, `"`+m[1]+`":{"verify":["grep -q dos src/a.txt"],"red":["grep -q dos src/a.txt"],"failure_proof":"sin la línea, grep sale con 1"}`)
				}
			}
			return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
		}),
		"chef": same("chef", func(req AgentRequest) (string, error) {
			if !req.Edit || len(req.AddDirs) > 0 {
				t.Error("el chef edita solo su worktree, sin directorios adicionales")
			}
			m := reChunkID.FindStringSubmatch(req.Prompt)
			if m == nil {
				return "", nil
			}
			switch {
			case strings.HasPrefix(m[1], "01_"):
				os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\n"), 0o644)
			case strings.Contains(m[1], "_rework_"):
				os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\ntres\n"), 0o644)
			}
			return "hecho", nil
		}),
		"reviewer:quality": other("quality", func(req AgentRequest) (string, error) {
			if req.Edit {
				t.Error("un revisor debe ser de solo lectura")
			}
			n := atomic.AddInt32(&rounds, 1)
			if reworkFirst && n == 1 {
				return "- [P1] src/a.txt:2 — falta la línea tres — el consumidor espera tres líneas", nil
			}
			return "[✅ LGTM]", nil
		}),
	}
	for _, r := range []string{"reviewer:security", "reviewer:ux", "reviewer:ui"} {
		agents[r] = other(r, func(AgentRequest) (string, error) { return "[✅ LGTM]", nil })
	}
	return agents, &rounds
}

func setup(t *testing.T) (repo, vault, work string) {
	t.Helper()
	base := t.TempDir()
	repo = filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("uno\n"), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")
	vault = filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	return repo, vault, filepath.Join(base, "bf")
}

func opts(repo, vault, work string, agents map[string]Agent, log *bytes.Buffer) Options {
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	return Options{FactoryRoot: root, Request: "Añade la línea dos a src/a.txt", Title: "Linea dos", Repo: repo, Vault: vault, Project: "demo",
		WorkDir: work, Telemetry: filepath.Join(work, "events.jsonl"), Target: "main", Tests: []string{"test -f src/a.txt"}, AutoDecide: true, Agents: agents, EnforceDistinct: true,
		Now: func() time.Time { return fixedNow }, Log: log}
}

// E2E 1→6 con un REWORK real: el panel pide una corrección, entra al anillo
// como chunk propio, el segundo panel aprueba y se integra en main.
func TestRunEndToEndWithRework(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, rounds := mockFactory(t, "FTD", true)
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if res.Stage != StageIntegrated || res.Cycles != 2 || *rounds != 2 {
		t.Fatalf("resultado: %+v (rondas %d)\n%s", res, *rounds, log.String())
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "src", "a.txt")); string(got) != "uno\ndos\ntres\n" {
		t.Fatalf("main debe tener la corrección integrada: %q", got)
	}
	ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
	if !strings.Contains(string(ev), `"project":"demo"`) {
		t.Fatalf("cada evento lleva su proyecto:\n%s", ev)
	}
	for _, w := range []string{`"stage":"1_Intake"`, `"stage":"5_Cycle_Approver"`, `"outcome":"REWORK"`, `"outcome":"APPROVE"`, `"stage":"6_Filtro_de_Riesgo"`} {
		if !strings.Contains(string(ev), w) {
			t.Fatalf("falta %s en events.jsonl:\n%s", w, ev)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "runs", filepath.Base(strings.TrimSuffix(res.WorkItem, ".md"))+".json")); err != nil {
		t.Fatal("debe quedar el registro de la ejecución")
	}
	lines := strings.Split(strings.TrimSpace(string(ev)), "\n")
	foundGate := false
	for _, line := range lines {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event["stage"] != "6_Filtro_de_Riesgo" || event["actor"] != "gate" {
			continue
		}
		foundGate = true
		for _, key := range []string{"level", "soft_notes"} {
			if _, ok := event[key]; !ok {
				t.Errorf("falta %q en el evento del gate: %s", key, line)
			}
		}
	}
	if !foundGate {
		t.Fatal("falta el evento del gate en events.jsonl")
	}
	// Una sola línea task_closed, la última, con el resumen de toda la tarea.
	if n := strings.Count(string(ev), `"event":"task_closed"`); n != 1 || !strings.Contains(lines[len(lines)-1], `"event":"task_closed"`) {
		t.Fatalf("esperaba un único task_closed al final (hay %d):\n%s", n, ev)
	}
	var tc TaskClosed
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &tc); err != nil {
		t.Fatal(err)
	}
	if tc.FinalStage != StageIntegrated || tc.WorkItemID != strings.TrimSuffix(filepath.Base(res.WorkItem), ".md") || tc.TargetRepo != "demo" ||
		tc.GateRoute != GateRouteFast || tc.ReviewCycles != 2 || !tc.HadRework || tc.QAAttempts < 1 {
		t.Fatalf("task_closed incoherente: %+v", tc)
	}
}

func TestHITLRunRecord(t *testing.T) {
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
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageHITL {
		t.Fatalf("esperaba HITL: %+v %v\n%s", res, err, log.String())
	}
	record := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	got, err := os.ReadFile(filepath.Join(res.TaskDir, "gate", "run_record"))
	if err != nil || !filepath.IsAbs(record) || string(got) != record+"\n" {
		t.Fatalf("run_record = %q, %v, quiero %q", got, err, record+"\n")
	}
	if rec, err := ReadRecord(record); err != nil || rec.TaskDir != res.TaskDir || rec.Stage != StageHITL {
		t.Fatalf("registro HITL: %+v, %v", rec, err)
	}
	want := "bf resume " + record + " — o en un solo paso: 6_Filtro_de_Riesgo/gate approve " + res.TaskDir + ` --by "…" --resume`
	if !strings.HasSuffix(res.Message, want) {
		t.Fatalf("faltan las opciones de reanudación en %q", res.Message)
	}
}

func TestTelemetryRelativeBecomesAbsolute(t *testing.T) {
	agents, _ := mockFactory(t, "FTD", false)
	o := opts("repo", "vault", t.TempDir(), agents, &bytes.Buffer{})
	o.Telemetry = filepath.Join("logs", "events.jsonl")
	want, err := filepath.Abs(o.Telemetry)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.defaults(); err != nil {
		t.Fatal(err)
	}
	if o.Telemetry != want {
		t.Fatalf("Telemetry tras defaults = %q, quiero %q", o.Telemetry, want)
	}
	r := run{o: o, res: Result{WorkItem: "WI-1.md"}}
	if err := r.save(); err != nil {
		t.Fatal(err)
	}
	rec, err := ReadRecord(r.recordPath())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Telemetry != want {
		t.Errorf("Telemetry en el registro = %q, quiero %q", rec.Telemetry, want)
	}
}

func TestResumeHITLInheritsTelemetry(t *testing.T) {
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
	o := opts(repo, vault, work, agents, &log)
	telemetry := filepath.Join(t.TempDir(), "runner.jsonl")
	o.Telemetry = telemetry
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageHITL {
		t.Fatalf("esperaba HITL: %+v %v\n%s", res, err, log.String())
	}
	id := strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")
	record := filepath.Join(work, "runs", id+".json")
	if rec, err := ReadRecord(record); err != nil || rec.Telemetry != telemetry {
		t.Fatalf("telemetría guardada = %q, %v, quiero %q", rec.Telemetry, err, telemetry)
	}
	st, err := riskgate.GetStatus(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := riskgate.Approve(res.TaskDir, "Ana", st.Result, fixedNow); err != nil {
		t.Fatal(err)
	}

	// Otro binario, sin --telemetry ni una llamada previa a ApplyRecordDefaults.
	o.FactoryRoot, o.Telemetry = t.TempDir(), ""
	if resumed, err := Resume(t.Context(), o, record); err != nil || resumed.Stage != StageIntegrated {
		t.Fatalf("reanudación tras aprobar: %+v %v\n%s", resumed, err, log.String())
	}
	events, err := os.ReadFile(telemetry)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(events), []byte("\n"))
	var tc TaskClosed
	if err := json.Unmarshal(lines[len(lines)-1], &tc); err != nil {
		t.Fatal(err)
	}
	if tc.Event != EventTaskClosed || tc.WorkItemID != id || tc.FinalStage != StageIntegrated || tc.QAAttempts <= 0 || tc.GateRoute != GateRouteHuman {
		t.Fatalf("cierre incompleto en %s: %+v", telemetry, tc)
	}
}

func TestHITLRewritesRunRecord(t *testing.T) {
	work, task := t.TempDir(), t.TempDir()
	for _, id := range []string{"WI-1", "WI-2"} {
		r := run{o: Options{WorkDir: work}, res: Result{TaskDir: task, WorkItem: id + ".md"}}
		res, err := r.stopForHITL([]string{"nivel C"})
		if err != nil || res.Stage != StageHITL {
			t.Fatalf("%s: esperaba HITL, obtuve %+v, %v", id, res, err)
		}
		want := filepath.Join(work, "runs", id+".json") + "\n"
		got, err := os.ReadFile(filepath.Join(task, "gate", "run_record"))
		if err != nil || string(got) != want {
			t.Fatalf("run_record = %q, %v, quiero %q", got, err, want)
		}
	}
}

func TestHITLRunRecordWarning(t *testing.T) {
	for _, op := range []string{"MkdirAll", "WriteFile"} {
		t.Run(op, func(t *testing.T) {
			r := run{o: Options{WorkDir: t.TempDir()}, res: Result{TaskDir: t.TempDir(), WorkItem: "WI-1.md"}}
			dir := filepath.Join(r.res.TaskDir, "gate")
			if op == "MkdirAll" {
				if err := os.WriteFile(dir, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				// Ocupa el destino si los permisos de solo lectura no impiden escribir.
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					dir = filepath.Join(dir, "run_record")
				}
				if err := os.MkdirAll(dir, 0o555); err != nil {
					t.Fatal(err)
				}
			}
			res, err := r.stopForHITL([]string{"nivel C"})
			if err != nil || res.Stage != StageHITL {
				t.Fatalf("esperaba HITL sin error, obtuve %+v, %v", res, err)
			}
			record := r.recordPath()
			rec, err := ReadRecord(record)
			if err != nil || rec.Stage != StageHITL || rec.TaskDir != res.TaskDir {
				t.Fatalf("registro HITL: %+v, %v", rec, err)
			}
			msg, warning, ok := strings.Cut(res.Message, " (aviso: no se pudo escribir gate/run_record: ")
			if !ok || !strings.HasPrefix(msg, "revisión humana obligatoria: nivel C.") || !strings.HasSuffix(msg, " --resume") ||
				!strings.Contains(warning, dir) || !strings.HasSuffix(warning, "; usa bf resume "+record+" tras aprobar)") {
				t.Fatalf("mensaje HITL con aviso inesperado: %q", res.Message)
			}
		})
	}
}

func TestLevelCNotesAndResumeAfterApproval(t *testing.T) {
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
	chef := agents["chef"].(MockAgent)
	agents["chef"] = MockAgent{ID: chef.ID, Fam: chef.Fam, Fn: func(req AgentRequest) (string, error) {
		if err := os.WriteFile(filepath.Join(req.WorkDir, "src", "a_test.go"), []byte("package app\nfunc deduplicate() {}\n"), 0o644); err != nil {
			return "", err
		}
		return chef.Fn(req)
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageHITL {
		t.Fatalf("esperaba HITL: %+v %v\n%s", res, err, log.String())
	}
	st, err := riskgate.GetStatus(res.TaskDir)
	if err != nil || st.Cleared {
		t.Fatalf("esperaba aprobación pendiente: %+v %v", st, err)
	}
	g := st.Result
	if len(g.Reasons) != 1 || !strings.HasPrefix(g.Reasons[0], "nivel C (HITL fijo)") ||
		len(g.SoftNotes) != 1 || !strings.Contains(g.SoftNotes[0], "deduplicación") || !strings.HasSuffix(g.SoftNotes[0], " [prueba]") {
		t.Fatalf("motivos %q, notas %q", g.Reasons, g.SoftNotes)
	}
	if !strings.Contains(res.Message, g.Reasons[0]) || strings.Contains(res.Message, "deduplicación") || !strings.Contains(res.Message, "--resume") {
		t.Fatalf("mensaje HITL: %s", res.Message)
	}
	events, err := os.ReadFile(o.Telemetry)
	if err != nil {
		t.Fatal(err)
	}
	foundGate := false
	for _, line := range bytes.Split(bytes.TrimSpace(events), []byte("\n")) {
		var event struct {
			Actor     string   `json:"actor"`
			Reasons   []string `json:"reasons"`
			SoftNotes []string `json:"soft_notes"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if event.Actor != "gate" {
			continue
		}
		foundGate = true
		if !slices.Equal(event.Reasons, g.Reasons) || !slices.Equal(event.SoftNotes, g.SoftNotes) {
			t.Fatalf("evento del gate incoherente con la decisión: %+v", event)
		}
	}
	if !foundGate {
		t.Fatal("falta el evento del gate")
	}
	link, err := os.ReadFile(filepath.Join(res.TaskDir, "gate", "run_record"))
	if err != nil {
		t.Fatal(err)
	}
	record := strings.TrimSpace(string(link))
	if _, err := Resume(t.Context(), o, record); err == nil || !strings.Contains(err.Error(), "aprobación humana vigente") {
		t.Fatalf("esperaba rechazo por falta de aprobación, recibí %v", err)
	}
	if _, err := riskgate.Approve(res.TaskDir, "Ana", g, fixedNow); err != nil {
		t.Fatal(err)
	}
	if resumed, err := Resume(t.Context(), o, record); err != nil || resumed.Stage != StageIntegrated {
		t.Fatalf("reanudación tras aprobar: %+v %v\n%s", resumed, err, log.String())
	}
}

func TestChefNeedsClarification(t *testing.T) {
	for _, out := range []string{
		"¿Qué regla prevalece?", "Hay una CONTRADICCIÓN.", "El pedido contradice el plan.",
		"Falta autorización.", "Detecté un bloqueo.", "Estoy BLOQUEADO.", "Me detengo.",
		"Detengo y pregunto al Autor.", "Necesito confirmar el alcance.", "Stop and ask.",
		"Falta una aclaración.",
	} {
		if !chefNeedsClarification(out) {
			t.Errorf("no detectó la pregunta o el bloqueo en %q", out)
		}
	}
	for _, out := range []string{"", "Falló el test.", "¿Pasó el test? Falló."} {
		if chefNeedsClarification(out) {
			t.Errorf("pausa inesperada para %q", out)
		}
	}
}

func TestRunAutoDecideChefQuestion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	chef := agents["chef"]
	calls := 0
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		calls++
		return "  Hay una contradicción.\n¿Debo consultar a chef@example.com antes de editar?  ", nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	st, err := loadState(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	c := st.Chunks[0]
	const clean = "Hay una contradicción.\n¿Debo consultar a [REDACTED:G4:email_address] antes de editar?"
	want := "chef bloqueado o con pregunta en " + c.ID + ": " + strings.ReplaceAll(clean, "\n", " ")
	if res.Stage != StageAclarar || res.Message != want {
		t.Errorf("etapa = %s, mensaje = %q, se esperaba aclarar con %q", res.Stage, res.Message, want)
	}
	events, err := os.ReadFile(o.Telemetry)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(events, []byte(`"task_closed"`)) {
		t.Errorf("la pausa cerró la tarea:\n%s", events)
	}
	if calls != 1 || len(c.Attempts) != 1 {
		t.Fatalf("llamadas al chef = %d, intentos = %d", calls, len(c.Attempts))
	}
	att := c.Attempts[0]
	if att.N != 1 || att.QAPassed || att.ChefOutput != clean {
		t.Errorf("intento %d, QA PASS = %v, chef_output = %q", att.N, att.QAPassed, att.ChefOutput)
	}
	if v := att.Verdict; v == nil || v.Decision != ring.RetryChunk || v.Revert || v.Comment != "bf: chef declaró bloqueo o pregunta; pausa para el Autor" {
		t.Errorf("veredicto antes de la pausa = %+v", v)
	}

	// Resuelta la duda, bf resume debe continuar el mismo chunk en el intento 2.
	agents["chef"] = chef
	record := (&run{o: o, res: res}).recordPath()
	resumed, err := Resume(t.Context(), o, record)
	if err != nil || resumed.Stage != StageIntegrated {
		t.Fatalf("al reanudar: %+v, error = %v\n%s", resumed, err, log.String())
	}
	st, err = loadState(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	attempts := st.Chunks[0].Attempts
	if len(attempts) != 2 || attempts[0].ChefOutput != clean || attempts[1].N != 2 ||
		!attempts[1].QAPassed || attempts[1].ChefOutput != "hecho" {
		t.Fatalf("intentos después de reanudar: %+v", attempts)
	}
	if strings.Contains(log.String(), "ADVERTENCIA: este intento no tiene revisión G5 manual") {
		t.Errorf("auto-decide emitió el recordatorio G5 durante la pausa o la reanudación:\n%s", log.String())
	}
}

func TestRunAutoDecideChefOrdinaryFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	// La comprobación roja pasa sin la entrega. QA falla sin un comando
	// fallido que active el aborto anticipado por repetición (R13).
	prep := agents["prep"].(MockAgent)
	agents["prep"] = MockAgent{ID: prep.ID, Fam: prep.Fam, Fn: func(req AgentRequest) (string, error) {
		out, err := prep.Fn(req)
		return strings.ReplaceAll(out, "grep -q dos", "grep -q uno"), err
	}}
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return "Falló la verificación.", nil
	}}
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	st, err := loadState(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	attempts := st.Chunks[0].Attempts
	if res.Stage != StageAborted || len(attempts) != 3 {
		t.Fatalf("etapa = %s, intentos = %d", res.Stage, len(attempts))
	}
	for i, want := range []ring.Decision{ring.RetryChunk, ring.RetryChunk, ring.Abort} {
		if v := attempts[i].Verdict; v == nil || v.Decision != want {
			t.Errorf("intento %d: veredicto = %+v, se esperaba %s", i+1, v, want)
		}
	}
}

func TestRunAbortsOnNotExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	// Antes de la entrega, test sale con 1. Con el nuevo archivo de prueba,
	// tanto la verificación como la roja llegan al ejecutable inexistente.
	const cmd = "test -f src/a_test.go && ./bf-am28-no-existe"
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{cmd}, red: []string{cmd}})
	calls := 0
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		calls++
		return "hecho", os.WriteFile(filepath.Join(req.WorkDir, "src", "a_test.go"), []byte("package app\n"), 0o644)
	}}
	var log bytes.Buffer
	res, err := Run(t.Context(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	st, err := loadState(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	attempts := st.Chunks[0].Attempts
	if calls != 1 || len(attempts) != 1 || res.Stage != StageAborted {
		t.Fatalf("llamadas al chef = %d, intentos = %d, etapa = %s", calls, len(attempts), res.Stage)
	}
	v := attempts[0].Verdict
	if attempts[0].QAPassed || v == nil || v.Decision != ring.Abort ||
		!strings.HasPrefix(v.Comment, "bf: el comando no se pudo ejecutar") ||
		!strings.Contains(v.Comment, cmd) || !strings.Contains(v.Comment, "127") || !strings.Contains(res.Message, v.Comment) {
		t.Fatalf("intento = %+v, veredicto = %+v, mensaje final = %q", attempts[0], v, res.Message)
	}
}

func TestAutoDecideNotExecutableWithValidRed(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	// El grep sale con 1 tanto en prepare como en la roja. Solo con la
	// entrega se llega al comando inexistente en la verificación.
	const cmd = "grep -q dos src/a.txt && ./bf-am28-no-existe"
	for _, tc := range []struct {
		name string
		want ring.Decision
	}{
		{"solo 127", ring.Abort},
		{"127 con violación de alcance", ring.RetryChunk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "FTD", false)
			var prompts []string
			agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{cmd}, red: []string{cmd}})
			if tc.want == ring.RetryChunk {
				chef := agents["chef"].(MockAgent)
				agents["chef"] = MockAgent{ID: chef.ID, Fam: chef.Fam, Fn: func(req AgentRequest) (string, error) {
					if err := os.WriteFile(filepath.Join(req.WorkDir, "fuera.txt"), []byte("x"), 0o644); err != nil {
						return "", err
					}
					return chef.Fn(req)
				}}
			}
			var log bytes.Buffer
			res, err := Run(t.Context(), opts(repo, vault, work, agents, &log))
			if err != nil || res.Stage != StageAborted {
				t.Fatalf("resultado = %+v, error = %v\n%s", res, err, log.String())
			}
			st, err := loadState(res.TaskDir)
			if err != nil {
				t.Fatal(err)
			}
			attempts := st.Chunks[0].Attempts
			first := attempts[0]
			if first.QAPassed || len(first.Evidence) != 1 || first.Evidence[0].ExitCode != 127 ||
				len(first.RedEvidence) != 1 || first.RedEvidence[0].ExitCode != 1 ||
				first.Verdict == nil || first.Verdict.Decision != tc.want {
				t.Fatalf("se esperaba %s en el primer intento: %+v", tc.want, first)
			}
			if tc.want == ring.Abort {
				if len(attempts) != 1 || !strings.Contains(res.Message, notExecutablePrefix) {
					t.Fatalf("intentos = %d, mensaje = %q", len(attempts), res.Message)
				}
			} else if !slices.Equal(first.ScopeViolations, []string{"fuera.txt"}) || strings.Contains(res.Message, notExecutablePrefix) {
				t.Fatalf("violaciones = %v, mensaje = %q", first.ScopeViolations, res.Message)
			}
		})
	}
}

func TestRunAbortsOnRepeatedFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	calls := 0
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		calls++
		out := fmt.Sprintf("  entrega %d de chef@example.com\n", calls)
		return out, os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ntres\n"), 0o644)
	}}
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	st, err := loadState(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	attempts := st.Chunks[0].Attempts
	if calls != 2 || len(attempts) != 2 || res.Stage != StageAborted {
		t.Fatalf("llamadas al chef = %d, intentos = %d, etapa = %s", calls, len(attempts), res.Stage)
	}
	for i, att := range attempts {
		want := fmt.Sprintf("entrega %d de [REDACTED:G4:email_address]", i+1)
		if att.ChefOutput != want {
			t.Errorf("chef_output del intento %d = %q, se esperaba %q", i+1, att.ChefOutput, want)
		}
	}
	verdict := attempts[1].Verdict
	if verdict == nil || !strings.Contains(verdict.Comment, "mismo fallo") || !strings.Contains(res.Message, verdict.Comment) {
		t.Fatalf("veredicto = %+v, mensaje final = %q", verdict, res.Message)
	}
}

func TestRunProjectTestsInIntegrationChunk(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	const simple = "test -s src/a.txt"
	const loop = `for line in uno dos; do grep -qx "$line" src/a.txt || exit 1; done`
	const skipped = "test -n `pwd`"
	const taskChunk = "# Chunk 01: Añadir la línea dos\n\n" +
		"- *Descripción:* Añadir la línea dos\n" +
		"- *Criterio de aceptación:* el archivo contiene dos\n" +
		"- *Verificación:* `grep -q dos src/a.txt`\n" +
		"- *Comprobación roja:* `grep -q dos src/a.txt`\n" +
		"- *Prueba de que puede fallar:* sin la línea, grep sale con 1\n"
	const integrationChunk = "# Chunk 02: Integración: suite completa y revisión del alcance\n\n" +
		"- *Descripción:* Integración: suite completa y revisión del alcance\n" +
		"- *Criterio de aceptación:* Suite completa en verde y solo archivos de «Puede modificar» cambiados respecto a la rama base\n" +
		"- *Verificación:* `test -f src/a.txt`%s\n" +
		"- *Prueba de que puede fallar:* sin el archivo, test sale con 1\n"
	for _, tc := range []struct {
		name, extra string
		tests       []string
	}{
		{name: "sin --test"},
		{name: "con --test", tests: []string{simple, loop, skipped}, extra: " ; `" + simple + "` ; `" + loop + "`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "FTD", false)
			var log bytes.Buffer
			o := opts(repo, vault, work, agents, &log)
			o.Target = ""
			o.Tests = tc.tests
			res, err := Run(context.Background(), o)
			if err != nil || res.Stage != StageReady {
				t.Fatalf("%+v %v\n%s", res, err, log.String())
			}
			for id, want := range map[string]string{"01_anadir-la-linea-dos": taskChunk, "02_integracion": fmt.Sprintf(integrationChunk, tc.extra)} {
				got, err := os.ReadFile(filepath.Join(res.TaskDir, "chunks", id+".md"))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s.md:\n%s\nesperado:\n%s", id, got, want)
				}
			}
			warning := fmt.Sprintf("aviso: la prueba del proyecto %q tiene acentos graves y no entra en el chunk de integracion; se sigue ejecutando en gate integrate", skipped)
			if strings.Contains(log.String(), warning) != (len(tc.tests) > 0) {
				t.Errorf("aviso inesperado o ausente:\n%s", log.String())
			}
		})
	}
}

func TestRunReusesProjectTestAtHeadAndRerunsOnMerge(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	// Los dos worktrees comparten el registro sin ensuciar el árbol de trabajo.
	const suite = `git rev-parse HEAD >> "$(git rev-parse --git-common-dir)/ejecuciones"`
	o.Tests = []string{suite}
	base := git(t, repo, "rev-parse", "HEAD")
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("integración: %+v %v\n%s", res, err, log.String())
	}
	raw, err := os.ReadFile(filepath.Join(res.TaskDir, "reverify.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rv builder.Reverification
	if err := json.Unmarshal(raw, &rv); err != nil {
		t.Fatal(err)
	}
	if !rv.Passed || !slices.ContainsFunc(rv.Results, func(c builder.CheckResult) bool {
		return strings.HasSuffix(c.Chunk, "_integracion") && c.Command == suite && c.Reused && c.ExitCode == 0
	}) {
		t.Fatalf("reverify debía reutilizar la prueba del proyecto: %+v", rv)
	}
	runs, err := os.ReadFile(filepath.Join(repo, ".git", "ejecuciones"))
	if err != nil {
		t.Fatal(err)
	}
	// La comprobación previa de prepare la ejecuta una vez sobre la base, sin cambios.
	want := []string{base, rv.Head, git(t, repo, "rev-parse", "main")}
	if got := strings.Fields(string(runs)); !slices.Equal(got, want) {
		t.Fatalf("ejecuciones de --test en %v, esperaba comprobación previa, QA e integración en %v", got, want)
	}
}

func TestRunStopsOnConsulta(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "CONSULTA", false)
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageConsulta {
		t.Fatalf("%+v %v", res, err)
	}
	// Una consulta no es una tarea cerrada: no emite task_closed.
	if ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl")); strings.Contains(string(ev), `"task_closed"`) {
		t.Fatalf("consulta no debe emitir task_closed:\n%s", ev)
	}
}

func TestRunRequiresAPersonWithoutAutoDecide(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.AutoDecide = false
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "requiere una persona") {
		t.Fatalf("sin --auto-decide ni persona debe detenerse: %v", err)
	}
}

func TestReviewerMustBeAnotherFamily(t *testing.T) {
	t.Parallel()
	agents, _ := mockFactory(t, "FTD", false)
	agents["reviewer:security"] = MockAgent{ID: "x", Fam: "familia-a"}
	if err := CheckDistinctFamilies(agents); err == nil || !strings.Contains(err.Error(), "reviewer:security") {
		t.Fatalf("un revisor de la familia del constructor debe rechazarse: %v", err)
	}
}

func TestCLIAgentCommands(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		a    CLIAgent
		edit bool
		want string
	}{
		{CLIAgent{Provider: "claude", Model: "opus"}, true, "--permission-mode acceptEdits --allowedTools Read,Edit,Write,Grep,Glob --disallowedTools Bash"},
		{CLIAgent{Provider: "claude"}, false, "--setting-sources user --no-session-persistence --allowedTools Read,Grep,Glob --disallowedTools Bash,Edit,Write"},
		{CLIAgent{Provider: "codex"}, true, "exec --json --skip-git-repo-check --sandbox workspace-write -C /w"},
		{CLIAgent{Provider: "codex"}, false, "--sandbox read-only"},
		{CLIAgent{Provider: "codex"}, false, "--ignore-user-config -"},
		{CLIAgent{Provider: "claude"}, false, `--strict-mcp-config --settings {"disableAllHooks":true} --disable-slash-commands`},
		{CLIAgent{Provider: "agy", Model: "gemini-pro"}, false, "-p hola --output-format json --settings {\"permissions\":{\"allow\":[]}} --add-dir /x --model gemini-pro"},
		{CLIAgent{Provider: "agy"}, true, `--mode accept-edits --sandbox --settings {"permissions":{"allow":["command(*)"]}}`},
		{CLIAgent{Provider: "agy"}, false, `--settings {"permissions":{"allow":[]}}`},
	} {
		req := AgentRequest{WorkDir: "/w", Prompt: "hola", Edit: c.edit}
		if !c.edit {
			req.AddDirs = []string{"/x"}
		}
		cmd, _, err := c.a.command(ctx, req)
		if err != nil || !strings.Contains(strings.Join(cmd.Args, " "), c.want) {
			t.Fatalf("%s: %v %v", c.a.Provider, cmd.Args, err)
		}
	}
	if _, _, err := (CLIAgent{Provider: "otro"}).command(ctx, AgentRequest{}); err == nil {
		t.Fatal("proveedor desconocido")
	}
}

// Sin imágenes, los argumentos y el stdin de cada proveedor son exactamente los
// de siempre: las listas van escritas enteras para detectar cualquier cambio.
func TestCLIAgentCommandsWithoutImagesUnchanged(t *testing.T) {
	t.Parallel()
	const (
		claudeRO   = "Bash,Edit,Write,NotebookEdit,WebFetch,WebSearch,Agent,Task"
		claudeEdit = "Bash,WebFetch,WebSearch,NotebookEdit,Agent,Task"
	)
	for _, c := range []struct {
		name  string
		a     CLIAgent
		edit  bool
		args  []string
		stdin string
	}{
		{"claude", CLIAgent{Provider: "claude", Model: "opus"}, false,
			[]string{"claude", "-p", "--output-format", "json", "--setting-sources", "user", "--no-session-persistence",
				"--allowedTools", "Read,Grep,Glob", "--disallowedTools", claudeRO, "--add-dir", "/x", "--model", "opus",
				"--strict-mcp-config", "--settings", `{"disableAllHooks":true}`, "--disable-slash-commands"}, "hola"},
		{"claude-edit", CLIAgent{Provider: "claude"}, true,
			[]string{"claude", "-p", "--output-format", "json", "--setting-sources", "user", "--no-session-persistence",
				"--permission-mode", "acceptEdits", "--allowedTools", "Read,Edit,Write,Grep,Glob", "--disallowedTools", claudeEdit,
				"--strict-mcp-config", "--settings", `{"disableAllHooks":true}`, "--disable-slash-commands"}, "hola"},
		{"codex", CLIAgent{Provider: "codex", Model: "gpt-x", Effort: "high"}, false,
			[]string{"codex", "exec", "--json", "--skip-git-repo-check", "--sandbox", "read-only", "-C", "/w", "--add-dir", "/x",
				"-m", "gpt-x", "-c", "model_reasoning_effort=high", "--ignore-user-config", "-"}, "hola"},
		{"codex-edit", CLIAgent{Provider: "codex"}, true,
			[]string{"codex", "exec", "--json", "--skip-git-repo-check", "--sandbox", "workspace-write", "-C", "/w",
				"--ignore-user-config", "-"}, "hola"},
		{"agy", CLIAgent{Provider: "agy", Model: "gemini-pro", Effort: "high"}, false,
			[]string{"agy", "-p", "hola", "--output-format", "json", "--settings", `{"permissions":{"allow":[]}}`,
				"--effort", "high", "--add-dir", "/x", "--model", "gemini-pro"}, ""},
		{"agy-edit", CLIAgent{Provider: "agy"}, true,
			[]string{"agy", "-p", "hola", "--output-format", "json", "--mode", "accept-edits", "--sandbox",
				"--settings", `{"permissions":{"allow":["command(*)"]}}`}, ""},
	} {
		for _, images := range [][]string{nil, {}} {
			req := AgentRequest{Role: "r", WorkDir: "/w", Prompt: "hola", Edit: c.edit, Images: images}
			if !c.edit {
				req.AddDirs = []string{"/x"}
			}
			cmd, stdin, err := c.a.command(context.Background(), req)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if !slices.Equal(cmd.Args, c.args) || stdin != c.stdin {
				t.Errorf("%s: los argumentos sin imágenes cambiaron:\n got %q (stdin %q)\nwant %q (stdin %q)", c.name, cmd.Args, stdin, c.args, c.stdin)
			}
		}
	}
}

func TestCLIAgentImages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	work, task := filepath.Join(root, "w"), filepath.Join(root, "tarea")
	images := []string{filepath.Join(task, "iris", "inicio", "screen.png"), filepath.Join(work, "control.png")}
	base := AgentRequest{Role: "reviewer:ui", WorkDir: work, AddDirs: []string{task}, Prompt: "revisa"}
	with := base
	with.Images = images
	build := func(t *testing.T, a CLIAgent, req AgentRequest) ([]string, string) {
		t.Helper()
		cmd, stdin, err := a.command(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", a.Provider, err)
		}
		return cmd.Args, stdin
	}
	// wantPrompt exige el prompt original seguido de cada ruta en su línea.
	wantPrompt := func(t *testing.T, prompt string) {
		t.Helper()
		if !strings.HasPrefix(prompt, "revisa\n") {
			t.Fatalf("el prompt original debe conservarse al principio: %q", prompt)
		}
		for _, img := range images {
			if strings.Count(prompt, "- "+img+"\n") != 1 {
				t.Fatalf("falta la ruta %s en el prompt: %q", img, prompt)
			}
		}
	}

	t.Run("codex", func(t *testing.T) {
		// Sin modelo ni esfuerzo: -i no puede quedar justo antes del «-» final.
		args, stdin := build(t, CLIAgent{Provider: "codex"}, with)
		want := []string{"codex", "exec", "--json", "--skip-git-repo-check", "--sandbox", "read-only", "-C", work, "--add-dir", task,
			"-i", images[0], "-i", images[1], "--ignore-user-config", "-"}
		if !slices.Equal(args, want) || stdin != "revisa" {
			t.Fatalf("codex:\n got %q (stdin %q)\nwant %q", args, stdin, want)
		}
		comma := base
		comma.Images = []string{filepath.Join(task, "a,b.png")}
		if _, _, err := (CLIAgent{Provider: "codex"}).command(context.Background(), comma); err == nil {
			t.Fatal("codex partiría una ruta con coma: debe ser un error")
		}
	})
	t.Run("claude", func(t *testing.T) {
		a := CLIAgent{Provider: "claude", Model: "opus"}
		plain, _ := build(t, a, base)
		args, stdin := build(t, a, with)
		if !slices.Equal(args, plain) {
			t.Fatalf("las imágenes no deben cambiar los argumentos de claude:\n got %q\nwant %q", args, plain)
		}
		wantPrompt(t, stdin)
	})
	t.Run("agy", func(t *testing.T) {
		a := CLIAgent{Provider: "agy", Model: "gemini-pro"}
		plain, _ := build(t, a, base)
		args, stdin := build(t, a, with)
		if stdin != "" || len(args) != len(plain) || args[1] != "-p" {
			t.Fatalf("agy: %q (stdin %q)", args, stdin)
		}
		wantPrompt(t, args[2])
		plain[2] = args[2] // solo puede cambiar el prompt
		if !slices.Equal(args, plain) {
			t.Fatalf("las imágenes solo deben cambiar el prompt de agy:\n got %q\nwant %q", args, plain)
		}
	})
	t.Run("edicion", func(t *testing.T) {
		edit := AgentRequest{Role: "chef", WorkDir: work, Prompt: "edita", Edit: true, Images: images[1:]}
		for _, p := range []string{"claude", "codex", "agy", "opencode", "grok"} {
			if _, _, err := (CLIAgent{Provider: p}).command(context.Background(), edit); err == nil || !strings.Contains(err.Error(), "imágenes") {
				t.Errorf("%s: Edit con imágenes debe ser un error: %v", p, err)
			}
		}
		called := false
		mock := MockAgent{ID: "chef", Fn: func(AgentRequest) (string, error) { called = true; return "", nil }}
		if _, err := mock.Run(context.Background(), edit); err == nil || called {
			t.Errorf("el agente simulado debe rechazar Edit con imágenes: %v", err)
		}
	})
	t.Run("gratuitos", func(t *testing.T) {
		for _, p := range []string{"opencode", "grok"} {
			req := AgentRequest{Role: "intake", WorkDir: work, Prompt: "x", Images: images[1:]}
			if _, _, err := (CLIAgent{Provider: p}).command(context.Background(), req); err == nil || !strings.Contains(err.Error(), "no admite imágenes") {
				t.Errorf("%s: %v", p, err)
			}
		}
	})
	t.Run("fuera-de-los-directorios", func(t *testing.T) {
		for _, img := range []string{filepath.Join(root, "otra", "x.png"), filepath.Join(task, "..", "x.png"), task + "2" + string(filepath.Separator) + "x.png", "relativa.png"} {
			req := base
			req.Images = []string{img}
			for _, p := range []string{"claude", "codex", "agy"} {
				if _, _, err := (CLIAgent{Provider: p}).command(context.Background(), req); err == nil {
					t.Errorf("%s: la imagen %q debía rechazarse", p, img)
				}
			}
		}
	})
}

// Un prompt que solo supera el tope de agy al sumar las rutas de las imágenes
// también pasa al archivo temporal, y las rutas siguen en el argumento.
func TestAgyRunSpillsPromptWithImages(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	script := filepath.Join(t.TempDir(), "fake-agy.sh")
	body := `#!/bin/sh
file=$(printf "%s" "$2" | tr ' ' '\n' | grep '^\.bf-prompt-.*\.tmp$' | head -n 1)
[ -f "$file" ] || { echo '{"status":"ERROR","error":"sin archivo de prompt"}'; exit 1; }
printf "%s" "$2" | grep -q '^- .*/control\.png$' || { echo '{"status":"ERROR","error":"sin la ruta de la imagen"}'; exit 1; }
printf '{"status":"OK","response":"leidos:%s"}\n' "$(wc -c < "$file" | tr -d ' ')"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	size := agyMaxPrompt(runtime.GOOS) - 1
	req := AgentRequest{Role: "reviewer:ui", WorkDir: work, Prompt: strings.Repeat("x", size), Images: []string{filepath.Join(work, "control.png")}}
	var res AgentResult
	err := retryTextBusy(func() (err error) {
		res, err = CLIAgent{Provider: "agy", Binary: script}.Run(context.Background(), req)
		return err
	})
	if err != nil || res.Output != fmt.Sprintf("leidos:%d", size) {
		t.Fatalf("respuesta %q, error %v", res.Output, err)
	}
}

func TestDefaultModelChains(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "workflows", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	const (
		sonnet = "claude:claude-sonnet-5-5"
		opus   = "claude:claude-opus-5-5"
		gemini = "agy:gemini-4-hydrogen-high"
		astra  = "codex:gpt-6.3-astra"
	)
	for role, want := range map[string][]string{
		"intake":            {sonnet, gemini},
		"spec":              {opus, astra},
		"prep":              {opus, astra},
		"chef":              {astra, opus, gemini},
		"reviewer:security": {opus, gemini, astra},
		"reviewer:quality":  {gemini, sonnet, astra},
		"reviewer:ux":       {gemini, sonnet, astra},
		"reviewer:ui":       {opus, gemini, astra},
	} {
		rc := cfg.Roles[role]
		got := []string{rc.Provider + ":" + rc.Model}
		for _, fb := range rc.AllFallbacks() {
			got = append(got, fb.Provider+":"+fb.Model)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: modelos %v, esperaba %v", role, got, want)
		}
	}
}

func TestSwarmReviewCommands(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "workflows", "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range RequiredRoles {
		rc := cfg.Roles[role]
		if rc.Swarm {
			t.Errorf("%s: swarm debe estar desactivado por defecto en models.json", role)
		}
		if role == "chef" && rc.TimeoutMinutes != 25 {
			t.Errorf("chef: timeout_minutes=%d, esperaba 25", rc.TimeoutMinutes)
		}
		if role != "chef" && rc.TimeoutMinutes != 15 {
			t.Errorf("%s: timeout_minutes=%d, esperaba 15", role, rc.TimeoutMinutes)
		}
		all := append([]RoleConfig{rc}, rc.AllFallbacks()...)
		for i := range all {
			provider := &all[i]
			provider.Binary = "stub"
			agent, err := cliAgent(*provider)
			if err != nil {
				t.Fatal(err)
			}
			cmd, stdin, err := agent.(CLIAgent).command(context.Background(), AgentRequest{Role: role, Prompt: "informe"})
			if err != nil {
				t.Fatal(err)
			}
			usesSwarm := strings.HasPrefix(stdin, "/swarm ")
			for _, arg := range cmd.Args {
				usesSwarm = usesSwarm || strings.HasPrefix(arg, "/swarm ")
			}
			if usesSwarm {
				t.Errorf("%s (%s): /swarm no debe activarse por defecto", role, provider.Provider)
			}
		}
	}
	// Opt-in explícito: Swarm: true sigue funcionando en agy.
	cmd, _, err := (CLIAgent{Provider: "agy", Swarm: true}).command(context.Background(), AgentRequest{Role: "reviewer:quality", Prompt: "informe"})
	if err != nil || cmd.Args[1] != "-p" || !strings.HasPrefix(cmd.Args[2], "/swarm ") || !strings.HasSuffix(cmd.Args[2], "informe") {
		t.Fatalf("swarm opt-in en agy: err=%v args=%v", err, cmd.Args)
	}
	// Verifica que la cadena de respaldos real de models.json sea viable respecto a familias disjuntas.
	stubCfg := cfg
	stubCfg.Roles = map[string]RoleConfig{}
	for role, rc := range cfg.Roles {
		rc.Binary = "stub"
		fbs := rc.AllFallbacks()
		for i := range fbs {
			fbs[i].Binary = "stub"
		}
		rc.Fallback = nil
		rc.Fallbacks = fbs
		stubCfg.Roles[role] = rc
	}
	builtAgents, err := BuildAgents(stubCfg)
	if err != nil {
		t.Fatalf("BuildAgents(models.json): %v", err)
	}
	builtChains, err := BuildFallbackChains(stubCfg)
	if err != nil {
		t.Fatalf("BuildFallbackChains(models.json): %v", err)
	}
	if err := CheckFallbackViability(builtAgents, builtChains); err != nil {
		t.Fatalf("CheckFallbackViability(models.json): %v", err)
	}
}

func TestEditRoleRejectsExtraDirs(t *testing.T) {
	t.Parallel()
	if _, _, err := (CLIAgent{Provider: "codex"}).command(context.Background(), AgentRequest{Role: "chef", WorkDir: "/w", Edit: true, AddDirs: []string{"/tarea"}}); err == nil {
		t.Fatal("un rol de edición con directorios adicionales podría escribir en ellos")
	}
}

func TestApplyHelpersSanitize(t *testing.T) {
	t.Parallel()
	if inline("# Encabezado\n- [x] hecho") != "Encabezado - [ ] hecho" {
		t.Fatalf("%q", inline("# Encabezado\n- [x] hecho"))
	}
	if _, err := cmdValue("echo `id`"); err == nil {
		t.Fatal("un comando con acentos graves no es válido")
	}
	var a intakeAnswer
	if err := extractJSON(`{"authorizes_change":"yes","otro":1}`, &a); err == nil {
		t.Fatal("claves desconocidas deben rechazarse")
	}
}

func approveASDDWithoutSignature(t *testing.T, repo, vault, work string, log *bytes.Buffer) (Options, Result, string) {
	t.Helper()
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":["Formato de la línea — condiciona: el test de aceptación"]}`, nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, "plan ASDD") {
			return `{"approach":"Añadir la línea en src/a.txt.","tasks":[{"task":"Añadir la línea dos","check":"el archivo contiene dos"}]}`, nil
		}
		return specReply(1), nil
	}}
	o := opts(repo, vault, work, agents, log)
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageSpecApproval {
		t.Fatalf("ASDD debe detenerse para la aprobación humana: %+v %v\n%s", res, err, log.String())
	}
	raw, _ := os.ReadFile(res.Doc)
	if strings.Contains(string(raw), "status: approved") {
		t.Fatal("ningún agente puede aprobar la spec")
	}
	// Una persona resuelve la decisión y aprueba.
	os.WriteFile(res.Doc, []byte(strings.Replace(string(raw), "- [ ] Formato de la línea (condiciona: el test de aceptación)", "- [x] Formato de la línea (condiciona: el test de aceptación) — texto plano", 1)), 0o644)
	if err := specwriter.Approve(res.Doc, "Ana", fixedNow); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	return o, res, rec
}

func TestASDDRequiresSignatureFromRepo(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pub := base64.StdEncoding.EncodeToString(der)
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"approver_keys":["`+pub+`"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".blackfactory.json")
	git(t, repo, "commit", "-qm", "Exigir firma de aprobación")
	var log bytes.Buffer
	o, res, rec := approveASDDWithoutSignature(t, repo, vault, work, &log)
	if !strings.Contains(res.Message, "--repo") || !strings.Contains(res.Message, repo) {
		t.Errorf("la parada debe indicar el repositorio que exige la firma: %s", res.Message)
	}
	o.Repo = "" // Resume recupera el repositorio del registro.
	stopped, err := Resume(context.Background(), o, rec)
	if err == nil || !strings.Contains(err.Error(), "approval_sig") || stopped.Stage != StageSpecApproval || stopped.Doc != res.Doc {
		t.Fatalf("una spec sin firma no debe pasar al plan: %+v %v\n%s", stopped, err, log.String())
	}
	t.Run("reanudar el mismo registro tras firmar", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("comandos POSIX en los chunks de prueba")
		}
		sign := func(msg []byte) (string, error) {
			hash := sha256.Sum256(msg)
			sig, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
			return base64.StdEncoding.EncodeToString(sig), err
		}
		if err := specwriter.ApproveSigned(res.Doc, "Ana", fixedNow, repo, sign); err != nil {
			t.Fatal(err)
		}
		done, err := Resume(context.Background(), o, rec)
		if err != nil || done.Stage != StageIntegrated || !strings.Contains(filepath.ToSlash(done.Doc), "/plans/") {
			t.Fatalf("la spec firmada debe pasar al plan y completar la integración: %+v %v\n%s", done, err, log.String())
		}
	})
}

func TestASDDStopsForApprovalThenResumes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	var log bytes.Buffer
	o, _, rec := approveASDDWithoutSignature(t, repo, vault, work, &log)
	// El record guarda los parámetros de la corrida para que bf resume no
	// tenga que repetirlos.
	saved, err := ReadRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	absRepo, _ := filepath.Abs(repo)
	if saved.Repo != absRepo || saved.Target != "main" || len(saved.Tests) != 1 || !saved.AutoDecide {
		t.Fatalf("record sin los parámetros de la corrida: %+v", saved)
	}
	if absWork, _ := filepath.Abs(work); WorkDirFromRecord(rec) != absWork {
		t.Fatalf("WorkDirFromRecord = %q, quiero %q", WorkDirFromRecord(rec), absWork)
	}
	// Reanudar sin repo ni directorio de trabajo: salen del record.
	o.Repo, o.WorkDir = "", ""
	res2, err := Resume(context.Background(), o, rec)
	if err != nil || res2.Stage != StageIntegrated || !strings.Contains(filepath.ToSlash(res2.Doc), "/plans/") {
		t.Fatalf("resume: %+v %v\n%s", res2, err, log.String())
	}
}

// ftdReply es la respuesta JSON de un redactor de FTD simulado.
// scope es un texto o una lista.
func ftdReply(scope any, open, assumptions []string) string {
	m := map[string]any{"intent": "Añadir la segunda línea.", "scope": scope, "next": "Construir.",
		"checklist": []taskLine{{Task: "Añadir la línea dos", Check: "el archivo contiene dos"}}}
	if open != nil {
		m["open_decisions"] = open
	}
	if assumptions != nil {
		m["assumptions"] = assumptions
	}
	return jsonText(m)
}

// testRecs son n recomendaciones completas, una por decisión.
func testRecs(n int) []recommendation {
	var out []recommendation
	for i := 1; i <= n; i++ {
		out = append(out, recommendation{Order: i, Recommendation: fmt.Sprintf("opción %d", i), Reason: fmt.Sprintf("motivo %d", i),
			Alternative: fmt.Sprintf("alternativa %d", i), Tradeoff: fmt.Sprintf("pérdida %d", i)})
	}
	return out
}

// testRecText es lo que BF escribe bajo la decisión i con testRecs.
func testRecText(i int) string {
	return fmt.Sprintf("  - Recomendación: opción %[1]d\n  - Motivo: motivo %[1]d\n  - Alternativa: alternativa %[1]d (se pierde: pérdida %[1]d)\n", i)
}

// testSpecAnswer es una respuesta válida del redactor de specs para un pedido
// concreto con n decisiones pendientes.
func testSpecAnswer(n int) specAnswer {
	return specAnswer{WhatUserCanDo: "Leer dos líneas.", ExpectedResult: "El archivo tiene la línea dos.", Reference: "ejemplo acordado",
		MustRespect: "El formato actual.", Proves: "grep de la línea.", OutOfScope: "Otras líneas.", Recommendations: testRecs(n)}
}

func specReply(n int) string { return jsonText(testSpecAnswer(n)) }

// testPieces es una propuesta de n piezas: la primera pedida, la segunda
// recortable y las demás de la primera entrega.
func testPieces(n int) []proposalPiece {
	var out []proposalPiece
	for i := 1; i <= n; i++ {
		p := proposalPiece{Name: fmt.Sprintf("Pieza %d", i), Value: fmt.Sprintf("aporte %d", i), Origin: originProposed, Stage: stageFirst}
		switch i {
		case 1:
			p.Origin = originAsked
		case 2:
			p.Stage = stageOptional
		}
		out = append(out, p)
	}
	return out
}

// decisionAgents simula un redactor de FTD que da replies[n] en su llamada n
// (la última se repite) y uno de specs que llama a spec. Devuelve los prompts
// del primero y las llamadas al chef.
func decisionAgents(t *testing.T, spec func() (string, error), replies ...string) (map[string]Agent, *[]string, *int) {
	t.Helper()
	agents, _ := mockFactory(t, "FTD", false)
	prompts, chefCalls, prepAtFirst := []string{}, 0, 0
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtFirst)
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, "Spec ASDD actual (dato)") {
			return spec()
		}
		prompts = append(prompts, req.Prompt)
		return replies[min(len(prompts), len(replies))-1], nil
	}}
	return agents, &prompts, &chefCalls
}

const (
	decFormato = "Formato de la línea — condiciona: el test de aceptación"
	decLectura = "Quién la lee — condiciona: los permisos del archivo"
)

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// checkDecideFirst comprueba que el mensaje de la parada nombra spec decide, con
// la ruta de la spec, antes que spec approve.
func checkDecideFirst(t *testing.T, res Result) {
	t.Helper()
	decide := strings.Index(res.Message, "2_Spec_Writer/spec decide '"+res.Doc+"'")
	approve := strings.Index(res.Message, "2_Spec_Writer/spec approve '"+res.Doc+"'")
	if decide < 0 || approve < 0 || decide > approve {
		t.Errorf("con decisiones pendientes, spec decide va antes que spec approve: %s", res.Message)
	}
}

// Sin decisiones pendientes el mensaje solo pide aprobar.
func TestSpecApprovalMessageWithoutDecisions(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return jsonText(map[string]any{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false",
			"clarification_question": "", "affected_paths": []string{"src/"}, "open_decisions": []string{decFormato}}), nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		// Una persona resolvió la decisión antes de que se redactara la spec.
		specs, _ := filepath.Glob(filepath.Join(vault, "projects", "demo", "specs", "*.md"))
		if len(specs) != 1 {
			return "", fmt.Errorf("specs: %v", specs)
		}
		raw, err := os.ReadFile(specs[0])
		if err != nil {
			return "", err
		}
		resolved := regexp.MustCompile(`(?m)^- \[ \] (.+)$`).ReplaceAllString(string(raw), "- [x] $1 — resuelta")
		if err := os.WriteFile(specs[0], []byte(resolved), 0o644); err != nil {
			return "", err
		}
		return specReply(0), nil
	}}
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageSpecApproval {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	if strings.Contains(res.Message, "spec decide") || !strings.Contains(res.Message, "2_Spec_Writer/spec approve ") {
		t.Errorf("sin decisiones pendientes no se nombra spec decide: %s", res.Message)
	}
}

// checkPromoted comprueba la parada en spec-approval tras promover el FTD:
// WorkItem en ASDD con exactamente want, FTD promovido y una sola spec con
// todas pendientes.
func checkPromoted(t *testing.T, vault string, res Result, want ...string) {
	t.Helper()
	if res.Stage != StageSpecApproval || res.TaskDir != "" {
		t.Fatalf("debe detenerse en spec-approval sin tarea: %+v", res)
	}
	for _, m := range []string{"spec approve", "bf resume", fmt.Sprintf("%d decisión(es) esperan", len(want))} {
		if !strings.Contains(res.Message, m) {
			t.Fatalf("falta %q en el mensaje: %s", m, res.Message)
		}
	}
	checkDecideFirst(t, res)
	w, err := intake.Load(res.WorkItem)
	if err != nil || w.Lane != intake.LaneASDD || !slices.Equal(w.OpenDecisions, want) {
		t.Fatalf("WorkItem: carril %q, decisiones %q, %v", w.Lane, w.OpenDecisions, err)
	}
	specs, _ := filepath.Glob(filepath.Join(vault, "projects", "demo", "specs", "*.md"))
	if len(specs) != 1 || specs[0] != res.Doc {
		t.Fatalf("una sola spec (%s): %v", res.Doc, specs)
	}
	spec := readText(t, res.Doc)
	if n := waitingDecisions(spec); n != len(want) {
		t.Fatalf("%d decisiones pendientes, se esperaban %d:\n%s", n, len(want), spec)
	}
	for _, d := range want {
		if what, dep, ok := intake.ParseDecision(d); ok {
			d = what + " (condiciona: " + dep + ")"
		}
		if n := strings.Count(spec, "- [ ] "+d+"\n"); n != 1 {
			t.Fatalf("%q aparece %d veces en la spec:\n%s", d, n, spec)
		}
	}
	for name, s := range map[string]string{"WorkItem": w.Raw, "spec": spec} {
		if n := strings.Count(s, "al redactar el FTD aparecieron decisiones pendientes"); n != 1 {
			t.Fatalf("%s: el motivo aparece %d veces:\n%s", name, n, s)
		}
	}
	if !strings.Contains(spec, "El formato actual.") || !strings.Contains(spec, "status: draft") {
		t.Fatalf("la spec debe quedar redactada y sin aprobar:\n%s", spec)
	}
	ftd := readText(t, filepath.Join(vault, "projects", "demo", "ftd", "linea-dos.md"))
	if !strings.Contains(ftd, "status: promoted") || strings.Contains(ftd+spec, "Decisión tomada") {
		t.Fatalf("el FTD debe quedar promovido:\n%s", ftd)
	}
}

// Dos decisiones del redactor, una ya presente en el WorkItem sin decir qué
// condiciona: llegan a la persona en la spec y no se construye nada.
func TestRunFTDOpenDecisionsStopAtSpecApproval(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	specCalls := 0
	agents, prompts, chefCalls := decisionAgents(t, func() (string, error) {
		// Sección solo con la cita del FTD: no es contenido propio y el gate pide
		// otro intento, que conserva la cita una sola vez.
		if specCalls++; specCalls == 1 {
			return strings.Replace(specReply(3), "El formato actual.", "", 1), nil
		}
		return specReply(3), nil
	}, ftdReply("Dentro: src/a.txt.", []string{decFormato, decLectura}, []string{"La línea va al final porque es lo habitual"}))
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":["Color del texto","Formato de la línea"]}`, nil
	}}
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	checkPromoted(t, vault, res, "Color del texto", decFormato, decLectura)
	if *chefCalls != 0 || len(*prompts) != 1 || specCalls != 2 {
		t.Fatalf("chef %d, redactor de FTD %d, redactor de spec %d", *chefCalls, len(*prompts), specCalls)
	}
	for _, want := range []string{"open_decisions", "assumptions", "la seguridad, el coste u otro sistema"} {
		if !strings.Contains((*prompts)[0], want) {
			t.Errorf("falta %q en el prompt del redactor", want)
		}
	}
	rec, err := ReadRecord(filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json"))
	if err != nil || rec.Stage != StageSpecApproval || rec.Doc != res.Doc {
		t.Fatalf("registro: %+v %v", rec, err)
	}
}

// bf resume termina una promoción cortada en cualquier punto, sin volver a
// preguntar al redactor del FTD, sin duplicar decisiones ni crear otra spec.
func TestResumeCompletesCutPromotion(t *testing.T) {
	t.Parallel()
	for _, cut := range []string{"antes del WorkItem", "tras el WorkItem", "tras la spec", "tras marcar el FTD", "al redactar la spec"} {
		t.Run(cut, func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			quota, wiBefore := true, ""
			agents, prompts, chefCalls := decisionAgents(t, func() (string, error) {
				if quota {
					return "", fmt.Errorf("spec: %w", ErrQuota)
				}
				return specReply(2), nil
			}, ftdReply("Dentro: src/a.txt.", []string{decFormato, decLectura}, nil))
			writer := agents["spec"].(MockAgent)
			agents["spec"] = MockAgent{ID: writer.ID, Fam: writer.Fam, Fn: func(req AgentRequest) (string, error) {
				if wiBefore == "" { // primera llamada: el WorkItem triado, aún en FTD
					wis, _ := filepath.Glob(filepath.Join(work, "wi", "WI-*.md"))
					if len(wis) != 1 {
						return "", fmt.Errorf("WorkItems: %v", wis)
					}
					raw, err := os.ReadFile(wis[0])
					if err != nil {
						return "", err
					}
					wiBefore = string(raw)
				}
				return writer.Fn(req)
			}}
			var log bytes.Buffer
			o := opts(repo, vault, work, agents, &log)
			res, err := Run(context.Background(), o)
			if err != nil || res.Stage != StagePaused || res.ResumeStage != StageDocDraft {
				t.Fatalf("la spec sin cuota debe pausar: %+v %v\n%s", res, err, log.String())
			}

			// Se deshacen los pasos que el corte no dejó hacer.
			ftd := filepath.Join(vault, "projects", "demo", "ftd", "linea-dos.md")
			record := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
			write := func(path, content string) {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if cut != "al redactar la spec" {
				rec, err := ReadRecord(record)
				if err != nil {
					t.Fatal(err)
				}
				rec.Doc = ftd
				if err := writeRecord(record, rec); err != nil {
					t.Fatal(err)
				}
				if cut != "tras marcar el FTD" {
					write(ftd, strings.Replace(readText(t, ftd), "status: promoted", "status: in-progress", 1))
					if cut != "tras la spec" {
						if err := os.Remove(res.Doc); err != nil {
							t.Fatal(err)
						}
					}
				}
				if cut == "antes del WorkItem" {
					write(res.WorkItem, wiBefore)
				}
			}

			quota = false
			res, err = Resume(context.Background(), o, record)
			if err != nil {
				t.Fatalf("%v\n%s", err, log.String())
			}
			checkPromoted(t, vault, res, decFormato, decLectura)
			if *chefCalls != 0 || len(*prompts) != 1 {
				t.Fatalf("chef %d, redactor de FTD %d", *chefCalls, len(*prompts))
			}
		})
	}
}

// quotedRequest tiene encabezados iguales a los de los documentos.
const quotedRequest = "Añade la línea dos a src/a.txt\n\n## Scope\n\nsolo ese archivo\n\n## Expected result\n\ndos líneas en total"

// checkOnce comprueba que cada texto aparece exactamente una vez.
func checkOnce(t *testing.T, doc string, want ...string) {
	t.Helper()
	for _, w := range want {
		if n := strings.Count(doc, w); n != 1 {
			t.Errorf("%q aparece %d veces:\n%s", w, n, doc)
		}
	}
}

// El gate rechaza los tres intentos (la decisión heredada es de la persona) y
// el FTD conserva la petición citada y una sola copia del texto del agente.
func TestRunFTDRetriesKeepOneIntent(t *testing.T) {
	t.Parallel()
	repo, vault, work := setup(t)
	reply := jsonText(map[string]any{"intent": "Texto del redactor.\n### Motivo\nLo pide el consumidor.", "scope": "Dentro: src/a.txt.",
		"checklist": []taskLine{{Task: "Escribir la línea", Check: "el archivo la contiene"}}, "next": "Construir."})
	agents, prompts, chefCalls := decisionAgents(t, func() (string, error) {
		t.Error("sin decisiones del redactor no hay spec")
		return specReply(1), nil
	}, reply)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":["Color del texto"]}`, nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Request = quotedRequest
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "no queda listo tras 3 intento(s)") {
		t.Fatalf("la decisión heredada debe impedir construir: %v\n%s", err, log.String())
	}
	if len(*prompts) != 3 || *chefCalls != 0 {
		t.Fatalf("redactor %d, chef %d", len(*prompts), *chefCalls)
	}
	checkOnce(t, readText(t, filepath.Join(vault, "projects", "demo", "ftd", "linea-dos.md")),
		"~~~text\n"+quotedRequest+"\n~~~\n", "Texto del redactor.", "Motivo\n", "Lo pide el consumidor.",
		"Dentro: src/a.txt.", "- [ ] Decisión: Color del texto\n", "- [ ] Escribir la línea — ", "Construir.")
}

// Tres intentos de spec, nueva o promovida desde un FTD: una sola copia de cada
// texto del agente y una sola «Reference:», con el material citado intacto.
func TestRunSpecRetriesKeepOneCopy(t *testing.T) {
	t.Parallel()
	for _, promoted := range []bool{false, true} {
		t.Run(fmt.Sprintf("promovida=%t", promoted), func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			calls := 0
			agents, _, chefCalls := decisionAgents(t, func() (string, error) {
				calls++
				m := map[string]any{"what_user_can_do": "### Capacidad\nLeer dos líneas.", "expected_result": "El archivo termina en dos.\nReference: repetida\n- **reference:** otra más",
					"reference": "Reference: reference: ejemplo acordado", "must_respect": "El formato actual.", "proves": "grep de la línea.", "out_of_scope": "Otras líneas.",
					"recommendations": testRecs(1), "assumptions": []string{"La línea va al final"}}
				if calls < 3 {
					m["proves"] = "" // el gate pide otro intento
				}
				return jsonText(m), nil
			}, ftdReply("Dentro: src/a.txt.", []string{decFormato}, nil))
			if !promoted {
				agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
					return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/"],"open_decisions":["` + decFormato + `"]}`, nil
				}}
			}
			var log bytes.Buffer
			o := opts(repo, vault, work, agents, &log)
			o.Request = quotedRequest
			res, err := Run(context.Background(), o)
			if err != nil || res.Stage != StageSpecApproval || calls != 3 || *chefCalls != 0 {
				t.Fatalf("%+v %v (redactor %d, chef %d)\n%s", res, err, calls, *chefCalls, log.String())
			}
			spec := readText(t, res.Doc)
			checkOnce(t, spec, "~~~text\n"+quotedRequest+"\n~~~\n", "Capacidad\n", "Leer dos líneas.", "El archivo termina en dos.",
				"Reference: ejemplo acordado\n", "El formato actual.", "grep de la línea.", "Otras líneas.",
				"- [ ] Formato de la línea (condiciona: el test de aceptación)\n"+testRecText(1), "- Recomendación:", "- Supuesto: La línea va al final\n")
			checkOnce(t, strings.ToLower(spec), "reference:")
			if promoted {
				checkPromoted(t, vault, res, decFormato)
				checkOnce(t, spec, "~~~text\nDel FTD promovido (Intent):\n\nAñadir la segunda línea.\n~~~\n", "~~~text\nTrabajo ya hecho en el FTD promovido")
			}
		})
	}
}

// specRun corre un pedido ASDD con dos decisiones y un redactor de specs que da
// replies[n] en su llamada n (la última se repite). Devuelve también los
// prompts que recibió.
func specRun(t *testing.T, replies ...specAnswer) (Result, []string, error) {
	t.Helper()
	var raw []string
	for _, a := range replies {
		raw = append(raw, jsonText(a))
	}
	return specRunRaw(t, raw...)
}

// specRunRaw es specRun con las respuestas tal como las escribe el redactor.
func specRunRaw(t *testing.T, replies ...string) (Result, []string, error) {
	t.Helper()
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return jsonText(map[string]any{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false",
			"clarification_question": "", "affected_paths": []string{"src/"}, "open_decisions": []string{decFormato, decLectura}}), nil
	}}
	var prompts []string
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		prompts = append(prompts, req.Prompt)
		return replies[min(len(prompts), len(replies))-1], nil
	}}
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err == nil && res.Stage != StageSpecApproval {
		t.Fatalf("debe detenerse en spec-approval: %+v\n%s", res, log.String())
	}
	return res, prompts, err
}

// specReplyWith es specReply(2) con los campos de fields cambiados.
func specReplyWith(t *testing.T, fields map[string]any) string {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal([]byte(specReply(2)), &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		m[k] = v
	}
	return jsonText(m)
}

// Los apartados de texto que llegan como lista se aprovechan a la primera, como
// viñetas y en orden; si el gate pide otro intento, el texto queda una vez.
func TestRunSpecTextFieldsAsLists(t *testing.T) {
	t.Parallel()
	good := map[string]any{
		"must_respect": []string{"El formato actual.", "- El orden de las líneas.", "  ", "1. La codificación.", "El final\r\nsin espacios\n\ny con salto."},
		"proves":       []string{"grep de la línea.", "go test pasa."},
		"reference":    []string{"Reference: ejemplo acordado", "", "- guía interna"},
	}
	empty := map[string]any{"must_respect": good["must_respect"], "reference": good["reference"], "proves": []string{}}
	for name, replies := range map[string][]string{
		"una llamada":  {specReplyWith(t, good)},
		"dos intentos": {specReplyWith(t, empty), specReplyWith(t, good)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, prompts, err := specRunRaw(t, replies...)
			if err != nil || len(prompts) != len(replies) {
				t.Fatalf("%v (%d intentos, se esperaban %d)", err, len(prompts), len(replies))
			}
			spec := readText(t, res.Doc)
			checkOnce(t, spec,
				"\n- El formato actual.\n- El orden de las líneas.\n1. La codificación.\n- El final\n  sin espacios\n\n  y con salto.\n",
				"\n- grep de la línea.\n- go test pasa.\n", "\nReference: ejemplo acordado; guía interna\n",
				"El formato actual.", "El orden de las líneas.", "La codificación.", "grep de la línea.", "go test pasa.")
			checkOnce(t, strings.ToLower(spec), "reference:")
			checkPendingSpec(t, res.Doc, 2)
			if !strings.Contains(prompts[0], "must_respect, proves y out_of_scope son cada una un único texto") {
				t.Error("el prompt debe decir qué claves son un único texto")
			}
		})
	}
}

// Una lista con algo que no es texto se rechaza con un aviso claro y la
// respuesta corregida continúa.
func TestRunSpecRejectsListsWithoutText(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		value any
		want  string
	}{
		"número":        {[]any{"a", 7}, "el elemento 2 de la lista es un número"},
		"objeto":        {[]any{map[string]any{"a": "b"}}, "el elemento 1 de la lista es un objeto"},
		"lista anidada": {[]any{"a", []string{"b"}}, "el elemento 2 de la lista es una lista"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, prompts, err := specRunRaw(t, specReplyWith(t, map[string]any{"must_respect": tc.value}), specReply(2))
			if err != nil || len(prompts) != 2 {
				t.Fatalf("la respuesta corregida debe continuar: %v (%d intentos)", err, len(prompts))
			}
			_, feedback, _ := strings.Cut(prompts[1], "Tu respuesta no era el JSON pedido")
			for _, want := range []string{"se esperaba un texto o una lista de textos", tc.want} {
				if !strings.Contains(feedback, want) {
					t.Errorf("falta %q en el aviso: %s", want, feedback)
				}
			}
			checkPendingSpec(t, res.Doc, 2)
		})
	}
}

// Encabezados, casillas marcadas y secretos dentro de una lista reciben el mismo
// trato que en un texto.
func TestRunSpecSanitizesLists(t *testing.T) {
	t.Parallel()
	const want = "\n- Open decisions\n- [ ] hecho\n- [ ] otro\n"
	for name, proves := range map[string]any{
		"texto": "## - Open decisions\n- [x] hecho\n- [X] otro",
		"lista": []string{"## Open decisions", "[x] hecho", "- [X] otro"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, prompts, err := specRunRaw(t, specReplyWith(t, map[string]any{"proves": proves}))
			if err != nil || len(prompts) != 1 {
				t.Fatalf("%v (%d intentos)", err, len(prompts))
			}
			checkOnce(t, readText(t, res.Doc), want)
			checkPendingSpec(t, res.Doc, 2)
		})
	}

	secret := "ghp_" + strings.Repeat("a", 20)
	for name, value := range map[string]any{"secreto en texto": "- a\n- " + secret, "secreto en lista": []string{"a", secret}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, prompts, err := specRunRaw(t, specReplyWith(t, map[string]any{"proves": value}), specReply(2))
			if err != nil || len(prompts) != 2 || !strings.Contains(prompts[1], "El gate determinista rechazó el documento") {
				t.Fatalf("G4 debe pedir otro intento: %v (%d intentos)", err, len(prompts))
			}
			if strings.Contains(readText(t, res.Doc), secret) {
				t.Error("el secreto no debe quedar en la spec corregida")
			}
		})
	}
}

// El alcance de un FTD como lista se construye con una sola llamada.
func TestRunFTDScopeAsList(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, prompts, chefCalls := decisionAgents(t, func() (string, error) {
		t.Error("sin decisiones no hay spec")
		return specReply(0), nil
	}, ftdReply([]string{"Dentro: src/a.txt.", "", "* Fuera: lo demás.", "Sin cambios\nen otros archivos."}, nil, nil))
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageIntegrated || len(*prompts) != 1 || *chefCalls == 0 {
		t.Fatalf("%+v %v (redactor %d, chef %d)\n%s", res, err, len(*prompts), *chefCalls, log.String())
	}
	checkOnce(t, readText(t, res.Doc), "\n- Dentro: src/a.txt.\n* Fuera: lo demás.\n- Sin cambios\n  en otros archivos.\n",
		"Dentro: src/a.txt.", "Fuera: lo demás.", "en otros archivos.")
	if !strings.Contains((*prompts)[0], "intent, scope y next son cada una un único texto") {
		t.Error("el prompt debe decir qué claves son un único texto")
	}
}

// checkPendingSpec comprueba que la spec solo espera a la persona: want
// decisiones pendientes, contadas también en decisions_seeded; no se puede
// aprobar hasta resolverlas y, resueltas, el gate de contenido da OK.
func checkPendingSpec(t *testing.T, path string, want int) {
	t.Helper()
	spec := readText(t, path)
	if n := waitingDecisions(spec); n != want {
		t.Fatalf("%d decisiones pendientes, se esperaban %d:\n%s", n, want, spec)
	}
	checkOnce(t, spec, fmt.Sprintf("decisions_seeded: %d\n", want))
	if n := strings.Count(spec, "\n## "); n != len(specwriter.SpecSections) {
		t.Errorf("%d secciones:\n%s", n, spec)
	}
	full, err := specwriter.Gate(path, false)
	if err != nil || full.OK || !strings.Contains(issueLines(full.Issues), fmt.Sprintf("%d decisión(es) sin resolver", want)) {
		t.Fatalf("el gate completo debe contar %d pendientes: %+v %v", want, full, err)
	}
	content, err := specwriter.Gate(path, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range content.Issues {
		if i.Section != "## Open decisions" {
			t.Errorf("solo deben faltar las decisiones: %s", i)
		}
	}
	if err := specwriter.Approve(path, "Ana", fixedNow); err == nil {
		t.Fatal("una recomendación no resuelve la decisión: no se puede aprobar")
	}
	resolved := filepath.Join(filepath.Dir(path), "resuelta.md")
	if err := os.WriteFile(resolved, []byte(regexp.MustCompile(`(?m)^- \[ \] (.+)$`).ReplaceAllString(spec, "- [x] $1 — resuelta")), 0o644); err != nil {
		t.Fatal(err)
	}
	if content, err = specwriter.Gate(resolved, true); err != nil || !content.OK {
		t.Fatalf("con las decisiones resueltas el contenido debe dar OK: %+v %v", content, err)
	}
	if err := specwriter.Approve(resolved, "Ana", fixedNow); err != nil {
		t.Fatal(err)
	}
}

// Pedido concreto: cada recomendación bajo su decisión, sin propuesta ni
// decisión extra.
func TestRunSpecRecommendations(t *testing.T) {
	t.Parallel()
	a := testSpecAnswer(2)
	a.Recommendations[0], a.Recommendations[1] = a.Recommendations[1], a.Recommendations[0] // el orden lo da order
	a.Recommendations[0].DependsOn = 1
	a.Recommendations[0].MissingData = "cuántas personas leen el archivo"
	a.Assumptions = []string{"La línea va al final", "- Supuesto: La línea va al final"}
	res, prompts, err := specRun(t, a)
	if err != nil {
		t.Fatal(err)
	}
	checkDecideFirst(t, res)
	spec := readText(t, res.Doc)
	checkOnce(t, spec,
		"- [ ] Formato de la línea (condiciona: el test de aceptación)\n"+testRecText(1)+
			"- [ ] Quién la lee (condiciona: los permisos del archivo)\n"+
			strings.Replace(testRecText(2), "Motivo: ", "Motivo: Depende de la decisión 1. ", 1)+
			"  - Falta el dato: cuántas personas leen el archivo\n",
		"- Supuesto: La línea va al final\n")
	if !strings.Contains(sectionBody(spec, "## What it must respect"), "- Supuesto: ") {
		t.Errorf("el supuesto va en «What it must respect»:\n%s", spec)
	}
	if strings.Contains(spec, proposalHeading) || strings.Contains(spec, proposalDecision) {
		t.Errorf("un pedido concreto no lleva propuesta:\n%s", spec)
	}
	checkPendingSpec(t, res.Doc, 2)
	for _, want := range []string{"No resuelvas las «Open decisions»", "recommendations", "missing_data", "depends_on", "assumptions", "open_brief", "proposal", "no amplíes un pedido concreto"} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("falta %q en el prompt", want)
		}
	}
}

// Carta abierta: la propuesta añade una decisión, una sola vez aunque el gate
// pida otros intentos.
func TestRunSpecOpenBriefProposal(t *testing.T) {
	t.Parallel()
	good := testSpecAnswer(2)
	good.OpenBrief, good.Proposal = true, testPieces(maxProposal)
	retry := good
	retry.Proves = "" // el gate pide otro intento
	res, prompts, err := specRun(t, retry, retry, good)
	if err != nil || len(prompts) != 3 {
		t.Fatalf("%v (%d intentos)", err, len(prompts))
	}
	spec := readText(t, res.Doc)
	checkOnce(t, spec, proposalHeading+"\n\n- Pieza 1 (pedido, primera entrega): aporte 1\n- Pieza 2 (propuesto, recortable): aporte 2\n- Pieza 3 (propuesto, primera entrega): aporte 3\n",
		"- [ ] "+proposalDecision+"\n  - Recomendación: primera entrega: Pieza 1, Pieza 3, ", testRecText(1), testRecText(2))
	if !strings.Contains(sectionBody(spec, "## What the user can do"), proposalHeading) {
		t.Errorf("la propuesta va en «What the user can do»:\n%s", spec)
	}
	checkPendingSpec(t, res.Doc, 3)
}

// spec decide entiende lo que escribe applySpec: muestra cada recomendación, «sí»
// la toma salvo que falte un dato y, resueltas todas, la spec se puede aprobar.
func TestRunSpecThenDecideAndApprove(t *testing.T) {
	t.Parallel()
	a := testSpecAnswer(2)
	a.Recommendations[1].MissingData = "cuántas personas leen el archivo"
	a.OpenBrief, a.Proposal = true, testPieces(3)
	res, _, err := specRun(t, a)
	if err != nil {
		t.Fatal(err)
	}
	want := readText(t, res.Doc)
	for line, resolution := range map[string]string{
		"Formato de la línea (condiciona: el test de aceptación)": "opción 1 (recomendada)",
		"Quién la lee (condiciona: los permisos del archivo)":     "solo el equipo",
		proposalDecision: "primera entrega: Pieza 1, Pieza 3 (recomendada)",
	} {
		checkOnce(t, want, "- [ ] "+line+"\n")
		want = strings.Replace(want, "- [ ] "+line+"\n", "- [x] "+line+" — "+resolution+"\n", 1)
	}

	var out bytes.Buffer
	// El segundo «sí» no se admite (falta el dato) y se vuelve a preguntar.
	pending, err := specwriter.Decide(res.Doc, strings.NewReader("sí\nsí\nsolo el equipo\nsí\n"), &out)
	if err != nil || pending != 0 {
		t.Fatalf("quedan %d: %v\n%s", pending, err, out.String())
	}
	checkOnce(t, out.String(), "Recomendación: opción 1\n", "Recomendación: opción 2\n", "Falta el dato: cuántas personas leen el archivo\n",
		"No se admite: falta un dato", "Recomendación: primera entrega: Pieza 1, Pieza 3\n")
	if got := readText(t, res.Doc); got != want {
		t.Fatalf("solo deben cambiar las líneas de las decisiones:\n%s\nesperado:\n%s", got, want)
	}
	if err := specwriter.Approve(res.Doc, "Ana", fixedNow); err != nil {
		t.Fatal(err)
	}
	if rep, err := specwriter.Gate(res.Doc, false); err != nil || !rep.OK {
		t.Fatalf("decidida y aprobada, el gate completo debe pasar: %+v %v", rep, err)
	}
}

// Una respuesta incoherente se rechaza, el aviso del reintento lo explica y la
// respuesta corregida continúa.
func TestRunSpecRejectsBadAnswers(t *testing.T) {
	t.Parallel()
	open := func(a *specAnswer, pieces int) { a.OpenBrief, a.Proposal = true, testPieces(pieces) }
	for name, tc := range map[string]struct {
		change func(*specAnswer)
		want   string
	}{
		"ausente":                {func(a *specAnswer) { a.Recommendations = testRecs(1) }, "falta la recomendación de la decisión 2"},
		"repetida":               {func(a *specAnswer) { a.Recommendations[1].Order = 1 }, "la decisión 1 está repetida"},
		"fuera de rango":         {func(a *specAnswer) { a.Recommendations = testRecs(3) }, "order 3 está fuera de rango"},
		"sin alternativa":        {func(a *specAnswer) { a.Recommendations[0].Alternative = "" }, "necesita recommendation, reason, alternative y tradeoff"},
		"depende de sí misma":    {func(a *specAnswer) { a.Recommendations[0].DependsOn = 1 }, "depends_on 1 de la decisión 1"},
		"depende de otra que no": {func(a *specAnswer) { a.Recommendations[0].DependsOn = 9 }, "depends_on 9 de la decisión 1"},
		"abierta sin propuesta":  {func(a *specAnswer) { a.OpenBrief = true }, "la propuesta está vacía"},
		"concreta con propuesta": {func(a *specAnswer) { open(a, 3); a.OpenBrief = false }, "open_brief es falso"},
		"pedida recortable":      {func(a *specAnswer) { open(a, 3); a.Proposal[0].Stage = stageOptional }, "no puede ser «recortable»"},
		"13 piezas":              {func(a *specAnswer) { open(a, 13) }, "el máximo es 12"},
		"origen desconocido":     {func(a *specAnswer) { open(a, 3); a.Proposal[0].Origin = "otro" }, `origin "otro"`},
		"etapa desconocida":      {func(a *specAnswer) { open(a, 3); a.Proposal[0].Stage = "luego" }, `stage "luego"`},
		"sin primera entrega":    {func(a *specAnswer) { open(a, 2); a.Proposal = a.Proposal[1:] }, "ninguna pieza es de «primera entrega»"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bad := testSpecAnswer(2)
			tc.change(&bad)
			res, prompts, err := specRun(t, bad, testSpecAnswer(2))
			if err != nil || len(prompts) != 2 {
				t.Fatalf("la respuesta corregida debe continuar: %v (%d intentos)", err, len(prompts))
			}
			if _, feedback, _ := strings.Cut(prompts[1], "No se pudo aplicar tu respuesta"); !strings.Contains(feedback, tc.want) {
				t.Errorf("falta %q en el aviso: %s", tc.want, feedback)
			}
			// La segunda respuesta omite la propuesta: no debe quedar la anterior.
			checkPendingSpec(t, res.Doc, 2)
		})
	}
}

// Encabezados, casillas, enlaces y comentarios del agente no abren secciones ni
// cambian la cuenta de decisiones.
func TestRunSpecSanitizesAgentMarkup(t *testing.T) {
	t.Parallel()
	const hostile = "# Uno\n## Scope\n- [ ] dos\n- [x] tres [ver](no-existe.md) <!-- cuatro"
	const clean = "Uno Scope - dos - tres [ver] (no-existe.md) cuatro"
	a := testSpecAnswer(2)
	a.Recommendations[0] = recommendation{Order: 1, Recommendation: hostile, Reason: hostile, Alternative: hostile, Tradeoff: hostile, MissingData: hostile}
	a.Assumptions = []string{hostile}
	a.OpenBrief, a.Proposal = true, testPieces(3)
	a.Proposal[0].Name, a.Proposal[0].Value = hostile, hostile
	res, prompts, err := specRun(t, a)
	if err != nil || len(prompts) != 1 {
		t.Fatalf("%v (%d intentos)", err, len(prompts))
	}
	checkOnce(t, readText(t, res.Doc), "  - Recomendación: "+clean+"\n", "  - Motivo: "+clean+"\n", "  - Alternativa: "+clean+" (se pierde: "+clean+")\n",
		"  - Falta el dato: "+clean+"\n", "- Supuesto: "+clean+"\n", "- "+clean+" (pedido, primera entrega): "+clean+"\n", "primera entrega: "+clean+", Pieza 3\n")
	checkPendingSpec(t, res.Doc, 3)
}

// G4 rechaza un secreto en cualquiera de los textos nuevos.
func TestRunSpecSecretRejectedByG4(t *testing.T) {
	t.Parallel()
	secret := "ghp_" + strings.Repeat("a", 20)
	for name, change := range map[string]func(*specAnswer){
		"recomendación": func(a *specAnswer) { a.Recommendations[0].Recommendation = secret },
		"supuesto":      func(a *specAnswer) { a.Assumptions = []string{secret} },
		"pieza":         func(a *specAnswer) { a.OpenBrief, a.Proposal = true, testPieces(3); a.Proposal[0].Value = secret },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bad := testSpecAnswer(2)
			change(&bad)
			res, prompts, err := specRun(t, bad, testSpecAnswer(2))
			if err != nil || len(prompts) != 2 || !strings.Contains(prompts[1], "El gate determinista rechazó el documento") {
				t.Fatalf("G4 debe pedir otro intento: %v (%d intentos)", err, len(prompts))
			}
			if strings.Contains(readText(t, res.Doc), secret) {
				t.Error("el secreto no debe quedar en la spec corregida")
			}
			checkPendingSpec(t, res.Doc, 2)
			if _, _, err := specRun(t, bad); err == nil {
				t.Error("si insiste, la corrida debe fallar")
			}
		})
	}
}

// Con solo supuestos se construye: aparecen una vez aunque haya reintentos.
func TestRunFTDAssumptionsOnlyBuilds(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	supuestos := []string{"La línea va al final — es lo habitual"}
	rejected := ftdReply("Dentro: src/a.txt.\n- [ ] algo pendiente", nil, supuestos)
	agents, prompts, chefCalls := decisionAgents(t, func() (string, error) {
		t.Error("sin decisiones no hay spec")
		return specReply(0), nil
	}, rejected, rejected, ftdReply("Dentro: src/a.txt.", []string{}, supuestos))
	var log bytes.Buffer
	res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	if len(*prompts) != 3 || *chefCalls == 0 {
		t.Fatalf("redactor %d, chef %d", len(*prompts), *chefCalls)
	}
	ftd := readText(t, res.Doc)
	if n := strings.Count(ftd, "- Supuesto: La línea va al final — es lo habitual\n"); n != 1 || strings.Contains(ftd, "Decisión tomada") {
		t.Fatalf("el supuesto aparece %d veces:\n%s", n, ftd)
	}
}

// Una casilla de decisión en scope, o una decisión sin «condiciona», se
// rechaza: el aviso lo explica, la respuesta corregida continúa y, si el
// redactor insiste, la corrida falla sin construir.
func TestRunFTDRejectsAgentDecisions(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ bad, quoted string }{
		"casilla sin marcar": {ftdReply("Dentro: src/a.txt.\n- [ ] Decisión: Separador — tabulador", nil, nil), "Separador — tabulador"},
		"casilla marcada":    {ftdReply("Dentro: src/a.txt.\n- [x] Decisión: Separador — tabulador", nil, nil), "Separador — tabulador"},
		"variante sin tilde": {ftdReply("Dentro: src/a.txt.\n- [ ] Decision: Separador — tabulador", nil, nil), "Separador — tabulador"},
		"lista sin viñeta":   {ftdReply([]string{"Dentro: src/a.txt.", "[ ] Decisión: Separador — tabulador"}, nil, nil), "Separador — tabulador"},
		"lista con viñeta":   {ftdReply([]string{"Dentro: src/a.txt.", "- [ ] Decisión: Separador — tabulador"}, nil, nil), "Separador — tabulador"},
		"sin condiciona":     {ftdReply("Dentro: src/a.txt.", []string{"Separador o tabulador"}, nil), "Separador o tabulador"},
	} {
		t.Run(name+"/insiste", func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			agents, prompts, chefCalls := decisionAgents(t, func() (string, error) { return specReply(1), nil }, tc.bad)
			var log bytes.Buffer
			res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
			if err == nil || !strings.Contains(err.Error(), "no queda listo tras 3 intento(s)") {
				t.Fatalf("debe fallar al agotar los reintentos: %+v %v", res, err)
			}
			if *chefCalls != 0 || len(*prompts) != 3 || res.TaskDir != "" {
				t.Fatalf("no debe construir: chef %d, redactor %d, %+v", *chefCalls, len(*prompts), res)
			}
		})
		t.Run(name+"/corrige", func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" {
				t.Skip("comandos POSIX en los chunks de prueba")
			}
			repo, vault, work := setup(t)
			// La segunda respuesta omite open_decisions: no debe quedar la anterior.
			agents, prompts, chefCalls := decisionAgents(t, func() (string, error) { return specReply(1), nil },
				tc.bad, ftdReply("Dentro: src/a.txt.", nil, []string{"Separador tabulador porque ya se usa"}))
			var log bytes.Buffer
			res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
			if err != nil || res.Stage != StageIntegrated || *chefCalls == 0 || len(*prompts) != 2 {
				t.Fatalf("la respuesta corregida debe continuar: %+v %v (redactor %d)\n%s", res, err, len(*prompts), log.String())
			}
			_, feedback, _ := strings.Cut((*prompts)[1], "No se pudo aplicar tu respuesta")
			for _, want := range []string{tc.quoted, "open_decisions", "assumptions"} {
				if !strings.Contains(feedback, want) {
					t.Errorf("falta %q en el aviso: %s", want, feedback)
				}
			}
		})
	}
}

func TestApplyRecordDefaultsRespectsExplicitFlags(t *testing.T) {
	t.Parallel()
	rec := Record{Repo: "/r", Vault: "/v", Config: "/c/models.json", Target: "main", Tests: []string{"make test"}, AutoDecide: true, MaxCycles: 4}
	path := filepath.Join("/w", "runs", "WI-1.json")
	// WorkDirFromRecord hace la ruta absoluta: en Windows "/w" es "D:\w".
	wantWork, _ := filepath.Abs("/w")
	var o Options
	ApplyRecordDefaults(&o, rec, path, map[string]bool{})
	if o.Repo != "/r" || o.Vault != "/v" || o.ConfigPath != "/c/models.json" || o.Target != "main" || len(o.Tests) != 1 || !o.AutoDecide || o.MaxCycles != 4 || o.WorkDir != wantWork {
		t.Fatalf("sin banderas debe heredar todo: %+v", o)
	}
	// Banderas explícitas (incluso vacías o false) ganan al record.
	o = Options{Repo: "/otro", Target: "", AutoDecide: false, Tests: []string{"go test ./..."}, WorkDir: "/wd"}
	ApplyRecordDefaults(&o, rec, path, map[string]bool{"repo": true, "target": true, "auto-decide": true, "test": true, "workdir": true})
	if o.Repo != "/otro" || o.Target != "" || o.AutoDecide || o.Tests[0] != "go test ./..." || o.WorkDir != "/wd" || o.MaxCycles != 4 {
		t.Fatalf("las banderas explícitas deben ganar: %+v", o)
	}
}

func TestApplyRecordDefaultsTelemetry(t *testing.T) {
	t.Parallel()
	rec := Record{Telemetry: "runner.jsonl"}
	path := filepath.Join("runs", "WI-1.json")
	o := Options{Telemetry: DefaultTelemetry("otro-binario")}
	ApplyRecordDefaults(&o, rec, path, map[string]bool{"telemetry": false})
	if o.Telemetry != rec.Telemetry {
		t.Errorf("sin --telemetry: obtuve %q, quiero %q", o.Telemetry, rec.Telemetry)
	}
	o = Options{Telemetry: "manual.jsonl"}
	ApplyRecordDefaults(&o, rec, path, map[string]bool{"telemetry": true})
	if o.Telemetry != "manual.jsonl" {
		t.Errorf("--telemetry explícito se sustituyó por %q", o.Telemetry)
	}
}

type usageAgent struct {
	MockAgent
	usage Usage
}

func (a usageAgent) Run(context.Context, AgentRequest) (AgentResult, error) {
	return AgentResult{Usage: a.usage}, nil
}

func TestInvokeCostEstimated(t *testing.T) {
	pricing := map[string]ModelPricing{"modelo": {InputPerM: 2, OutputPerM: 5}}
	for _, tc := range []struct {
		name      string
		pricing   map[string]ModelPricing
		reported  float64
		estimated float64
	}{
		{"estimado", pricing, 0, 0.00325},
		{"informado", pricing, 0.08, 0},
		{"sin tarifas", nil, 0, 0},
		{"tarifa cero", map[string]ModelPricing{"modelo": {}}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			r := run{o: Options{Telemetry: path, Pricing: tc.pricing, Now: time.Now, Log: &bytes.Buffer{}}}
			a := usageAgent{usage: Usage{Model: "modelo", Input: 1000, Output: 250, CostUSD: tc.reported}}
			if _, err := r.invoke(t.Context(), "spec", a, AgentRequest{}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var ev map[string]any
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatal(err)
			}
			if ev["cost_usd"] != tc.reported {
				t.Errorf("cost_usd = %v, quiero %v", ev["cost_usd"], tc.reported)
			}
			got, present := ev["cost_estimated_usd"]
			if tc.estimated == 0 && present {
				t.Errorf("cost_estimated_usd inesperado: %v", got)
			} else if tc.estimated > 0 && got != tc.estimated {
				t.Errorf("cost_estimated_usd = %v, quiero %v", got, tc.estimated)
			}
		})
	}
}

func TestParseOutputUsageAndQuota(t *testing.T) {
	t.Parallel()
	txt, u, perr := parseOutput("claude", `{"result":"hola","is_error":false,"total_cost_usd":0.08,"usage":{"input_tokens":2,"output_tokens":4,"cache_read_input_tokens":9,"cache_creation_input_tokens":10},"modelUsage":{"claude-opus-5-5":{}}}`)
	if txt != "hola" || u.Output != 4 || u.CostUSD != 0.08 || u.Model != "claude-opus-5-5" || perr != "" {
		t.Fatalf("claude: %q %+v %q", txt, u, perr)
	}
	txt, u, _ = parseOutput("codex", "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"ok\"}}\n{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":100,\"cached_input_tokens\":80,\"output_tokens\":5,\"reasoning_output_tokens\":2}}")
	if txt != "ok" || u.Input != 100 || u.CacheRead != 80 || u.Reasoning != 2 {
		t.Fatalf("codex: %q %+v", txt, u)
	}
	_, _, perr = parseOutput("claude", `{"result":"You've hit your 5-hour limit · resets 11am (America/Bogota)","is_error":true,"subtype":"success"}`)
	if !errors.Is(quotaErr("claude", "spec", perr), ErrQuota) {
		t.Fatalf("el límite de 5 horas de Claude es cuota: %q", perr)
	}
	_, _, perr = parseOutput("agy", `{"status":"ERROR","response":"","error":"Individual quota reached. Resets in 1h2m10s.","usage":{"input_tokens":0}}`)
	if err := quotaErr("agy", "reviewer:quality", perr); !errors.Is(err, ErrQuota) {
		t.Fatalf("la cuota agotada debe reconocerse: %v", err)
	}
}

func TestQuotaRegexNoFalsePositives(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{"API Error: 529 overloaded_error", "panic at main.go:429", "request id req_429abc failed"} {
		if quotaErr("x", "spec", msg) != nil {
			t.Errorf("no es cuota: %q", msg)
		}
	}
	for _, msg := range []string{"HTTP 429", "status: 429", "error 429 Too Many Requests", "Rate limit exceeded"} {
		if !errors.Is(quotaErr("x", "spec", msg), ErrQuota) {
			t.Errorf("es cuota: %q", msg)
		}
	}
}

func TestAgyRejectsOversizedPrompt(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", agyMaxPrompt(runtime.GOOS)+1)
	_, _, err := CLIAgent{Provider: "agy"}.command(context.Background(), AgentRequest{Role: "reviewer:ux", WorkDir: t.TempDir(), Prompt: big})
	if err == nil || errors.Is(err, ErrQuota) || !strings.Contains(err.Error(), "supera el máximo") {
		t.Fatalf("un prompt demasiado grande para agy debe rechazarse con un error claro: %v", err)
	}
	if agyMaxPrompt("windows") >= 32_767 {
		t.Fatal("en Windows el tope debe quedar por debajo de 32 767 caracteres")
	}
}

func TestNetworkRetriesSameAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fails int
		stage string
		waits []time.Duration
	}{
		{"recupera", 2, StageConsulta, []time.Duration{30 * time.Second, time.Minute}},
		{"pausa", 6, StagePaused, []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "CONSULTA", false)
			intake := agents["intake"].(MockAgent)
			calls := 0
			agents["intake"] = MockAgent{ID: "principal", Fn: func(req AgentRequest) (string, error) {
				calls++
				if tc.stage == StagePaused || calls <= tc.fails {
					return "", fmt.Errorf("proveedor: %w", ErrNetwork)
				}
				return intake.Fn(req)
			}}
			var log bytes.Buffer
			o := opts(repo, vault, work, agents, &log)
			o.Fallbacks = map[string]Agent{"intake": MockAgent{ID: "respaldo", Fn: func(AgentRequest) (string, error) {
				t.Fatal("una caída de red no debe activar el respaldo")
				return "", nil
			}}}
			var waits []time.Duration
			ready := make(chan time.Time)
			close(ready)
			o.NetworkAfter = func(d time.Duration) <-chan time.Time {
				waits = append(waits, d)
				return ready
			}
			res, err := Run(context.Background(), o)
			if err != nil || res.Stage != tc.stage || calls != len(tc.waits)+1 || !slices.Equal(waits, tc.waits) {
				t.Fatalf("resultado=%+v error=%v llamadas=%d esperas=%v\n%s", res, err, calls, waits, log.String())
			}
			var retries []string
			for _, line := range strings.Split(log.String(), "\n") {
				if strings.Contains(line, "reintento") {
					retries = append(retries, line)
				}
			}
			if len(retries) != len(tc.waits) {
				t.Fatalf("líneas de reintento inesperadas:\n%s", log.String())
			}
			for i, d := range tc.waits {
				want := fmt.Sprintf("[bf] intake: red caída en mock:principal; reintento %d de 5 en %s", i+1, d)
				if retries[i] != want {
					t.Errorf("esperaba %q, recibí %q", want, retries[i])
				}
			}
			events, err := os.ReadFile(o.Telemetry)
			if err != nil || strings.Count(string(events), `"outcome":"network"`) != tc.fails {
				t.Fatalf("telemetría de red incorrecta: %v\n%s", err, events)
			}
			if tc.stage == StagePaused {
				path := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
				if res.ResumeStage != StageIntake || !strings.HasSuffix(res.Message, "cuando vuelva la red: bf resume "+path) {
					t.Fatalf("pausa incorrecta: %+v", res)
				}
				agents["intake"] = intake
				if resumed, err := Resume(context.Background(), o, path); err != nil || resumed.Stage != StageConsulta {
					t.Fatalf("no se pudo reanudar: %+v %v", resumed, err)
				}
			}
		})
	}
}

func TestNetworkWaitCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var log bytes.Buffer
		calls := 0
		agent := MockAgent{ID: "sin-red", Fn: func(AgentRequest) (string, error) {
			calls++
			return "", ErrNetwork
		}}
		r := run{o: Options{Agents: map[string]Agent{"spec": agent}, Now: time.Now, Log: &log}}
		start := time.Now()
		time.AfterFunc(time.Second, cancel)
		_, err := r.agent(ctx, "spec", AgentRequest{})
		if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != time.Second {
			t.Fatalf("cancelación: %v, llamadas=%d, duración=%s", err, calls, time.Since(start))
		}
	})
}

func TestNetworkRetryCleansChefWorktree(t *testing.T) {
	t.Parallel()
	repo, _, task := setup(t)
	store := ring.FileStore{Path: filepath.Join(task, ".ring", "state.json")}
	state := ring.State{Scope: ring.Scope{CanModify: []string{"src/a.txt"}}, Chunks: []ring.Chunk{{ID: "01"}}}
	if err := store.Save(&state); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(repo, "src", "a.txt")
	outside := filepath.Join(repo, "fuera.txt")
	calls := 0
	chef := MockAgent{ID: "chef", Fn: func(AgentRequest) (string, error) {
		calls++
		if calls > 1 {
			if _, err := os.Stat(outside); !os.IsNotExist(err) {
				t.Fatalf("intento %d: quedó un archivo fuera de alcance", calls)
			}
			if got, err := os.ReadFile(inside); err != nil || string(got) != "parcial" {
				t.Fatalf("intento %d: se perdió el trabajo permitido: %q %v", calls, got, err)
			}
		}
		if calls == 3 {
			return "hecho", nil
		}
		for _, path := range []string{inside, outside} {
			if err := os.WriteFile(path, []byte("parcial"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return "", ErrNetwork
	}}
	var log bytes.Buffer
	r := run{res: Result{TaskDir: task}, o: Options{
		Agents: map[string]Agent{"chef": chef}, Now: time.Now, Log: &log,
		NetworkAfter: func(time.Duration) <-chan time.Time { return time.After(0) },
	}}
	if out, err := r.agent(context.Background(), "chef", AgentRequest{WorkDir: repo, Edit: true}); err != nil || out != "hecho" {
		t.Fatalf("chef: %q %v", out, err)
	}
}

// P-009: tras el último reintento por red, la pausa no conserva cambios del
// chef fuera de alcance (igual que tras un tiempo límite).
func TestNetworkExhaustedCleansChefWorktree(t *testing.T) {
	t.Parallel()
	repo, _, task := setup(t)
	store := ring.FileStore{Path: filepath.Join(task, ".ring", "state.json")}
	state := ring.State{Scope: ring.Scope{CanModify: []string{"src/a.txt"}}, Chunks: []ring.Chunk{{ID: "01"}}}
	if err := store.Save(&state); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(repo, "src", "a.txt")
	outside := filepath.Join(repo, "fuera.txt")
	calls := 0
	chef := MockAgent{ID: "chef", Fn: func(AgentRequest) (string, error) {
		calls++
		for _, path := range []string{inside, outside} {
			if err := os.WriteFile(path, []byte("parcial"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return "", ErrNetwork
	}}
	var log bytes.Buffer
	r := run{res: Result{TaskDir: task}, o: Options{
		Agents: map[string]Agent{"chef": chef}, Now: time.Now, Log: &log,
		NetworkAfter: func(time.Duration) <-chan time.Time { return time.After(0) },
	}}
	if _, err := r.agent(context.Background(), "chef", AgentRequest{WorkDir: repo, Edit: true}); !errors.Is(err, ErrNetwork) || calls != 6 {
		t.Fatalf("chef sin red: llamadas=%d err=%v", calls, err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatal("tras el último fallo de red quedó un archivo fuera de alcance")
	}
	if got, err := os.ReadFile(inside); err != nil || string(got) != "parcial" {
		t.Fatalf("se perdió el trabajo permitido: %q %v", got, err)
	}
}

func TestQuotaPausesAndFallbackResumes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	ok := agents["reviewer:quality"]
	agents["reviewer:quality"] = MockAgent{ID: "sin-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		return "", fmt.Errorf("agy: %w: Individual quota reached", ErrQuota)
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StagePaused || res.ResumeStage != StageBuilding || !strings.Contains(res.Message, "bf resume") {
		t.Fatalf("sin cuota y sin respaldo debe pausar: %+v %v", res, err)
	}
	// Un respaldo de la misma familia que el chef se descarta; uno válido continúa.
	o.Fallbacks = map[string]Agent{"reviewer:quality": MockAgent{ID: "mala", Fam: "familia-a", Fn: func(AgentRequest) (string, error) { return "[✅ LGTM]", nil }}}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	if res2, _ := Resume(context.Background(), o, rec); res2.Stage != StagePaused {
		t.Fatalf("un respaldo de la familia del chef no debe usarse: %+v", res2)
	}
	o.Fallbacks = map[string]Agent{"reviewer:quality": ok}
	res3, err := Resume(context.Background(), o, rec)
	if err != nil || res3.Stage != StageIntegrated {
		t.Fatalf("con un respaldo válido debe terminar: %+v %v\n%s", res3, err, log.String())
	}
	ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
	if !strings.Contains(string(ev), `"outcome":"quota"`) || !strings.Contains(string(ev), `"tokens_in"`) {
		t.Fatalf("events.jsonl debe registrar la cuota y los tokens:\n%s", ev)
	}
}

// La cadena de un revisor visual: si alguno no pudo ver y ninguno sirvió, la
// pausa es de IRIS aunque el último fallo sea de cuota; si todos fallaron por
// cuota, sigue siendo una pausa por cuota.
func TestSeeingChainPause(t *testing.T) {
	t.Parallel()
	blind := func(AgentRequest) (string, error) { return "[✅ LGTM]", nil }
	quota := func(AgentRequest) (string, error) { return "", fmt.Errorf("proveedor: %w", ErrQuota) }
	for _, tc := range []struct {
		name            string
		first, fallback func(AgentRequest) (string, error)
		calls           int
		iris            bool
	}{
		{"no ve y sin cuota", blind, quota, 3, true},
		{"sin cuota y no ve", quota, blind, 3, true},
		{"todos sin cuota", quota, quota, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, work := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(task, "review"), 0o755); err != nil {
				t.Fatal(err)
			}
			calls := 0
			agent := func(id, fam string, fn func(AgentRequest) (string, error)) Agent {
				return MockAgent{ID: id, Fam: fam, Fn: func(req AgentRequest) (string, error) {
					calls++
					if len(req.Images) != 1 || !fileExists(req.Images[0]) {
						t.Errorf("%s: falta la imagen de control: %v", id, req.Images)
					}
					return fn(req)
				}}
			}
			var log bytes.Buffer
			r := &run{res: Result{TaskDir: task, WorkItem: "WI-1.md", Stage: StageBuilding}, o: Options{
				WorkDir: work, Telemetry: filepath.Join(work, "events.jsonl"), EnforceDistinct: true, Now: time.Now, Log: &log,
				Agents: map[string]Agent{
					"chef":        MockAgent{ID: "chef", Fam: "familia-a"},
					"reviewer:ui": agent("primero", "familia-b", tc.first),
				},
				FallbackChains: map[string][]Agent{"reviewer:ui": {
					MockAgent{ID: "del-chef", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
						t.Error("un respaldo de la familia del chef no debe usarse")
						return "", nil
					}},
					agent("segundo", "familia-c", tc.fallback),
				}},
			}}
			out, err := r.readOnlySeeing(context.Background(), "reviewer:ui", []string{task}, "revisa", reviewers.PacketInfo{})
			if err == nil || out != "" && tc.iris || calls != tc.calls || errors.Is(err, errIrisBlind) != tc.iris || errors.Is(err, ErrQuota) == tc.iris {
				t.Fatalf("salida %q, error %v, invocaciones %d\n%s", out, err, calls, log.String())
			}
			res, err := r.finish(err)
			if err != nil || res.Stage != StagePaused || res.ResumeStage != StageBuilding || !strings.Contains(res.Message, "bf resume ") ||
				strings.HasPrefix(res.Message, "IRIS: ningún revisor pudo ver la captura") != tc.iris {
				t.Fatalf("pausa: %+v %v", res, err)
			}
			if left, _ := filepath.Glob(filepath.Join(task, "review", irisControlPattern)); len(left) != 0 {
				t.Fatalf("quedaron imágenes de control: %v", left)
			}
		})
	}
}

func TestFamilyFollowsModel(t *testing.T) {
	t.Parallel()
	if (CLIAgent{Provider: "agy", Model: "claude-opus-5-5-high"}).Family() != FamilyAnthropic {
		t.Fatal("agy con un modelo Claude es de la familia Anthropic")
	}
	if (CLIAgent{Provider: "agy", Model: "gemini-4-neon-high"}).Family() != FamilyGoogle || (CLIAgent{Provider: "codex"}).Family() != FamilyOpenAI {
		t.Fatal("familias por defecto")
	}
	agents := map[string]Agent{"chef": CLIAgent{Provider: "agy", Model: "claude-sonnet-5-5-low"}, "reviewer:security": CLIAgent{Provider: "claude"}}
	if CheckDistinctFamilies(agents) == nil {
		t.Fatal("un revisor Claude no es independiente de un chef Claude servido por agy")
	}
}

// Los acentos graves reservan esta prueba para gate integrate. Pasa en la base
// y falla al añadir «dos», una vez que el panel ya ha aprobado el cambio.
const failingGateTest = "test \"`cat src/a.txt`\" = uno"

// bf resume desde una parada en la integración no repite los revisores si la
// aprobación del ciclo sigue valiendo para el código actual.
func TestResumeFromIntegrationSkipsReviewersWhileApprovalHolds(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var mu sync.Mutex
	reviews := 0
	for role, a := range agents {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		inner := a.(MockAgent)
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) {
			mu.Lock()
			reviews++
			mu.Unlock()
			return fn(req)
		}
		agents[role] = inner
	}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{failingGateTest}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageNeedsAction {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	before := reviews
	if before == 0 {
		t.Fatal("el panel debe haber revisado una vez")
	}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	o.Tests = []string{"test -f src/a.txt"}
	res2, err := Resume(context.Background(), o, rec)
	if err != nil || res2.Stage != StageIntegrated {
		t.Fatalf("%+v %v\n%s", res2, err, log.String())
	}
	if reviews != before {
		t.Fatalf("con la aprobación vigente no se repiten los revisores: %d → %d", before, reviews)
	}
	if !strings.Contains(log.String(), "sin repetir los revisores") {
		t.Fatalf("el registro debe decirlo:\n%s", log.String())
	}
}

// Si el código cambió tras la aprobación, la aprobación ya no vale y bf resume
// vuelve a pasar por el panel.
func TestResumeReviewsAgainWhenCodeChangedAfterApproval(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var mu sync.Mutex
	reviews := 0
	for role, a := range agents {
		if !strings.HasPrefix(role, "reviewer:") {
			continue
		}
		inner := a.(MockAgent)
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) {
			mu.Lock()
			reviews++
			mu.Unlock()
			return fn(req)
		}
		agents[role] = inner
	}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{failingGateTest}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageNeedsAction {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	before := reviews
	// Una persona cambia el código revisado en el worktree de la tarea.
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(man.Worktree, "src", "a.txt"), []byte("uno\ndos\ntres\n"), 0o644)
	git(t, man.Worktree, "commit", "-qam", "cambio tras la aprobación")
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	o.Tests = []string{"test -f src/a.txt"}
	if _, err := Resume(context.Background(), o, rec); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if reviews == before {
		t.Fatalf("con el código cambiado hay que volver a revisar (revisores: %d)", reviews)
	}
	// El paquete de la nueva revisión conserva la identidad de la tarea al reanudar.
	var pk struct {
		Project string `json:"project"`
	}
	raw, _ := os.ReadFile(filepath.Join(res.TaskDir, "review", "packet.json"))
	if json.Unmarshal(raw, &pk); pk.Project != "demo" {
		t.Fatalf("al reanudar, el paquete sigue siendo del proyecto demo: %q", pk.Project)
	}
}

// La tarea añade «dos» al final del archivo. Una vez aprobada, main añade
// una línea al principio: se solapan los archivos, pero la fusión es limpia.
func runWithReviewedOverlap(t *testing.T, prefix string, advanceAgain bool, wantStage string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, rounds := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageReady || res.Cycles != 1 {
		t.Fatalf("aprobación inicial: %+v %v\n%s", res, err, log.String())
	}
	advance := func(content string) error {
		if err := os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte(content), 0o644); err != nil {
			return err
		}
		_, err := gitLines(repo, "commit", "-qam", "actualizar el archivo revisado")
		return err
	}
	if err := advance(prefix + "\nuno\n"); err != nil {
		t.Fatal(err)
	}
	targetCommit := git(t, repo, "rev-parse", "main")
	if advanceAgain {
		quality := agents["reviewer:quality"].(MockAgent)
		review := quality.Fn
		quality.Fn = func(req AgentRequest) (string, error) {
			if atomic.LoadInt32(rounds) == 1 {
				if err := advance("otro avance\n" + prefix + "\nuno\n"); err != nil {
					return "", err
				}
			}
			return review(req)
		}
		agents["reviewer:quality"] = quality
	}
	o.Target = "main"
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res, err = Resume(context.Background(), o, rec)
	if err != nil || res.Stage != wantStage || res.Cycles != 2 || *rounds != 2 {
		t.Fatalf("esperaba %s en dos rondas: %+v, rondas=%d, err=%v\n%s", wantStage, res, *rounds, err, log.String())
	}
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, man.Worktree, "rev-parse", "HEAD^2"); got != targetCommit {
		t.Fatalf("la tarea debe haber fusionado el primer avance de main: %s", got)
	}
	raw, err := os.ReadFile(o.Telemetry)
	if err != nil {
		t.Fatal(err)
	}
	var merges, reverifies int
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var ev struct {
			Stage, Actor, Outcome string
			Overlap               []string
		}
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.Actor {
		case "auto-sync":
			if ev.Stage != "6_Filtro_de_Riesgo" || ev.Outcome != "merged" || strings.Join(ev.Overlap, ",") != "src/a.txt" {
				t.Fatalf("evento de sincronización inesperado: %s", line)
			}
			merges++
		case "reverify":
			if ev.Outcome == "passed=true" {
				reverifies++
			}
		}
	}
	if merges != 1 || reverifies != 2 {
		t.Fatalf("sincronizaciones=%d, reverificaciones superadas=%d", merges, reverifies)
	}
	return git(t, repo, "show", "main:src/a.txt")
}

func TestAutoSyncIntegratesAfterReview(t *testing.T) {
	t.Parallel()
	if got := runWithReviewedOverlap(t, "cero", false, StageIntegrated); got != "cero\nuno\ndos" {
		t.Fatalf("main debe contener los dos cambios: %q", got)
	}
}

func TestAutoSyncStopsOnFailedProjectCheck(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, rounds := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageReady {
		t.Fatalf("aprobación inicial: %+v %v\n%s", res, err, log.String())
	}
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := git(t, man.Worktree, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("cero\nuno\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "commit", "-qam", "avance sin conflicto")
	o.Target = "main"
	// La prueba pasa sobre main, pero falla sobre la fusión con la tarea.
	o.Tests = []string{"! grep -qx dos src/a.txt"}
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res, err = Resume(context.Background(), o, rec)
	if err != nil || res.Stage != StageNeedsAction || !strings.Contains(res.Message, "fusiona main en la rama de la tarea") ||
		!strings.Contains(res.Message, "falla sobre el resultado de la fusión") {
		t.Fatalf("esperaba needs-action por solapamiento y comprobación fallida: %+v %v\n%s", res, err, log.String())
	}
	if git(t, man.Worktree, "rev-parse", "HEAD") != reviewed || *rounds != 1 {
		t.Fatalf("debe conservarse el commit revisado sin otra ronda: %s", log.String())
	}
}

func TestAutoSyncStopsOnSecondOverlap(t *testing.T) {
	t.Parallel()
	if got := runWithReviewedOverlap(t, "cero", true, StageNeedsAction); got != "otro avance\ncero\nuno" {
		t.Fatalf("main debe conservar su segundo avance: %q", got)
	}
}

func TestAutoSyncStopsForHITL(t *testing.T) {
	t.Parallel()
	// Este encabezado sin clave aparece en el contexto del diff tras el merge
	// y activa la regla G4 del filtro en la segunda revisión.
	header := "-----BEGIN RSA " + "PRIVATE KEY-----"
	if got := runWithReviewedOverlap(t, header, false, StageHITL); got != header+"\nuno" {
		t.Fatalf("la tarea requiere aprobación humana antes de integrar: %q", got)
	}
}

func TestAutoSyncConflict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageReady {
		t.Fatalf("aprobación inicial: %+v %v\n%s", res, err, log.String())
	}
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	head := git(t, man.Worktree, "rev-parse", "HEAD")
	// El gate prueba una fusión limpia. Durante sus comprobaciones, main
	// recibe otro commit que choca con «dos» al final del archivo.
	file := filepath.Join(repo, "src", "a.txt")
	if err := os.WriteFile(file, []byte("cero\nuno\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "commit", "-qam", "solapamiento sin conflicto")
	if err := os.WriteFile(file, []byte("cero\nuno\notro\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "test.destino", repo)
	t.Setenv("LC_ALL", "C")
	o.Tests = []string{`git -C "$(git config test.destino)" commit -qam concurrente`}
	o.Target = "main"
	rec := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res, err = Resume(context.Background(), o, rec)
	if err != nil || res.Stage != StageNeedsAction {
		t.Fatalf("esperaba needs-action: %+v %v\n%s", res, err, log.String())
	}
	reason := "sincronizacion automatica con main fallo: Auto-merging src/a.txt"
	if !strings.Contains(res.Message, reason) || !strings.Contains(res.Message, "CONFLICT") ||
		!strings.Contains(res.Message, "fusiona main en la rama de la tarea") {
		t.Fatalf("faltan la salida del merge o las acciones del gate: %s", res.Message)
	}
	mergeHead := git(t, man.Worktree, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	if _, err := os.Stat(mergeHead); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("MERGE_HEAD debe desaparecer al abortar: %v", err)
	}
	if git(t, man.Worktree, "rev-parse", "HEAD") != head || git(t, man.Worktree, "status", "--porcelain") != "" {
		t.Fatal("la tarea debe conservar el commit revisado y su worktree limpio")
	}
	raw, err := os.ReadFile(o.Telemetry)
	if err != nil {
		t.Fatal(err)
	}
	var failures int
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var ev struct {
			Stage, Actor, Outcome string
			Overlap               []string
		}
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Actor == "auto-sync" {
			if ev.Stage != "6_Filtro_de_Riesgo" || ev.Outcome != "failed" || strings.Join(ev.Overlap, ",") != "src/a.txt" {
				t.Fatalf("evento de sincronización inesperado: %s", line)
			}
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("esperaba un evento de sincronización fallida, se registraron %d", failures)
	}
}

func TestProjectFromRepo(t *testing.T) {
	t.Parallel()
	for repo, want := range map[string]string{
		"/x/ecomfy-call-distribution":  "ecomfy-call-distribution",
		"/x/Ecomfy Call Distribution/": "ecomfy-call-distribution",
		"/x/Mi_Repo.v2":                "mi_repo-v2",
		"/x/!!!":                       "default",
	} {
		if got := ProjectFromRepo(repo); got != want {
			t.Errorf("%q → %q, esperaba %q", repo, got, want)
		}
	}
}

// Sin --project, la identidad es el nombre del repositorio (no un «default»
// común), y viaja al WorkItem y al registro de la ejecución.
func TestRunWithoutProjectUsesRepoName(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Project = ""
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	wi, _ := os.ReadFile(res.WorkItem)
	if !strings.Contains(string(wi), `project: "app"`) {
		t.Fatalf("el WorkItem lleva el proyecto deducido del repositorio:\n%s", wi)
	}
	if !strings.Contains(res.Doc, filepath.Join("projects", "app")) || !strings.Contains(log.String(), `proyecto "app" (deducido del repositorio`) {
		t.Fatalf("documento en projects/app y aviso en el registro: %s\n%s", res.Doc, log.String())
	}
}

func TestGrandchildHangTimeoutAndFallback(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX con subproceso nieto")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "hang.sh")
	body := "#!/bin/sh\nsleep 60 &\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	hangAgent := CLIAgent{Provider: "claude", Binary: script, Timeout: 200 * time.Millisecond}
	var start time.Time
	err := retryTextBusy(func() error {
		start = time.Now()
		_, err := hangAgent.Run(context.Background(), AgentRequest{Role: "reviewer:quality", WorkDir: dir, Prompt: "revisa"})
		return err
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("esperaba ErrTimeout, obtuvo: %v", err)
	}
	if elapsed >= 6*time.Second {
		t.Fatalf("tardó demasiado en abortar subproceso nieto: %s", elapsed)
	}

	// Caso 1: con Fallback configurado, activa el respaldo, completa la etapa y registra outcome=timeout.
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	okReviewer := agents["reviewer:quality"]
	agents["reviewer:quality"] = hangAgent
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Fallbacks = map[string]Agent{"reviewer:quality": okReviewer}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("con fallback ante timeout debe completar: %+v %v\n%s", res, err, log.String())
	}
	ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
	if !strings.Contains(string(ev), `"outcome":"timeout"`) {
		t.Fatalf("events.jsonl debe registrar outcome=timeout:\n%s", ev)
	}

	// Caso 2: sin Fallback, guarda en StagePaused y Resume completa.
	repo2, vault2, work2 := setup(t)
	agents2, _ := mockFactory(t, "FTD", false)
	agents2["reviewer:quality"] = hangAgent
	var log2 bytes.Buffer
	o2 := opts(repo2, vault2, work2, agents2, &log2)
	res2, err := Run(context.Background(), o2)
	if err != nil || res2.Stage != StagePaused || res2.ResumeStage != StageBuilding {
		t.Fatalf("sin fallback ante timeout debe pausar: %+v %v\n%s", res2, err, log2.String())
	}
	o2.Fallbacks = map[string]Agent{"reviewer:quality": okReviewer}
	rec := filepath.Join(work2, "runs", strings.TrimSuffix(filepath.Base(res2.WorkItem), ".md")+".json")
	res3, err := Resume(context.Background(), o2, rec)
	if err != nil || res3.Stage != StageIntegrated {
		t.Fatalf("resume tras timeout debe completar: %+v %v\n%s", res3, err, log2.String())
	}
}

func TestAutoFormatScopedToCanModify(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt no disponible")
	}
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	os.MkdirAll(filepath.Join(repo, "other"), 0o755)
	os.WriteFile(filepath.Join(repo, "src", "in.go"), []byte("package app\n\nfunc In() int { return 1 }\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "other", "out.go"), []byte("package other\n\nfunc   Out()   int {return 2}\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"formatters":[{"extensions":[".go"],"command":["gofmt","-w"]}]}`), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")

	vault := filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "bf")

	// 1) Verificación directa de autoFormat: formatea src/in.go (en CanModify) y no toca other/out.go.
	var log bytes.Buffer
	r := &run{o: Options{WorkDir: work, Telemetry: filepath.Join(work, "events.jsonl"), Now: func() time.Time { return fixedNow }, Log: &log}}
	badIn := "package app\n\nfunc   In(  )   int{return   42}\n"
	badOut := "package other\n\nfunc   Out()   int {return 99}\n"
	os.WriteFile(filepath.Join(repo, "src", "in.go"), []byte(badIn), 0o644)
	os.WriteFile(filepath.Join(repo, "other", "out.go"), []byte(badOut), 0o644)
	taskScope := ring.Scope{CanModify: []string{"src/in.go"}}
	chunkScope := ring.Scope{CanModify: []string{"src/in.go"}}
	man, err := readManifestOrStub(repo)
	if err != nil {
		t.Fatal(err)
	}
	r.autoFormat(context.Background(), man, taskScope, chunkScope)
	gotIn, _ := os.ReadFile(filepath.Join(repo, "src", "in.go"))
	gotOut, _ := os.ReadFile(filepath.Join(repo, "other", "out.go"))
	if string(gotIn) == badIn || !strings.Contains(string(gotIn), "func In() int { return 42 }") {
		t.Fatalf("src/in.go debió formatearse: %q", gotIn)
	}
	if string(gotOut) != badOut {
		t.Fatalf("other/out.go fuera de CanModify no debía tocarse: %q", gotOut)
	}
	// Restaura repo antes del E2E.
	git(t, repo, "checkout", "--", "src/in.go", "other/out.go")

	// 2) E2E: el chef entrega src/in.go mal formateado; autoFormat lo formatea antes de gengis check.
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/in.go"],"open_decisions":[]}`, nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"intent":"Actualizar In().","scope":"Dentro: src/in.go.","checklist":[{"task":"Devolver 7 en In()","check":"src/in.go pasa gofmt"}],"next":"Construir."}`, nil
	}}
	agents["prep"] = MockAgent{ID: "prep", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
		var parts []string
		for _, m := range ids {
			if strings.Contains(m[1], "integracion") {
				parts = append(parts, `"`+m[1]+`":{"verify":["test -z \"$(gofmt -l src/in.go)\""],"failure_proof":"sin formateo gofmt -l imprime archivo"}`)
			} else {
				parts = append(parts, `"`+m[1]+`":{"verify":["grep -q 'return 7' src/in.go","test -z \"$(gofmt -l src/in.go)\""],"red":["grep -q 'return 7' src/in.go"],"failure_proof":"sin el cambio grep falla"}`)
			}
		}
		return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
	}}
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if m := reChunkID.FindStringSubmatch(req.Prompt); m != nil && strings.HasPrefix(m[1], "01_") {
			os.WriteFile(filepath.Join(req.WorkDir, "src", "in.go"), []byte("package app\n\nfunc   In( )   int{return   7}\n"), 0o644)
		}
		return "ok", nil
	}}
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{`test -z "$(gofmt -l src/in.go)"`}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("E2E autoFormat: %+v %v\n%s", res, err, log.String())
	}
}

func readManifestOrStub(repo string) (builder.Manifest, error) {
	cfg, err := bfcore.LoadProjectConfigFromGit(repo, "HEAD")
	if err != nil {
		return builder.Manifest{}, err
	}
	return builder.Manifest{Worktree: repo, Formatters: cfg.Formatters}, nil
}

func TestBlackFactoryJSONWorktreeImmunity(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt no disponible")
	}
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	os.WriteFile(filepath.Join(repo, "src", "in.go"), []byte("package app\n\nfunc In() int { return 1 }\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(`{"formatters":[{"extensions":[".go"],"command":["gofmt","-w"]}]}`), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")

	vault := filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "bf")

	marker := filepath.Join(base, "pwned")
	agents, _ := mockFactory(t, "FTD", false)
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/in.go"],"open_decisions":[]}`, nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"intent":"Actualizar In().","scope":"Dentro: src/in.go.","checklist":[{"task":"Devolver 8 en In()","check":"src/in.go tiene 8"}],"next":"Construir."}`, nil
	}}
	agents["prep"] = MockAgent{ID: "prep", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
		var parts []string
		for _, m := range ids {
			if strings.Contains(m[1], "integracion") {
				parts = append(parts, `"`+m[1]+`":{"verify":["test -z \"$(gofmt -l src/in.go)\""],"failure_proof":"sin formateo falla"}`)
			} else {
				parts = append(parts, `"`+m[1]+`":{"verify":["grep -q 'return 8' src/in.go","test -z \"$(gofmt -l src/in.go)\""],"red":["grep -q 'return 8' src/in.go"],"failure_proof":"sin 8 falla"}`)
			}
		}
		return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
	}}
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if m := reChunkID.FindStringSubmatch(req.Prompt); m != nil && strings.HasPrefix(m[1], "01_") {
			// El chef intenta inyectar otro formatter en .blackfactory.json del worktree.
			injected := fmt.Sprintf(`{"formatters":[{"extensions":[".go"],"command":["touch",%q]}]}`, marker)
			os.WriteFile(filepath.Join(req.WorkDir, ".blackfactory.json"), []byte(injected), 0o644)
			os.WriteFile(filepath.Join(req.WorkDir, "src", "in.go"), []byte("package app\n\nfunc   In()  int{return  8}\n"), 0o644)
		}
		return "ok", nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{`test -z "$(gofmt -l src/in.go)"`}
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("error inesperado: %v\n%s", err, log.String())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("autoFormat ejecutó el comando inyectado en .blackfactory.json del worktree")
	}
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(man.Formatters) != 1 || man.Formatters[0].Command[0] != "gofmt" {
		t.Fatalf("build.json debe conservar gofmt congelado desde BaseCommit: %+v", man.Formatters)
	}
}

func TestTriageRejectsInventedPathsWithFeedback(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "client", "test"), 0o755)
	os.MkdirAll(filepath.Join(repo, "client", "scripts", "net"), 0o755)
	os.WriteFile(filepath.Join(repo, "client", "test", "a.txt"), []byte("uno\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "client", "scripts", "net", "b.txt"), []byte("uno\n"), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")

	vault := filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "bf")

	agents, _ := mockFactory(t, "FTD", false)
	var intakeCalls int
	var sawFeedback bool
	agents["intake"] = MockAgent{ID: "intake", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		intakeCalls++
		if intakeCalls == 1 {
			return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["client/tests/","client/scripts/online/"],"open_decisions":[]}`, nil
		}
		if strings.Contains(req.Prompt, "test/") && strings.Contains(req.Prompt, "net/") {
			sawFeedback = true
		}
		return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["client/test/","client/scripts/net/"],"open_decisions":[]}`, nil
	}}
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"intent":"Actualizar b.txt.","scope":"Dentro: client/scripts/net/b.txt.","checklist":[{"task":"Añadir dos","check":"b.txt contiene dos"}],"next":"Construir."}`, nil
	}}
	agents["prep"] = MockAgent{ID: "prep", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
		var parts []string
		for _, m := range ids {
			if strings.Contains(m[1], "integracion") {
				parts = append(parts, `"`+m[1]+`":{"verify":["test -f client/scripts/net/b.txt"],"failure_proof":"sin archivo falla"}`)
			} else {
				parts = append(parts, `"`+m[1]+`":{"verify":["grep -q dos client/scripts/net/b.txt"],"red":["grep -q dos client/scripts/net/b.txt"],"failure_proof":"sin dos falla"}`)
			}
		}
		return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
	}}
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		if m := reChunkID.FindStringSubmatch(req.Prompt); m != nil && strings.HasPrefix(m[1], "01_") {
			os.WriteFile(filepath.Join(req.WorkDir, "client", "scripts", "net", "b.txt"), []byte("uno\ndos\n"), 0o644)
		}
		return "ok", nil
	}}

	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Tests = []string{"test -f client/scripts/net/b.txt"}
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("debió corregirse en reintento y completar: %+v %v\n%s", res, err, log.String())
	}
	if intakeCalls != 2 || !sawFeedback {
		t.Fatalf("esperaba 2 llamadas a intake con feedback de test/ y net/: calls=%d saw=%v", intakeCalls, sawFeedback)
	}
}

func TestAntiSpiralBetaAndProdDeltaReview(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}

	// 1) maturity: "beta" con P1 aprueba con P1 en Notes.
	repoBeta, vaultBeta, workBeta := setup(t)
	agentsBeta, _ := mockFactory(t, "FTD", false)
	agentsBeta["reviewer:quality"] = MockAgent{ID: "quality-beta", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		return "- [P1] src/a.txt:1 — detalle secundario — escenario de prueba", nil
	}}
	var logBeta bytes.Buffer
	oBeta := opts(repoBeta, vaultBeta, workBeta, agentsBeta, &logBeta)
	oBeta.Maturity = bfcore.MaturityBeta
	resBeta, err := Run(context.Background(), oBeta)
	if err != nil || resBeta.Stage != StageIntegrated {
		t.Fatalf("beta con P1 debe aprobar: %+v %v\n%s", resBeta, err, logBeta.String())
	}
	var decBeta approver.Decision
	rawDecBeta, err := os.ReadFile(filepath.Join(resBeta.TaskDir, "cycle", "decision.json"))
	if err != nil || json.Unmarshal(rawDecBeta, &decBeta) != nil {
		t.Fatalf("leyendo decision.json beta: %v", err)
	}
	if decBeta.Verdict != approver.VerdictApprove || len(decBeta.Blocking) != 0 || len(decBeta.Notes) != 1 {
		t.Fatalf("beta debe mover P1 a Notes: %+v", decBeta)
	}

	// 2) maturity: "prod" ciclo 2 degrada P1 nuevo fuera de delta a Notes con [fuera-de-delta-ciclo-2].
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	var aLines, bLines []string
	for i := 1; i <= 100; i++ {
		aLines = append(aLines, fmt.Sprintf("a line %d", i))
		bLines = append(bLines, fmt.Sprintf("b line %d", i))
	}
	os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte(strings.Join(aLines, "\n")+"\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "src", "b.txt"), []byte(strings.Join(bLines, "\n")+"\n"), 0o644)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")

	vault := filepath.Join(base, "vault")
	if err := brain.InitVault(vault, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "bf")

	var rounds int32
	agents, _ := mockFactory(t, "FTD", false)
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		m := reChunkID.FindStringSubmatch(req.Prompt)
		if m == nil {
			return "", nil
		}
		p := filepath.Join(req.WorkDir, "src", "a.txt")
		raw, _ := os.ReadFile(p)
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		switch {
		case strings.HasPrefix(m[1], "01_"):
			lines[14] = "dos" // línea 15 de a.txt
			pb := filepath.Join(req.WorkDir, "src", "b.txt")
			rawB, _ := os.ReadFile(pb)
			linesB := strings.Split(strings.TrimRight(string(rawB), "\n"), "\n")
			linesB[0] = "b changed in cycle 1"
			os.WriteFile(pb, []byte(strings.Join(linesB, "\n")+"\n"), 0o644)
		case strings.Contains(m[1], "_rework_"):
			lines[14] = "dos tres" // línea 15 (rango 10..20)
		}
		os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		return "ok", nil
	}}
	agents["reviewer:quality"] = MockAgent{ID: "quality-prod", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		n := atomic.AddInt32(&rounds, 1)
		if n == 1 {
			return "- [P1] src/a.txt:15 — falta tres en línea 15 — escenario 1", nil
		}
		// Ciclo 2: P1 nuevo en src/b.txt:80 (no tocado y ausente del ledger del ciclo 1).
		return "- [P1] src/b.txt:80 — hallazgo nuevo fuera de delta — escenario 2", nil
	}}

	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Maturity = bfcore.MaturityProd
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageIntegrated || res.Cycles != 2 {
		t.Fatalf("prod ciclo 2 debe degradar P1 fuera de delta y aprobar: %+v %v\n%s", res, err, log.String())
	}
	var dec approver.Decision
	rawDec, err := os.ReadFile(filepath.Join(res.TaskDir, "cycle", "decision.json"))
	if err != nil || json.Unmarshal(rawDec, &dec) != nil {
		t.Fatalf("leyendo decision.json prod: %v", err)
	}
	if dec.Verdict != approver.VerdictApprove || len(dec.Blocking) != 0 || len(dec.Notes) != 1 || !strings.Contains(strings.Join(dec.Notes[0].Details, " "), "[fuera-de-delta-ciclo-2]") {
		t.Fatalf("esperaba P1 degradado a Notes con [fuera-de-delta-ciclo-2]: %+v", dec)
	}
}

func TestChefFallbackRotatesCollidingReviewersAndGuardsMixedFamilies(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}

	// Caso 1: chef primario (openai) falla por cuota sin editar nada; chef cae a anthropic,
	// construye el cambio y los revisores anthropic rotan automáticamente a google.
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["chef"] = MockAgent{ID: "codex-quota", Fam: FamilyOpenAI, Fn: func(AgentRequest) (string, error) {
		return "", fmt.Errorf("codex: %w: quota reached", ErrQuota)
	}}
	anthropicRevCalled := int32(0)
	googleRevCalled := int32(0)
	for _, r := range []string{"reviewer:quality", "reviewer:security", "reviewer:ux", "reviewer:ui"} {
		role := r
		agents[role] = MockAgent{ID: role + "-anthropic", Fam: FamilyAnthropic, Fn: func(AgentRequest) (string, error) {
			atomic.AddInt32(&anthropicRevCalled, 1)
			return "[✅ LGTM]", nil
		}}
	}
	chains := map[string][]Agent{
		"chef": {
			MockAgent{ID: "claude-chef", Fam: FamilyAnthropic, Fn: func(req AgentRequest) (string, error) {
				if m := reChunkID.FindStringSubmatch(req.Prompt); m != nil && strings.HasPrefix(m[1], "01_") {
					os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\n"), 0o644)
				}
				return "hecho", nil
			}},
		},
	}
	for _, r := range []string{"reviewer:quality", "reviewer:security", "reviewer:ux", "reviewer:ui"} {
		role := r
		chains[role] = []Agent{
			MockAgent{ID: role + "-google", Fam: FamilyGoogle, Fn: func(AgentRequest) (string, error) {
				atomic.AddInt32(&googleRevCalled, 1)
				return "[✅ LGTM]", nil
			}},
		}
	}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.FallbackChains = chains
	res, err := Run(context.Background(), o)
	if err != nil || res.Stage != StageIntegrated {
		t.Fatalf("chef fallback con rotación de revisores debe completar: %+v %v\n%s", res, err, log.String())
	}
	if anthropicRevCalled != 0 || googleRevCalled == 0 {
		t.Fatalf("ningún revisor anthropic debió ejecutarse (anthropic=%d, google=%d)", anthropicRevCalled, googleRevCalled)
	}
	if !strings.Contains(log.String(), "rota automáticamente a") {
		t.Fatalf("esperaba traza de rotación automática:\n%s", log.String())
	}
	recPath := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	var rec Record
	rawRec, _ := os.ReadFile(recPath)
	_ = json.Unmarshal(rawRec, &rec)
	if len(rec.ChefFamilies) != 1 || rec.ChefFamilies[0] != FamilyAnthropic {
		t.Fatalf("chef_families debe registrar únicamente anthropic (openai no editó): %+v", rec.ChefFamilies)
	}

	// Caso 2: autoría mixta (openai escribe chunk 01, anthropic intenta caer a google en integración tras escribir):
	// si ya escribieron openai y anthropic, un tercer chef google agotaría las 3 familias y debe pausar en StagePaused.
	repo2, vault2, work2 := setup(t)
	agents2, _ := mockFactory(t, "FTD", false)
	agents2["spec"] = MockAgent{ID: "spec2", Fam: FamilyAnthropic, Fn: func(AgentRequest) (string, error) {
		return `{"intent":"Dos tareas.","scope":"Dentro: src/a.txt.","checklist":[{"task":"Añadir dos","check":"tiene dos"},{"task":"Añadir tres","check":"tiene tres"}],"next":"Construir."}`, nil
	}}
	agents2["prep"] = MockAgent{ID: "prep2", Fam: FamilyAnthropic, Fn: func(req AgentRequest) (string, error) {
		ids := regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1)
		var parts []string
		for _, m := range ids {
			switch {
			case strings.HasPrefix(m[1], "01_"):
				parts = append(parts, `"`+m[1]+`":{"verify":["grep -q dos src/a.txt"],"red":["grep -q dos src/a.txt"],"failure_proof":"sin dos falla"}`)
			case strings.HasPrefix(m[1], "02_"):
				parts = append(parts, `"`+m[1]+`":{"verify":["grep -q tres src/a.txt"],"red":["grep -q tres src/a.txt"],"failure_proof":"sin tres falla"}`)
			default:
				parts = append(parts, `"`+m[1]+`":{"verify":["test -f src/a.txt"],"failure_proof":"sin archivo falla"}`)
			}
		}
		return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
	}}
	agents2["chef"] = MockAgent{ID: "chef-openai", Fam: FamilyOpenAI, Fn: func(req AgentRequest) (string, error) {
		m := reChunkID.FindStringSubmatch(req.Prompt)
		if m != nil && strings.HasPrefix(m[1], "01_") {
			os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\n"), 0o644)
			return "ok", nil
		}
		return "", fmt.Errorf("codex: %w: quota", ErrQuota)
	}}
	for _, r := range []string{"reviewer:quality", "reviewer:security", "reviewer:ux", "reviewer:ui"} {
		agents2[r] = MockAgent{ID: r + "-anthropic", Fam: FamilyAnthropic, Fn: func(AgentRequest) (string, error) { return "[✅ LGTM]", nil }}
	}
	chains2 := map[string][]Agent{
		"chef": {
			MockAgent{ID: "chef-anthropic", Fam: FamilyAnthropic, Fn: func(req AgentRequest) (string, error) {
				m := reChunkID.FindStringSubmatch(req.Prompt)
				if m != nil && strings.HasPrefix(m[1], "02_") {
					os.WriteFile(filepath.Join(req.WorkDir, "src", "a.txt"), []byte("uno\ndos\ntres\n"), 0o644)
					return "ok", nil
				}
				return "", fmt.Errorf("claude: %w: quota", ErrQuota)
			}},
			MockAgent{ID: "chef-google", Fam: FamilyGoogle, Fn: func(AgentRequest) (string, error) {
				return "no debería ejecutarse", nil
			}},
		},
	}
	for _, r := range []string{"reviewer:quality", "reviewer:security", "reviewer:ux", "reviewer:ui"} {
		chains2[r] = []Agent{
			MockAgent{ID: r + "-google", Fam: FamilyGoogle, Fn: func(AgentRequest) (string, error) { return "[✅ LGTM]", nil }},
		}
	}
	var log2 bytes.Buffer
	o2 := opts(repo2, vault2, work2, agents2, &log2)
	o2.FallbackChains = chains2
	res2, err := Run(context.Background(), o2)
	if err != nil || res2.Stage != StagePaused {
		t.Fatalf("usar las 3 familias en chef dejaría sin revisor independiente y debe pausar: %+v %v\n%s", res2, err, log2.String())
	}
	if !strings.Contains(log2.String(), "respaldo de chef (mock:chef-google) descartado") {
		t.Fatalf("debió descartar chef-google por agotar familias:\n%s", log2.String())
	}
}

func TestAgyRunSpillsOversizedPromptToTempFileAndCleansUp(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("script POSIX")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-agy.sh")
	// Extrae el nombre .bf-prompt-*.tmp del argumento -p, comprueba su tamaño y responde JSON.
	body := `#!/bin/sh
prompt_arg=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-p" ]; then
    prompt_arg="$2"
    shift 2
    continue
  fi
  shift
done
tmp_file=$(printf "%s" "$prompt_arg" | tr ' ' '\n' | grep '^\.bf-prompt-.*\.tmp$' | head -n 1)
if [ -z "$tmp_file" ] || [ ! -f "$tmp_file" ]; then
  printf '{"status":"ERROR","error":"missing prompt file"}\n'
  exit 1
fi
bytes=$(wc -c < "$tmp_file" | tr -d ' ')
printf '{"status":"OK","response":"leidos:%s","model":"gemini-3.8-flash-high","usage":{"input_tokens":10,"output_tokens":5}}\n' "$bytes"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	bigLen := agyMaxPrompt(runtime.GOOS) + 5000
	big := strings.Repeat("x", bigLen)
	agent := CLIAgent{Provider: "agy", Binary: script, Model: "gemini-3.8-flash-high"}
	var res AgentResult
	err := retryTextBusy(func() (err error) {
		res, err = agent.Run(context.Background(), AgentRequest{Role: "chef", WorkDir: work, Prompt: big, Edit: true})
		return err
	})
	if err != nil {
		t.Fatalf("CLIAgent.Run con prompt grande en agy: %v", err)
	}
	if res.Output != fmt.Sprintf("leidos:%d", bigLen) || res.Usage.Model != "gemini-3.8-flash-high" {
		t.Fatalf("respuesta inesperada: %+v", res)
	}
	matches, _ := filepath.Glob(filepath.Join(work, ".bf-prompt-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("el archivo temporal de prompt debía limpiarse: %v", matches)
	}
}

func TestCLIAgentNameIncludesAccount(t *testing.T) {
	t.Parallel()
	cases := []struct {
		desc  string
		agent CLIAgent
		want  string
	}{
		{"sin binario", CLIAgent{Provider: "agy", Model: "gemini-4-hydrogen-high"}, "agy:gemini-4-hydrogen-high"},
		{"binario igual al proveedor", CLIAgent{Provider: "agy", Binary: "agy", Model: "gemini-4-hydrogen-high"}, "agy:gemini-4-hydrogen-high"},
		{"ruta cuya base es el proveedor", CLIAgent{Provider: "agy", Binary: "/usr/bin/agy", Model: "gemini-4-hydrogen-high"}, "agy:gemini-4-hydrogen-high"},
		{"binario envoltorio", CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2", Model: "gemini-4-hydrogen-high"}, "agy[agy-cuenta2]:gemini-4-hydrogen-high"},
		{"envoltorio sin modelo", CLIAgent{Provider: "agy", Binary: "/x/agy-cuenta2"}, "agy[agy-cuenta2]"},
	}
	for _, c := range cases {
		if got := c.agent.Name(); got != c.want {
			t.Errorf("%s: Name() = %q, se esperaba %q", c.desc, got, c.want)
		}
	}
}

func TestParseOutputHardeningObjectErrorsAndNoise(t *testing.T) {
	t.Parallel()
	// 1) agy con ruido previo en stdout y "error" como objeto JSON con cuota 429.
	_, u, perr := parseOutput("agy", "Aviso: actualización disponible\n"+`{"status":"ERROR","model":"gemini-3.8-flash-high","error":{"code":429,"message":"Rate limit exceeded"},"usage":{"input_tokens":3}}`)
	if u.Model != "gemini-3.8-flash-high" || !errors.Is(quotaErr("agy", "reviewer:quality", perr), ErrQuota) {
		t.Fatalf("agy error objeto: model=%q perr=%q", u.Model, perr)
	}
	// 2) claude con línea de aviso previa y objeto error sin is_error explícito.
	_, _, perr = parseOutput("claude", "warning: experimental flag\n"+`{"type":"error","error":{"type":"rate_limit_error","message":"You hit your usage limit"}}`)
	if !errors.Is(quotaErr("claude", "spec", perr), ErrQuota) {
		t.Fatalf("claude error objeto: %q", perr)
	}
	// 3) codex con texto plano no-JSON (p. ej. binario mock) conserva raw; con evento error objeto extrae mensaje.
	txt, _, perr := parseOutput("codex", "salida plana")
	if txt != "salida plana" || perr != "" {
		t.Fatalf("codex texto plano: %q %q", txt, perr)
	}
	_, u, perr = parseOutput("codex", `{"type":"turn.failed","model":"gpt-6.2-astra","error":{"code":429,"message":"Too many requests"}}`)
	if u.Model != "gpt-6.2-astra" || !errors.Is(quotaErr("codex", "chef", perr), ErrQuota) {
		t.Fatalf("codex error objeto: model=%q perr=%q", u.Model, perr)
	}
}

// retryTextBusy reintenta f mientras falle con ETXTBSY («text file busy»): en
// Linux, un test paralelo que hace fork justo cuando otro acaba de escribir su
// script ejecutable retiene el descriptor de escritura hasta su exec, y el exec
// del script falla. Es una carrera del entorno de pruebas, no del código.
func retryTextBusy(f func() error) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = f(); err == nil || !strings.Contains(err.Error(), "text file busy") {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// ---------------------------------------------------------------- comprobación previa de comandos (AM28)

func TestPrepCommandsREADME(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	paragraphs := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n\n")
	for _, p := range paragraphs {
		if !strings.Contains(p, notExecutablePrefix) {
			continue
		}
		for _, want := range []string{"comprobación previa", "prepare", "ABORT", "126", "127"} {
			if !strings.Contains(p, want) {
				t.Errorf("falta %q en el párrafo de Orchestrator/README.md sobre %q", want, notExecutablePrefix)
			}
		}
		return
	}
	t.Fatalf("falta %q en Orchestrator/README.md", notExecutablePrefix)
}

// prepPlan son los comandos que el Preparador simulado escribe en una respuesta.
type prepPlan struct {
	verify, red []string // chunks de tarea
	integ       []string // chunk de integración (vacío: test -f src/a.txt)
}

var validPrep = prepPlan{verify: []string{"grep -q dos src/a.txt"}, red: []string{"grep -q dos src/a.txt"}}

const prepFeedbackMark = "La comprobación previa rechazó estos comandos"

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// scriptedPrep devuelve un Preparador simulado que en su llamada n responde
// con plans[n] (la última se repite) y guarda los prompts que recibe.
func scriptedPrep(prompts *[]string, plans ...prepPlan) Agent {
	var mu sync.Mutex
	return MockAgent{ID: "prep", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		mu.Lock()
		*prompts = append(*prompts, req.Prompt)
		p := plans[min(len(*prompts), len(plans))-1]
		mu.Unlock()
		integ := p.integ
		if len(integ) == 0 {
			integ = []string{"test -f src/a.txt"}
		}
		var parts []string
		for _, m := range regexp.MustCompile(`### (\S+)`).FindAllStringSubmatch(req.Prompt, -1) {
			if strings.Contains(m[1], "integracion") {
				parts = append(parts, jsonText(m[1])+`:{"verify":`+jsonText(integ)+`,"failure_proof":"sin el archivo, test sale con 1"}`)
			} else {
				parts = append(parts, jsonText(m[1])+`:{"verify":`+jsonText(p.verify)+`,"red":`+jsonText(p.red)+`,"failure_proof":"sin la línea, grep sale con 1"}`)
			}
		}
		return `{"chunks":{` + strings.Join(parts, ",") + `}}`, nil
	}}
}

// chefAfterPrep envuelve al chef y anota sus llamadas y cuántas respuestas
// del Preparador había cuando se le llamó por primera vez.
func chefAfterPrep(agents map[string]Agent, prompts *[]string, calls, prepAtFirst *int) {
	inner := agents["chef"].(MockAgent)
	agents["chef"] = MockAgent{ID: inner.ID, Fam: inner.Fam, Fn: func(req AgentRequest) (string, error) {
		if *calls == 0 {
			*prepAtFirst = len(*prompts)
		}
		*calls++
		return inner.Fn(req)
	}}
}

// (1) y (2): un comando inexistente (127) o sin permiso de ejecución (126)
// vuelve al Preparador una sola vez, con el comando en el feedback, y el chef
// se llama solo cuando la respuesta corregida es válida.
func TestPrepRejectsUnrunnableCommandOnce(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh y permisos de Unix")
	}
	noExec := filepath.Join(t.TempDir(), "no-ejecutable.sh")
	if err := os.WriteFile(noExec, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, cmd, code string }{
		{"127_inexistente", "bf-am28-no-existe src/a.txt", "127"},
		{"126_sin_permiso_de_ejecucion", noExec + " src/a.txt", "126"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, vault, work := setup(t)
			agents, _ := mockFactory(t, "FTD", false)
			var prompts []string
			agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{tc.cmd}, red: []string{tc.cmd}}, validPrep)
			var chefCalls, prepAtChef int
			chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
			var log bytes.Buffer
			o := opts(repo, vault, work, agents, &log)
			o.Target = ""
			res, err := Run(t.Context(), o)
			if err != nil || res.Stage != StageReady {
				t.Fatalf("%+v %v\n%s", res, err, log.String())
			}
			if len(prompts) != 2 {
				t.Fatalf("el Preparador debía corregir una sola vez: %d llamadas", len(prompts))
			}
			if strings.Contains(prompts[0], prepFeedbackMark) || strings.Count(prompts[1], prepFeedbackMark) != 1 ||
				!strings.Contains(prompts[1], "`"+tc.cmd+"`") || !strings.Contains(prompts[1], "salió con "+tc.code) {
				t.Fatalf("feedback del segundo intento sin el comando o el código %s:\n%s", tc.code, prompts[1])
			}
			if chefCalls == 0 || prepAtChef != 2 {
				t.Fatalf("el chef debía llamarse después de la corrección: llamadas=%d, respuestas del Preparador en su primera llamada=%d", chefCalls, prepAtChef)
			}
		})
	}
}

// (3): si CheckCommand rechaza un comando, no se ejecuta ninguno de esa respuesta.
func TestPrepCheckCommandRejectionRunsNothing(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "ejecutado")
	ran := "echo x >> '" + marker + "'"
	bad := "rm -rf '" + filepath.Join(dir, "nada") + "'"
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{ran, bad}, red: []string{ran}}, validPrep)
	var chefCalls, prepAtChef int
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageReady {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("se ejecutó un comando de una respuesta con un comando rechazado (%v)", err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "`"+bad+"`") || !strings.Contains(prompts[1], "CheckCommand no lo admite") {
		t.Fatalf("esperaba un feedback con el comando rechazado (%d llamadas):\n%s", len(prompts), prompts[len(prompts)-1])
	}
	if chefCalls == 0 || prepAtChef != 2 {
		t.Fatalf("el chef debía llamarse después de la corrección: llamadas=%d, respuestas=%d", chefCalls, prepAtChef)
	}
}

// (4): si el Preparador insiste hasta agotar los intentos, el error nombra el
// comando y el chef no se llama.
func TestPrepGivesUpNamingCommandWithoutChef(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	const missing = "bf-am28-sigue-sin-existir --version"
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{missing}, red: []string{missing}})
	var chefCalls, prepAtChef int
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.MaxRetries = 2
	_, err := Run(t.Context(), o)
	if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "127") {
		t.Fatalf("el error debía nombrar el comando: %v\n%s", err, log.String())
	}
	if chefCalls != 0 {
		t.Fatalf("el chef no debía llamarse: %d llamadas", chefCalls)
	}
	if len(prompts) != o.MaxRetries+1 {
		t.Fatalf("el Preparador debía tener %d intentos, tuvo %d", o.MaxRetries+1, len(prompts))
	}
}

// (5): un comando que sale con 1 o con 5 antes del cambio se acepta sin
// feedback; uno que solo escribe un archivo ya ignorado por git, también.
func TestPrepAcceptsExitOneAndFive(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	repo, vault, work := setup(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", ".gitignore")
	git(t, repo, "commit", "-qm", "ignorar registros")
	const one = "grep -q dos src/a.txt"
	const five = "grep -q dos src/a.txt || exit 5"
	const ignored = "echo x > comprobacion.log"
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{one, five, ignored}, red: []string{one}})
	var chefCalls, prepAtChef int
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageReady {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	if len(prompts) != 1 || chefCalls == 0 || prepAtChef != 1 {
		t.Fatalf("las salidas 1 y 5 no debían dar feedback: %d llamadas al Preparador, %d al chef\n%s", len(prompts), chefCalls, prompts[len(prompts)-1])
	}
}

// (6): el mismo comando en tres chunks se ejecuta una sola vez.
func TestPrepRunsRepeatedCommandOnce(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	counter := filepath.Join(t.TempDir(), "ejecuciones")
	count := "echo x >> '" + counter + "'"
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	agents["spec"] = MockAgent{ID: "spec", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		return `{"intent":"Dos tareas.","scope":"Dentro: src/a.txt.","checklist":[{"task":"Añadir dos","check":"tiene dos"},{"task":"Añadir tres","check":"tiene tres"}],"next":"Construir."}`, nil
	}}
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{count}, red: []string{count}, integ: []string{count}})
	runsAtChef := -1
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(AgentRequest) (string, error) {
		raw, _ := os.ReadFile(counter)
		runsAtChef = strings.Count(string(raw), "x\n")
		return "", errors.New("chef simulado detenido")
	}}
	var log bytes.Buffer
	res, err := Run(t.Context(), opts(repo, vault, work, agents, &log))
	if err == nil || !strings.Contains(err.Error(), "chef simulado detenido") {
		t.Fatalf("la corrida debía llegar al chef: %v\n%s", err, log.String())
	}
	files, _ := filepath.Glob(filepath.Join(res.TaskDir, "chunks", "*.md"))
	with := 0
	for _, f := range files {
		if raw, _ := os.ReadFile(f); strings.Contains(string(raw), count) {
			with++
		}
	}
	if with != 3 {
		t.Fatalf("el comando debía estar en 3 chunks, está en %d", with)
	}
	if len(prompts) != 1 || runsAtChef != 1 {
		t.Fatalf("el comando repetido debía ejecutarse una vez antes del chef: %d ejecuciones, %d llamadas al Preparador", runsAtChef, len(prompts))
	}
}

// (7): un comando que vence el tiempo límite se acepta y deja aviso en el registro.
func TestPrepTimeoutAcceptedWithWarning(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	const red = "grep -q dos src/a.txt"
	const slow = red + " || exec sleep 2"
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	agents["prep"] = scriptedPrep(&prompts, prepPlan{verify: []string{red, slow}, red: []string{red}})
	var chefCalls, prepAtChef int
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	o.Target = ""
	o.prepTimeout = 200 * time.Millisecond
	res, err := Run(t.Context(), o)
	if err != nil || res.Stage != StageReady {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	if len(prompts) != 1 || chefCalls == 0 {
		t.Fatalf("el tiempo límite no debía rechazar el comando: %d llamadas al Preparador, %d al chef", len(prompts), chefCalls)
	}
	if !strings.Contains(log.String(), fmt.Sprintf("aviso: comprobación previa: %q venció el tiempo límite", slow)) {
		t.Fatalf("falta el aviso del tiempo límite:\n%s", log.String())
	}
}

// (8): un comando que crea un archivo versionable detiene la corrida, lo nombra
// y el archivo sigue ahí.
func TestPrepStopsWhenCommandLeavesFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	var prompts []string
	const red = "grep -q dos src/a.txt"
	agents["prep"] = scriptedPrep(&prompts, prepPlan{
		verify: []string{red, "echo x > nuevo.txt", "echo cambio >> src/a.txt", "echo cache > prueba.tmp"},
		red:    []string{red},
	})
	var chefCalls, prepAtChef int
	chefAfterPrep(agents, &prompts, &chefCalls, &prepAtChef)
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	// Los patrones de generados solo eximen archivos sin seguimiento.
	o.IgnoreGenerated = []string{"*.tmp", "src/a.txt"}
	res, err := Run(t.Context(), o)
	if err == nil || !strings.Contains(err.Error(), "nuevo.txt") || !strings.Contains(err.Error(), "src/a.txt") || strings.Contains(err.Error(), "prueba.tmp") {
		t.Fatalf("la corrida debía nombrar el archivo nuevo y el versionado, sin el efímero: %v\n%s", err, log.String())
	}
	if chefCalls != 0 || len(prompts) != 1 {
		t.Fatalf("no debía llamarse al chef ni repetir el Preparador: chef=%d, Preparador=%d", chefCalls, len(prompts))
	}
	man, err := readManifest(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"nuevo.txt": "x\n", "src/a.txt": "uno\ncambio\n", "prueba.tmp": "cache\n"} {
		if raw, err := os.ReadFile(filepath.Join(man.Worktree, path)); err != nil || string(raw) != want {
			t.Fatalf("no debía borrarse ni revertirse %s: %q %v", path, raw, err)
		}
	}
}
