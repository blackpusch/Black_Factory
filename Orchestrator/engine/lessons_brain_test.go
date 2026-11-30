package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	brain "blackfactory/brain"
)

// retroWith ejecuta una retro con un agente que siempre responde lo mismo.
func retroWith(t *testing.T, vault, workdir, answer string) RetroResult {
	t.Helper()
	agent := MockAgent{ID: "retro", Fn: func(AgentRequest) (string, error) { return answer, nil }}
	res, err := Retro(t.Context(), RetroOptions{Vault: vault, WorkDir: workdir, Agent: agent})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func lessonIDs(ls []Lesson) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

// Criterios de la issue #3: las lecciones sobreviven al workdir, se comparten
// entre repositorios a través de la bóveda y una lección de proyecto no sale de él.
func TestLessonsLiveInTheVaultAndAreSharedAcrossRepos(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)

	// Repositorio A (proyecto alfa): dos tareas → una lección de chef (confianza 0.5) y otra
	// solo de alfa que la retro de B no confirma.
	wdA := t.TempDir()
	fakeTask(t, wdA, "t1", "alfa")
	fakeTask(t, wdA, "t2", "alfa")
	retroWith(t, v, wdA, `{"lessons":[
	 {"role":"chef","trigger":"la función recibe una lista","action":"Cubre la lista vacía","evidence":["alfa/t1/01#1","alfa/t2/01#1"]},
	 {"role":"chef","trigger":"un cambio toca el P1 corregido","action":"Valida la entrada vacía","evidence":["alfa/t1/F-002","alfa/t2/F-002"]}]}`)

	// Borrar el workdir de A no pierde ninguna lección.
	if err := os.RemoveAll(wdA); err != nil {
		t.Fatal(err)
	}
	if got := lessonIDs(LessonsFor(v, "alfa", "chef")); len(got) != 2 {
		t.Fatalf("las lecciones de A deben seguir en la bóveda tras borrar su workdir: %v", got)
	}

	// Repositorio B (proyecto beta), con una tarea del MISMO nombre que en A: no colisiona.
	wdB := t.TempDir()
	fakeTask(t, wdB, "t1", "beta")
	res := retroWith(t, v, wdB, `{"lessons":[{"id":"L-001","role":"chef","evidence":["beta/t1/01#1"]}]}`)
	if res.Updated != 1 || res.Created != 0 {
		t.Fatalf("la retro de B debe confirmar L-001 de A: %+v", res)
	}
	st, err := LoadLessons(v, wdB)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Obs["beta/t1/01#1"]; !ok {
		t.Fatalf("la observación de B debe guardarse con su proyecto: %v", st.Obs)
	}
	if st.Lessons[0].Scope != "global" || st.Lessons[0].Confidence != 0.7 {
		t.Fatalf("confirmada en dos proyectos (3 tareas): global y 0.7: %+v", st.Lessons[0])
	}

	// La global llega a un tercer proyecto; la de alfa, no.
	if got := lessonIDs(LessonsFor(v, "gamma", "chef")); len(got) != 1 || got[0] != "L-001" {
		t.Fatalf("en gamma solo debe inyectarse la lección global: %v", got)
	}
	if got := lessonIDs(LessonsFor(v, "beta", "chef")); len(got) != 1 || got[0] != "L-001" {
		t.Fatalf("una lección de alfa no llega a beta: %v", got)
	}

	// La contabilidad de cada repositorio queda en su workdir, no en la bóveda.
	if _, err := os.Stat(filepath.Join(wdB, "retro.json")); err != nil {
		t.Fatalf("falta la contabilidad de la retro en el workdir: %v", err)
	}
	doc, _ := os.ReadFile(filepath.Join(v, filepath.FromSlash(LessonsDocPath)))
	if strings.Contains(string(doc), "processed") || strings.Contains(string(doc), `"seen"`) {
		t.Fatalf("la contabilidad operativa no va a la bóveda:\n%s", doc)
	}

	// La bóveda sigue siendo válida (lo que comprueba brain verify).
	rep, err := brain.ValidateVault(v)
	if err != nil || !rep.OK {
		t.Fatalf("brain verify debe seguir en verde: %v %+v", err, rep.Issues)
	}
}

