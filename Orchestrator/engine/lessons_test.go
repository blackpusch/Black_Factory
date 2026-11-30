package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	approver "blackfactory/approver"
	brain "blackfactory/brain"
	ring "gengiswap/ring"
)

// lessonsVault crea una bóveda de 0_Brain vacía para las lecciones.
func lessonsVault(t *testing.T) string {
	t.Helper()
	v := filepath.Join(t.TempDir(), "vault")
	if err := brain.InitVault(v, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	return v
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(v)
	if err := os.WriteFile(path, js, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeTask crea una tarea con un QA FAIL, un falso positivo y un P1 corregido.
func fakeTask(t *testing.T, workdir, task, project string) {
	dir := filepath.Join(workdir, "gengis", "gengis_task", task)
	writeJSONFile(t, filepath.Join(dir, "build.json"), map[string]string{"doc": "/v/projects/" + project + "/ftd/" + task + ".md"})
	st := ring.State{TaskID: task, Chunks: []ring.Chunk{{ID: "01", Spec: "implementar X", Attempts: []ring.Attempt{
		{N: 1, QADone: true, QAPassed: false, QANotes: "olvidó el caso de lista vacía", Evidence: []ring.Evidence{{Command: "go test ./...", ExitCode: 1, Failures: []string{"--- FAIL: TestVacia (0.00s)"}}}},
		{N: 2, QADone: true, QAPassed: true},
	}}}}
	writeJSONFile(t, filepath.Join(dir, ".ring", "state.json"), st)
	led := approver.Ledger{Next: 3, Items: []approver.LedgerItem{
		{ID: "F-001", Outcome: "false", Evidence: "es intencional en tests", Observations: []approver.Observation{{Cycle: 1, Severity: "P2", Summary: "falta comentario de doc en test"}}},
		{ID: "F-002", Observations: []approver.Observation{{Cycle: 1, Severity: "P1", Summary: "no valida entrada vacía", File: "calc.go"}}},
	}}
	writeJSONFile(t, filepath.Join(dir, "cycle", "ledger.json"), led)
	writeJSONFile(t, filepath.Join(dir, "cycle", "decision.json"), map[string]string{"verdict": "APPROVE"})
	for _, c := range []string{"cycle-01.md", "cycle-02.md"} {
		if err := os.WriteFile(filepath.Join(dir, "cycle", c), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollectObservations(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	fakeTask(t, wd, "t1", "demo")
	obs, err := CollectObservations(wd)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, o := range obs {
		kinds[o.Ref] = o.Kind
		if o.Project != "demo" || o.Task != "t1" {
			t.Fatalf("proyecto/tarea mal: %+v", o)
		}
	}
	want := map[string]string{"demo/t1/01#1": ObsQAFail, "demo/t1/F-001": ObsFalse, "demo/t1/F-002": ObsFixed}
	for ref, k := range want {
		if kinds[ref] != k {
			t.Errorf("%s: esperaba %s, got %q (todas: %v)", ref, k, kinds[ref], kinds)
		}
	}
	if len(obs) != len(want) {
		t.Errorf("observaciones de más: %v", kinds)
	}
	for _, o := range obs {
		if o.Kind == ObsQAFail && !strings.Contains(o.Text, "--- FAIL: TestVacia") {
			t.Errorf("la observación del QA debe decir qué prueba falló: %q", o.Text)
		}
	}
}

func TestRetroScoresInCodeAndInjects(t *testing.T) {
	t.Parallel()
	wd, v := t.TempDir(), lessonsVault(t)
	fakeTask(t, wd, "t1", "demo")
	fakeTask(t, wd, "t2", "demo")
	calls := 0
	agent := MockAgent{ID: "retro", Fn: func(req AgentRequest) (string, error) {
		calls++
		if !strings.Contains(req.Prompt, "demo/t2/F-001") || !strings.Contains(req.Prompt, dataNote) {
			t.Errorf("el prompt no lleva las observaciones o la nota de datos")
		}
		return `Aquí va: {"lessons":[
		 {"id":"","role":"chef","trigger":"Cuando la función recibe una lista","action":"Cubre y testea la lista vacía","evidence":["demo/t1/01#1","demo/t2/01#1","demo/t2/F-002","inventada/F-9"]},
		 {"id":"","role":"reviewer","trigger":"un test no tiene comentario de doc","action":"No lo señales","evidence":["demo/t1/F-001","demo/t2/01#1"]},
		 {"id":"","role":"reviewer","trigger":"x","action":"y","evidence":["inventada/F-1"]},
		 {"id":"","role":"jefe","trigger":"x","action":"y","evidence":["demo/t1/F-001"]}
		]}`, nil
	}}
	now := func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) }
	res, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.NewObservations != 6 || res.Created != 2 || res.Total != 2 {
		t.Fatalf("resultado inesperado: %+v", res)
	}
	st, _ := LoadLessons(v, wd)
	chef, rev := st.Lessons[0], st.Lessons[1]
	if chef.Trigger != "la función recibe una lista" {
		t.Errorf("no quitó «Cuando»: %q", chef.Trigger)
	}
	if contains(chef.Evidence, "inventada/F-9") || len(chef.Evidence) != 3 {
		t.Errorf("evidencia del chef mal filtrada: %v", chef.Evidence)
	}
	if chef.Confidence != 0.5 || chef.Scope != "proyecto" {
		t.Errorf("confianza/alcance del chef: %.1f %s", chef.Confidence, chef.Scope)
	}
	if contains(rev.Evidence, "demo/t2/01#1") || rev.Confidence != 0.3 {
		t.Errorf("revisor: un qa_fail no respalda una lección de revisor (%v, %.1f)", rev.Evidence, rev.Confidence)
	}
	if got := LessonsFor(v, "demo", "chef"); len(got) != 1 || got[0].ID != chef.ID {
		t.Fatalf("debe inyectarse la lección del chef: %+v", got)
	}
	if got := LessonsFor(v, "demo", "reviewer"); len(got) != 0 {
		t.Fatalf("una lección de confianza 0.3 no se inyecta: %+v", got)
	}
	if got := LessonsFor(v, "otro", "chef"); len(got) != 0 {
		t.Fatalf("una lección de proyecto no va a otro proyecto: %+v", got)
	}
	if b := lessonsBlock(LessonsFor(v, "demo", "chef")); !strings.Contains(b, "Cubre y testea la lista vacía") {
		t.Fatalf("bloque sin la lección: %q", b)
	}

	// Las no citadas (demo/t1/F-002, demo/t2/F-001) se reenvían hasta 3 retros; después, ruido.
	quiet := MockAgent{ID: "retro", Fn: func(req AgentRequest) (string, error) {
		calls++
		if strings.Contains(req.Prompt, `"demo/t1/01#1"`) {
			t.Errorf("una observación citada no se reenvía")
		}
		return `{"lessons":[]}`, nil
	}}
	for i := 0; i < 4; i++ {
		if _, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: quiet, Now: now}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("esperaba 3 llamadas (1 + 2 reenvíos hasta el tope), got %d", calls)
	}

	// Decisiones humanas.
	if err := SetLessonStatus(v, rev.ID, LessonPinned); err != nil {
		t.Fatal(err)
	}
	if got := LessonsFor(v, "demo", "reviewer"); len(got) != 1 || got[0].Confidence != 0.9 {
		t.Fatalf("fijada debe inyectarse con 0.9: %+v", got)
	}
	if err := SetLessonStatus(v, chef.ID, LessonDiscarded); err != nil {
		t.Fatal(err)
	}
	if got := LessonsFor(v, "demo", "chef"); len(got) != 0 {
		t.Fatalf("descartada no se inyecta: %+v", got)
	}
	if raw, _ := os.ReadFile(filepath.Join(v, "wiki", "bf-lecciones.md")); !strings.Contains(string(raw), rev.ID) {
		t.Fatalf("las lecciones deben estar en la bóveda (wiki/bf-lecciones.md)")
	}
	if raw, _ := os.ReadFile(filepath.Join(v, "log.md")); !strings.Contains(string(raw), "target=wiki/bf-lecciones.md") {
		t.Fatalf("toda escritura de lecciones pasa por propose/apply y queda en log.md:\n%s", raw)
	}
}

func TestRetroUpdatesAndContradicts(t *testing.T) {
	t.Parallel()
	wd, v := t.TempDir(), lessonsVault(t)
	fakeTask(t, wd, "t1", "demo")
	n := 0
	agent := MockAgent{ID: "retro", Fn: func(req AgentRequest) (string, error) {
		n++
		if n == 1 {
			return `{"lessons":[{"role":"chef","trigger":"a","action":"b","evidence":["demo/t1/01#1"]}]}`, nil
		}
		return `{"lessons":[{"id":"L-001","role":"chef","evidence":["otro/t2/01#1"],"contradicts":["demo/t3/F-001","demo/t3/01#1"]}]}`, nil
	}}
	if _, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	fakeTask(t, wd, "t2", "otro")
	fakeTask(t, wd, "t3", "demo")
	res, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent})
	if err != nil || res.Updated != 1 || res.Created != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	st, _ := LoadLessons(v, wd)
	l := st.Lessons[0]
	// 2 tareas (+0.2) y 1 contradicción (-0.2) → 0.3; dos proyectos → global.
	if l.Confidence != 0.3 || l.Scope != "global" || len(l.Contradicts) != 1 {
		t.Fatalf("lección: %+v", l)
	}
}

// Las lecciones llegan a los prompts del chef, del preparador y de los revisores
// en una ejecución real (simulada); la retro posterior ve el REWORK como «fixed».
func TestLessonsReachPromptsAndRetroSeesRework(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	st := LessonStore{Next: 4, Obs: map[string]LessonObs{}, Lessons: []Lesson{
		{ID: "L-001", Role: "chef", Trigger: "t", Action: "LECCION-CHEF", Status: LessonPinned},
		{ID: "L-002", Role: "prep", Trigger: "t", Action: "LECCION-PREP", Status: LessonPinned},
		{ID: "L-003", Role: "reviewer", Trigger: "t", Action: "LECCION-REVISOR", Status: LessonPinned},
	}}
	scoreLessons(&st)
	if err := saveLessons(vault, work, st); err != nil {
		t.Fatal(err)
	}
	agents, _ := mockFactory(t, "FTD", true)
	seen := map[string]bool{}
	var mu sync.Mutex
	for role, a := range agents {
		inner, role := a.(MockAgent), role
		fn := inner.Fn
		inner.Fn = func(req AgentRequest) (string, error) {
			mu.Lock()
			for _, w := range []string{"LECCION-CHEF", "LECCION-PREP", "LECCION-REVISOR"} {
				if strings.Contains(req.Prompt, w) {
					seen[role+"="+w] = true
				}
			}
			mu.Unlock()
			return fn(req)
		}
		agents[role] = inner
	}
	var log bytes.Buffer
	if res, err := Run(context.Background(), opts(repo, vault, work, agents, &log)); err != nil || res.Stage != StageIntegrated {
		t.Fatalf("%+v %v\n%s", res, err, log.String())
	}
	for _, w := range []string{"chef=LECCION-CHEF", "prep=LECCION-PREP", "reviewer:quality=LECCION-REVISOR"} {
		if !seen[w] {
			t.Errorf("falta %s (vistos: %v)", w, seen)
		}
	}
	if seen["chef=LECCION-REVISOR"] || seen["reviewer:quality=LECCION-CHEF"] {
		t.Errorf("una lección llegó a otro rol: %v", seen)
	}
	obs, err := CollectObservations(work)
	if err != nil {
		t.Fatal(err)
	}
	fixed := false
	for _, o := range obs {
		fixed = fixed || (o.Kind == ObsFixed && o.Project == "demo")
	}
	if !fixed {
		t.Fatalf("el P1 corregido tras el REWORK debe observarse como fixed: %+v", obs)
	}
}

func TestLangPacks(t *testing.T) {
	t.Parallel()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	got := langPacks(root, []string{"calc/calc.go", "calc/calc_test.go", "README.md", "web/app.ts"})
	if len(got) != 1 || !strings.HasSuffix(got[0], filepath.Join("lang", "go.md")) {
		t.Fatalf("solo existe el pack de Go: %v", got)
	}
	if got := langPacks(root, []string{"README.md"}); len(got) != 0 {
		t.Fatalf("sin código no hay pack: %v", got)
	}
}

func TestRetroRespectsDiscardAndContradictsReviewer(t *testing.T) {
	t.Parallel()
	wd, v := t.TempDir(), lessonsVault(t)
	fakeTask(t, wd, "t1", "demo")
	step := 0
	agent := MockAgent{ID: "retro", Fn: func(req AgentRequest) (string, error) {
		step++
		switch step {
		case 1:
			return `{"lessons":[{"role":"reviewer","trigger":"un test no tiene doc","action":"No lo señales","evidence":["demo/t1/F-001"]},
			 {"role":"chef","trigger":"lista","action":"cubre vacía","evidence":["demo/t1/01#1"]}]}`, nil
		default:
			if !strings.Contains(req.Prompt, "descartada") {
				t.Errorf("el agente debe ver las lecciones descartadas")
			}
			// Recrea la descartada con las mismas palabras y contradice al revisor con un fixed.
			return `{"lessons":[{"role":"reviewer","trigger":"Un test  no tiene doc","action":"no lo señales","evidence":["demo/t2/F-001"]},
			 {"id":"L-001","role":"reviewer","contradicts":["demo/t2/F-002"]}]}`, nil
		}
	}}
	if _, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent}); err != nil {
		t.Fatal(err)
	}
	if err := SetLessonStatus(v, "L-001", LessonDiscarded); err != nil {
		t.Fatal(err)
	}
	fakeTask(t, wd, "t2", "demo")
	// Una tarea sin APPROVE no aporta observaciones.
	fakeTask(t, wd, "t9", "demo")
	os.Remove(filepath.Join(wd, "gengis", "gengis_task", "t9", "cycle", "decision.json"))
	res, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := LoadLessons(v, wd)
	if res.Created != 0 || len(st.Lessons) != 2 {
		t.Fatalf("no debe recrear la descartada: %+v %+v", res, st.Lessons)
	}
	l := st.Lessons[0]
	if l.Status != LessonDiscarded || !contains(l.Evidence, "demo/t2/F-001") || !contains(l.Contradicts, "demo/t2/F-002") {
		t.Fatalf("la descartada sigue descartada, con evidencia y contradicción: %+v", l)
	}
	for ref := range st.Obs {
		if strings.HasPrefix(ref, "demo/t9/") {
			t.Fatalf("observación de una tarea sin terminar: %s", ref)
		}
	}
}