// Las rutas de perfil de usuario de las observaciones no llegan a la bóveda (G4).
func TestLessonsRedactPersonalPathsForTheVault(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	wd := t.TempDir()
	fakeTask(t, wd, "t1", "alfa")
	// QA con la ruta de un usuario en las notas.
	st, err := LoadLessons(v, wd)
	if err != nil {
		t.Fatal(err)
	}
	st.Obs["alfa/t1/01#1"] = LessonObs{Ref: "alfa/t1/01#1", Project: "alfa", Task: "t1", Kind: ObsQAFail, Text: "falló cd /Users/alice/app && go test"}
	st.Lessons = []Lesson{{ID: "L-001", Role: "chef", Trigger: "abre /home/bob/repo", Action: "usa rutas relativas", Evidence: []string{"alfa/t1/01#1"}, Status: LessonActive}}
	st.Next = 2
	scoreLessons(&st)
	if err := saveLessons(v, wd, st); err != nil {
		t.Fatalf("G4 no debe bloquear las lecciones: %v", err)
	}
	doc, _ := os.ReadFile(filepath.Join(v, filepath.FromSlash(LessonsDocPath)))
	if !strings.Contains(string(doc), "L-001") || !strings.Contains(string(doc), "REDACTED:G4") {
		t.Fatalf("la lección debe guardarse, con las rutas redactadas:\n%s", doc)
	}
	if strings.Contains(string(doc), "/Users/alice") || strings.Contains(string(doc), "/home/bob") {
		t.Fatalf("rutas personales en la bóveda:\n%s", doc)
	}
	// Guardar lo mismo otra vez no crea otra propuesta ni otra línea en log.md.
	before, _ := os.ReadFile(filepath.Join(v, "log.md"))
	st2, _ := LoadLessons(v, wd)
	if err := saveLessons(v, wd, st2); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(v, "log.md"))
	if string(before) != string(after) {
		t.Fatalf("sin cambios no debe escribirse la bóveda:\n%s", after)
	}
}

// Un lecciones.json de versiones anteriores se migra a la bóveda sin perder ID,
// confianza ni estado; si el ID ya existe en la bóveda, se renumera.
func TestMigrateLegacyLessons(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	wdOther := t.TempDir()
	fakeTask(t, wdOther, "t5", "beta")
	// La bóveda ya tiene una L-001 de otro proyecto.
	retroWith(t, v, wdOther, `{"lessons":[{"role":"reviewer","trigger":"un test no tiene doc","action":"No lo señales","evidence":["beta/t5/F-001"]}]}`)

	wd := t.TempDir()
	fakeTask(t, wd, "t1", "demo")
	fakeTask(t, wd, "t2", "demo")
	legacy := LessonStore{Next: 3,
		Lessons: []Lesson{
			{ID: "L-001", Role: "chef", Trigger: "la función recibe una lista", Action: "Cubre la lista vacía", Evidence: []string{"t1/01#1", "t2/01#1"}, Status: LessonPinned},
			// Misma lección que la de la bóveda: se fusiona y conserva la decisión humana.
			{ID: "L-002", Role: "reviewer", Trigger: "un test no tiene doc", Action: "No lo señales", Evidence: []string{"t1/F-001"}, Status: LessonDiscarded},
		},
		Processed: []string{"t1/01#1", "t2/01#1", "t1/F-001"},
		Seen:      map[string]int{"t2/F-002": 2},
		Obs: map[string]LessonObs{
			"t1/01#1":  {Ref: "t1/01#1", Project: "demo", Task: "t1", Kind: ObsQAFail, Text: "a"},
			"t2/01#1":  {Ref: "t2/01#1", Project: "demo", Task: "t2", Kind: ObsQAFail, Text: "b"},
			"t1/F-001": {Ref: "t1/F-001", Project: "demo", Task: "t1", Kind: ObsFalse, Text: "c"},
		},
	}
	writeJSONFile(t, legacyLessonsPath(wd), legacy)
	os.WriteFile(filepath.Join(wd, "lecciones.md"), []byte("vista antigua"), 0o644)

	n, err := MigrateLegacyLessons(v, wd)
	if err != nil || n != 2 {
		t.Fatalf("migradas=%d err=%v", n, err)
	}
	st, err := LoadLessons(v, wd)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Lessons) != 2 {
		t.Fatalf("una nueva y una fusionada: %+v", st.Lessons)
	}
	var chef, rev Lesson
	for _, l := range st.Lessons {
		if l.Role == "chef" {
			chef = l
		} else {
			rev = l
		}
	}
	if chef.ID != "L-002" || chef.Status != LessonPinned || chef.Confidence != 0.9 || !contains(chef.Evidence, "demo/t1/01#1") {
		t.Fatalf("lección migrada (renumerada, fijada, con referencias del proyecto): %+v", chef)
	}
	if rev.ID != "L-001" || rev.Status != LessonDiscarded || !contains(rev.Evidence, "demo/t1/F-001") || !contains(rev.Evidence, "beta/t5/F-001") {
		t.Fatalf("lección fusionada (conserva el descarte humano y une la evidencia): %+v", rev)
	}
	if !contains(st.Processed, "demo/t1/01#1") || st.Seen["demo/t2/F-002"] != 2 {
		t.Fatalf("contabilidad migrada con referencias del proyecto: %v %v", st.Processed, st.Seen)
	}
	if _, err := os.Stat(legacyLessonsPath(wd)); !os.IsNotExist(err) {
		t.Fatalf("el archivo antiguo debe renombrarse: %v", err)
	}
	if _, err := os.Stat(legacyLessonsPath(wd) + ".migrado"); err != nil {
		t.Fatalf("falta la copia lecciones.json.migrado: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wd, "lecciones.md")); !os.IsNotExist(err) {
		t.Fatalf("la vista antigua sobra: %v", err)
	}
	// Una retro posterior no reenvía al agente lo ya procesado antes de migrar.
	agent := MockAgent{ID: "retro", Fn: func(req AgentRequest) (string, error) {
		if strings.Contains(req.Prompt, `"demo/t1/01#1"`) {
			t.Errorf("una observación procesada antes de migrar no se reenvía")
		}
		return `{"lessons":[]}`, nil
	}}
	if _, err := Retro(t.Context(), RetroOptions{Vault: v, WorkDir: wd, Agent: agent}); err != nil {
		t.Fatal(err)
	}
}

// --pin/--discard/--activate funcionan solo con la bóveda (sin workdir).
func TestSetLessonStatusNeedsOnlyTheVault(t *testing.T) {
	t.Parallel()
	v := lessonsVault(t)
	wd := t.TempDir()
	fakeTask(t, wd, "t1", "demo")
	retroWith(t, v, wd, `{"lessons":[{"role":"chef","trigger":"a","action":"b","evidence":["demo/t1/01#1"]}]}`)
	os.RemoveAll(wd)
	if err := SetLessonStatus(v, "L-001", LessonPinned); err != nil {
		t.Fatal(err)
	}
	if got := LessonsFor(v, "demo", "chef"); len(got) != 1 || got[0].Status != LessonPinned || got[0].Confidence != 0.9 {
		t.Fatalf("fijada desde la bóveda: %+v", got)
	}
	if err := SetLessonStatus(v, "L-404", LessonPinned); err == nil {
		t.Fatal("una lección inexistente debe dar error")
	}
}
