package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

var now = time.Date(2026, 11, 26, 17, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRepo crea un repo Git destino con un commit inicial.
func newRepo(t *testing.T) string {
	t.Helper()
	r := filepath.Join(t.TempDir(), "app")
	os.MkdirAll(filepath.Join(r, "src", "export"), 0o755)
	os.WriteFile(filepath.Join(r, "src", "export", "orders.txt"), []byte("id\n"), 0o644)
	runGit(t, r, "init", "-q")
	runGit(t, r, "config", "user.email", "t@t")
	runGit(t, r, "config", "user.name", "t")
	runGit(t, r, "config", "commit.gpgsign", "false")
	runGit(t, r, "add", "-A")
	runGit(t, r, "commit", "-qm", "init")
	return r
}

func newVault(t *testing.T) string {
	t.Helper()
	v := filepath.Join(t.TempDir(), "vault")
	if err := bfcore.InitVault(v, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	return v
}

func triagedWI(t *testing.T, fields map[string]string, decisions ...string) string {
	t.Helper()
	p, err := intake.New(intake.NewOptions{Dir: t.TempDir(), Title: "Total en el CSV de pedidos", Request: "Añade el total al CSV", Source: "cli", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	var keys []string
	for k := range fields {
		keys = append(keys, k)
	}
	s, _ := intake.SetFrontmatter(string(raw), keys, fields)
	for _, d := range decisions {
		s = strings.Replace(s, intake.SectionDecision+"\n", intake.SectionDecision+"\n- "+d+"\n", 1)
	}
	os.WriteFile(p, []byte(s), 0o644)
	wi, _ := intake.Load(p)
	dec := intake.Classify(wi)
	s, _ = intake.SetFrontmatter(wi.Raw, []string{"status", "lane", "lane_reason", "triaged_at"}, map[string]string{
		"status": "triaged", "lane": dec.Lane, "lane_reason": intake.Quote(dec.Reason), "triaged_at": `"t"`})
	os.WriteFile(p, []byte(s), 0o644)
	return p
}

func replaceSection(t *testing.T, path, heading, content string) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	s := string(raw)
	i := strings.Index(s, heading+"\n")
	if i < 0 {
		t.Fatalf("no está %s en %s", heading, path)
	}
	end := len(s)
	if j := strings.Index(s[i+len(heading):], "\n## "); j >= 0 {
		end = i + len(heading) + j + 1
	}
	os.WriteFile(path, []byte(s[:i]+heading+"\n\n"+content+"\n\n"+s[end:]), 0o644)
}

// readyFTD devuelve un FTD que supera su gate, con dos tareas pendientes y alcance src/export/.
func readyFTD(t *testing.T, vault string) string {
	t.Helper()
	wi := triagedWI(t, map[string]string{"authorizes_change": "yes", "scope_size": "bounded",
		"decisions_interdependent": "false", "affected_paths": "[src/export/]"})
	p, err := specwriter.New(specwriter.NewOptions{WorkItemPath: wi, Vault: vault, Project: "pedidos", Author: "Ana", Branch: "feat/total-csv", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, p, "## Intent", "Exponer el total por pedido.")
	replaceSection(t, p, "## Scope", "Dentro: columna total. Fuera: otras columnas.")
	replaceSection(t, p, "## Checklist", "- [ ] Añadir columna total — el CSV contiene la cabecera total\n- [ ] Documentar columna — el archivo menciona el total")
	replaceSection(t, p, "## Next", "Construir con gengis.")
	if r, _ := specwriter.Gate(p, false); !r.OK {
		t.Fatalf("FTD de prueba no pasa el gate: %+v", r.Issues)
	}
	return p
}

// fillChunks completa los marcadores como haría el Preparador.
func fillChunks(t *testing.T, taskDir string, cmds map[string]string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(taskDir, "chunks", "*.md"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".md")
		raw, _ := os.ReadFile(f)
		s := strings.Replace(string(raw), "`<COMANDO_VERIFICACION>`", "`"+cmds[id]+"`", 1)
		s = strings.Replace(s, "`<COMANDO_ROJO>`", "ninguna — los tests de este paquete validan el motor, no la entrega", 1)
		s = strings.Replace(s, "<PRUEBA_DE_FALLO>", "sin el cambio, el comando sale con código distinto de 0", 1)
		os.WriteFile(f, []byte(s), 0o644)
	}
}

func TestFTD_TaskReadyGengisEvidence_EndToEnd(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	doc := readyFTD(t, vault)
	tasks := filepath.Join(t.TempDir(), "gengis_task")
	wtRoot := filepath.Join(t.TempDir(), "wt")

	res, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: tasks, WorktreeRoot: wtRoot, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.Chunks != 3 || res.Branch != "bf/total-en-el-csv-de-pedidos" {
		t.Fatalf("resultado inesperado: %+v", res)
	}
	// Worktree real en la rama del documento; el repo principal no cambia de rama.
	out, _ := exec.Command("git", "-C", res.Worktree, "branch", "--show-current").Output()
	if strings.TrimSpace(string(out)) != res.Branch {
		t.Fatalf("worktree en rama %q", out)
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--show-current").Output(); strings.TrimSpace(string(out)) == res.Branch {
		t.Fatal("el repo principal no debe cambiar de rama")
	}
	// Con marcadores, no está lista.
	if issues := Ready(res.TaskDir); len(issues) == 0 || !strings.Contains(strings.Join(issues, "\n"), "COMANDO_VERIFICACION") {
		t.Fatalf("debía detectar marcadores: %v", issues)
	}
	ids := []string{"01_anadir-columna-total", "02_documentar-columna", "03_integracion"}
	fillChunks(t, res.TaskDir, map[string]string{
		ids[0]: "grep -q total src/export/orders.txt",
		ids[1]: "grep -q documentado src/export/orders.txt",
		ids[2]: "test -f src/export/orders.txt",
	})
	if issues := Ready(res.TaskDir); len(issues) > 0 {
		t.Fatalf("debía estar lista: %v", issues)
	}
	// gengis parsea el alcance y el destino que escribió build.
	_, scope, _, _, err := ring.ParseTaskFromDir(res.TaskDir)
	if err != nil || !scope.Allows("src/export/orders.txt") || scope.Allows("README.md") {
		t.Fatalf("alcance mal generado: %+v %v", scope, err)
	}

	// Antes de construir, Completion dice exactamente qué falta.
	if c, err := Completion(res.TaskDir); err != nil || c.Complete || !strings.Contains(strings.Join(c.Missing, "\n"), "falta .ring/state.json") ||
		!strings.Contains(strings.Join(c.Missing, "\n"), "«Añadir columna total — el CSV contiene la cabecera total»") {
		t.Fatalf("completion antes de construir: %+v %v", c, err)
	}
	// Anillo real: plan → (Chef edita) check → decide GO_NEXT, por chunk.
	ctx := context.Background()
	root := filepath.Dir(tasks)
	cfg := func(in string) ring.CLIConfig {
		var b bytes.Buffer
		return ring.CLIConfig{GengisRoot: root, TaskDir: res.TaskDir, Now: func() time.Time { return now }, In: strings.NewReader(in), Out: &b}
	}
	if err := ring.PlanTask(ctx, cfg("s\nok\n")); err != nil {
		t.Fatal(err)
	}
	edits := []string{"id,total\n", "id,total\n# total documentado\n", ""}
	for i, e := range edits {
		if e != "" {
			os.WriteFile(filepath.Join(res.Worktree, "src", "export", "orders.txt"), []byte(e), 0o644)
		}
		if err := ring.CheckChunk(ctx, cfg("")); err != nil {
			t.Fatalf("check %s: %v", ids[i], err)
		}
		if err := ring.DecideChunk(ctx, cfg("GO_NEXT\nverificado\n"), ring.DecideOptions{}); err != nil {
			t.Fatalf("decide %s: %v", ids[i], err)
		}
	}

	// Anillo DONE pero sin build evidence: faltan las marcas del documento.
	if c, _ := Completion(res.TaskDir); c.Complete || !strings.Contains(strings.Join(c.Missing, "\n"), "ejecuta build evidence") {
		t.Fatalf("completion sin build evidence: %+v", c)
	}
	ev, err := Evidence(res.TaskDir)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := Completion(res.TaskDir); err != nil || !c.Complete {
		t.Fatalf("completion tras build evidence: %+v %v", c, err)
	}
	if len(ev.Marked) != 2 || len(ev.Pending) != 0 || ev.TaskStatus != "DONE" {
		t.Fatalf("evidencia: %+v", ev)
	}
	raw, _ := os.ReadFile(doc)
	s := string(raw)
	for _, w := range []string{"- [x] Añadir columna total", "- [x] Documentar columna",
		"`grep -q total src/export/orders.txt` → código de salida 0", "Integración (03_integracion)"} {
		if !strings.Contains(s, w) {
			t.Fatalf("falta %q en el FTD:\n%s", w, s)
		}
	}
	if r, _ := specwriter.Gate(doc, false); !r.OK {
		t.Fatalf("el FTD con evidencia debe seguir pasando el gate: %+v", r.Issues)
	}
	// Idempotente.
	if ev2, err := Evidence(res.TaskDir); err != nil || len(ev2.Marked) != 0 {
		t.Fatalf("segunda ejecución no debe marcar nada: %+v %v", ev2, err)
	}
	if after, _ := os.ReadFile(doc); string(after) != s {
		t.Fatal("segunda ejecución no debe modificar el documento")
	}
	if rep, _ := bfcore.ValidateVault(vault); !rep.OK {
		t.Fatalf("la bóveda debe seguir válida: %+v", rep.Issues)
	}
}

func TestASDD_PlanRequiresApprovedSpecAndStaysBound(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	wi := triagedWI(t, map[string]string{"authorizes_change": "yes", "scope_size": "large",
		"decisions_interdependent": "false", "affected_paths": "[src/export/]"}, "Formato del total — condiciona: el test del CSV")
	spec, err := specwriter.New(specwriter.NewOptions{WorkItemPath: wi, Vault: vault, Project: "pedidos", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Plan(spec, now); err == nil {
		t.Fatal("una spec sin completar ni aprobar no debe generar plan")
	}
	replaceSection(t, spec, "## What the user can do", "Descargar el CSV con total.")
	replaceSection(t, spec, "## Expected result", "CSV con total.\nReference: ejemplo aprobado.")
	replaceSection(t, spec, "## What it must respect", "Formato actual.")
	replaceSection(t, spec, "## How it proves it", "Test del CSV.")
	replaceSection(t, spec, "## Out of scope", "Excel.")
	replaceSection(t, spec, "## Open decisions", "- [x] Formato del total — condiciona: el test del CSV — dos decimales")
	if _, err := Plan(spec, now); err == nil {
		t.Fatal("una spec no aprobada no debe generar plan")
	}
	if err := specwriter.Approve(spec, "Ana", now); err != nil {
		t.Fatal(err)
	}
	plan, err := Plan(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(plan, filepath.Join("pedidos", "plans", "total-en-el-csv-de-pedidos.md")) {
		t.Fatalf("ruta del plan: %s", plan)
	}
	replaceSection(t, plan, "## Approach", "Añadir la columna en el exportador.")
	replaceSection(t, plan, "## Tasks", "- [ ] Añadir columna — test del CSV pasa")
	if r, _ := specwriter.Gate(plan, false); !r.OK {
		t.Fatalf("plan completo debe pasar: %+v", r.Issues)
	}
	if rep, _ := bfcore.ValidateVault(vault); !rep.OK {
		t.Fatalf("bóveda inválida con el plan: %+v", rep.Issues)
	}
	// Si la spec cambia tras aprobarse, build task se niega.
	replaceSection(t, spec, "## Out of scope", "Excel y PDF.")
	if _, err := Task(TaskOptions{DocPath: plan, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now}); err == nil ||
		!strings.Contains(err.Error(), "spec del plan") {
		t.Fatalf("debía rechazar un plan cuya spec cambió tras aprobarse: %v", err)
	}
	// Re-aprobada con otro contenido: el plan, hecho para la versión anterior, tampoco vale.
	if err := specwriter.Approve(spec, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Task(TaskOptions{DocPath: plan, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now}); err == nil ||
		!strings.Contains(err.Error(), "otro contenido") {
		t.Fatalf("un plan ligado a una aprobación anterior debe rechazarse: %v", err)
	}
	// Plan regenerado para la spec vigente: ahora sí.
	os.Remove(plan)
	plan, err = Plan(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, plan, "## Approach", "Añadir la columna en el exportador.")
	replaceSection(t, plan, "## Tasks", "- [ ] Añadir columna — test del CSV pasa")
	res, err := Task(TaskOptions{DocPath: plan, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now})
	if err != nil || res.Chunks != 2 || res.Branch != "bf/total-en-el-csv-de-pedidos" {
		t.Fatalf("task desde plan: %+v %v", res, err)
	}
}

func TestTaskRefusesBadInputs(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	doc := readyFTD(t, vault)
	if _, err := Task(TaskOptions{DocPath: doc, Repo: t.TempDir(), TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now}); err == nil {
		t.Fatal("un destino que no es repo Git debe fallar")
	}
	tasks, wt := t.TempDir(), t.TempDir()
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: tasks, WorktreeRoot: wt, Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: tasks, WorktreeRoot: wt, Now: now}); err == nil || !strings.Contains(err.Error(), "ya existe") {
		t.Fatalf("no debe sobrescribir una tarea o worktree existentes: %v", err)
	}
	replaceSection(t, doc, "## Intent", "")
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now}); err == nil {
		t.Fatal("un documento que no pasa su gate debe fallar")
	}
}

func TestTaskRejectsExistingBranchAndRecordsBuildBranch(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	doc := readyFTD(t, vault)
	cur, _ := exec.Command("git", "-C", repo, "branch", "--show-current").Output()
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Branch: strings.TrimSpace(string(cur)), Now: now}); err == nil ||
		!strings.Contains(err.Error(), "ya existe") {
		t.Fatalf("una rama existente (la actual) debe rechazarse: %v", err)
	}
	res, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Branch: "bf/mi-rama", Now: now})
	if err != nil || res.Branch != "bf/mi-rama" {
		t.Fatalf("%+v %v", res, err)
	}
	raw, _ := os.ReadFile(doc)
	if !strings.Contains(string(raw), `branch: "bf/mi-rama"`) {
		t.Fatalf("el documento debe registrar la rama del build:\n%s", raw)
	}
}

func TestTaskRollsBackOnFailure(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	doc := readyFTD(t, vault)
	notDir := filepath.Join(t.TempDir(), "archivo")
	os.WriteFile(notDir, []byte("x"), 0o644)
	wt := t.TempDir()
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: notDir, WorktreeRoot: wt, Now: now}); err == nil {
		t.Fatal("tasks-root que es un archivo debe fallar")
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "bf/*").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("no debe quedar rama creada: %s", out)
	}
	// El reintento con una ruta válida funciona (no quedó estado a medias).
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: wt, Now: now}); err != nil {
		t.Fatalf("el reintento debe funcionar: %v", err)
	}
}

// writeState fabrica un .ring/state.json con los chunks indicados (DONE con una evidencia).
func writeState(t *testing.T, taskDir string, chunks []ring.Chunk, replaced []ring.Chunk) {
	t.Helper()
	st := ring.State{TaskID: "x", Status: "RUNNING", Chunks: chunks, Replaced: replaced}
	os.MkdirAll(filepath.Join(taskDir, ".ring"), 0o755)
	js, _ := json.Marshal(st)
	os.WriteFile(filepath.Join(taskDir, ".ring", "state.json"), js, 0o644)
}

func doneChunk(id, cmd string) ring.Chunk {
	return ring.Chunk{ID: id, Status: ring.StatusDone, Attempts: []ring.Attempt{{N: 1, CommitRef: "abc123",
		Evidence: []ring.Evidence{{Command: cmd, ExitCode: 0}}}}}
}

func taskFor(t *testing.T, checklist string) (doc string, res TaskResult) {
	t.Helper()
	vault, repo := newVault(t), newRepo(t)
	doc = readyFTD(t, vault)
	replaceSection(t, doc, "## Checklist", checklist)
	res, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return doc, res
}

func TestEvidenceDuplicateTaskTextsGoToTheRightTask(t *testing.T) {
	t.Parallel()
	doc, res := taskFor(t, "- [ ] A — a\n- [ ] A — b")
	writeState(t, res.TaskDir, []ring.Chunk{{ID: "01_a", Status: ring.StatusPending}, doneChunk("02_a", "echo b"), {ID: "03_integracion"}}, nil)
	if _, err := Evidence(res.TaskDir); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(doc)
	if !strings.Contains(string(raw), "- [ ] A — a") || !strings.Contains(string(raw), "- [x] A — b") {
		t.Fatalf("la evidencia del chunk 02 debe marcar la segunda tarea:\n%s", raw)
	}
}

func TestEvidenceRequiresGateAndBlocksG4(t *testing.T) {
	const home = "/Us" + "ers/ana"
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	doc, res := taskFor(t, "- [ ] A — a")
	writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", "cat /Us"+"ers/alguien/secreto.txt"), {ID: "02_integracion"}}, nil)
	if _, err := Evidence(res.TaskDir); err == nil || !strings.Contains(err.Error(), "G4") {
		t.Fatalf("evidencia con ruta personal debe bloquearse por G4: %v", err)
	}
	writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", "echo ok"), {ID: "02_integracion"}}, nil)
	replaceSection(t, doc, "## Intent", "")
	if _, err := Evidence(res.TaskDir); err == nil || !strings.Contains(err.Error(), "gate") {
		t.Fatalf("un documento que ya no pasa su gate no debe recibir evidencia: %v", err)
	}
}

func TestEvidenceCurrentHome(t *testing.T) {
	const users = "/Us" + "ers/"
	const home = users + "ana"
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	read := func(t *testing.T, path string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	t.Run("registra una sola vez sin modificar el estado", func(t *testing.T) {
		doc, res := taskFor(t, "- [ ] A — a")
		cmd := "cat " + home + "/datos " + home + "\\archivo && cd " + home
		writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", cmd), {ID: "02_integracion"}}, nil)
		state := filepath.Join(res.TaskDir, ".ring", "state.json")
		before := read(t, state)
		if _, err := Evidence(res.TaskDir); err != nil {
			t.Fatal(err)
		}
		first := read(t, doc)
		want := "`cat $HOME/datos $HOME\\archivo && cd $HOME`"
		if bytes.Contains(first, []byte(home)) || bytes.Count(first, []byte(want)) != 1 {
			t.Fatalf("se esperaba el comando con $HOME una sola vez:\n%s", first)
		}
		if !bytes.Equal(before, read(t, state)) {
			t.Fatal("Evidence modificó .ring/state.json")
		}
		if _, err := Evidence(res.TaskDir); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, read(t, doc)) {
			t.Fatal("la segunda llamada a Evidence cambió el documento")
		}
	})

	for _, tc := range []struct{ name, arg string }{
		{"otro usuario", users + "otro/datos"},
		{"ruta anidada de otro usuario", users + "otro" + home + "/datos"},
		{"mismo prefijo", home + "x/datos"},
		{"token", "ghp_" + strings.Repeat("a", 20)},
		{"correo", "ana" + "@dominio.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, res := taskFor(t, "- [ ] A — a")
			cmd := "cat " + home + "/datos " + tc.arg
			writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", cmd), {ID: "02_integracion"}}, nil)
			before := read(t, doc)
			state := filepath.Join(res.TaskDir, ".ring", "state.json")
			beforeState := read(t, state)
			if _, err := Evidence(res.TaskDir); err == nil || !strings.Contains(err.Error(), "G4") {
				t.Fatalf("se esperaba un error G4, se obtuvo %v", err)
			}
			if !bytes.Equal(before, read(t, doc)) {
				t.Fatal("Evidence modificó el documento pese al bloqueo G4")
			}
			if !bytes.Equal(beforeState, read(t, state)) {
				t.Fatal("Evidence modificó .ring/state.json pese al bloqueo G4")
			}
		})
	}
}

func TestEvidenceHomeBoundaries(t *testing.T) {
	const profile = `C:\Us` + `ers\ana`
	const home = "/Us" + "ers/ana"
	for _, tc := range []struct{ home, line, want string }{
		{"", "cd /tmp", "cd /tmp"},
		{"/", "cd /", "cd /"},
		{`C:\`, `cd C:\`, `cd C:\`},
		{home, home + home, "$HOME" + home},
		{profile, `cd "` + profile + `" && dir ` + profile + `\datos`, `cd "$HOME" && dir $HOME\datos`},
		{profile, profile + "x " + profile, profile + "x $HOME"},
	} {
		if got := evidenceWithHome([]string{tc.line}, tc.home)[0]; got != tc.want {
			t.Errorf("home %q, línea %q: se obtuvo %q, se esperaba %q", tc.home, tc.line, got, tc.want)
		}
	}
}

func TestEvidenceReportsUnmatchedAndHandlesResplit(t *testing.T) {
	t.Parallel()
	doc, res := taskFor(t, "- [ ] A — a\n- [ ] B — b")
	// Tarea editada a mano tras build task: el chunk DONE no tiene a quién marcar → error, no silencio.
	raw, _ := os.ReadFile(doc)
	os.WriteFile(doc, []byte(strings.Replace(string(raw), "- [ ] A — a", "- [ ] A renombrada — a", 1)), 0o644)
	writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", "echo a"), {ID: "02_b"}, {ID: "03_integracion"}}, nil)
	if _, err := Evidence(res.TaskDir); err == nil || !strings.Contains(err.Error(), "sin tarea pendiente") {
		t.Fatalf("chunk DONE sin tarea correspondiente debe ser error: %v", err)
	}
	os.WriteFile(doc, raw, 0o644)
	// RESPLIT de 02_b en dos subchunks: la tarea B se marca cuando ambos están DONE.
	writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", "echo a"), doneChunk("02b1", "echo b1"), {ID: "02b2", Status: ring.StatusPending}, {ID: "03_integracion"}},
		[]ring.Chunk{{ID: "02_b"}})
	ev, err := Evidence(res.TaskDir)
	if err != nil || len(ev.Marked) != 1 || strings.Join(ev.Pending, ",") != "02_b,03_integracion" {
		t.Fatalf("con un subchunk pendiente B no se marca: %+v %v", ev, err)
	}
	writeState(t, res.TaskDir, []ring.Chunk{doneChunk("01_a", "echo a"), doneChunk("02b1", "echo b1"), doneChunk("02b2", "echo b2"), {ID: "03_integracion"}},
		[]ring.Chunk{{ID: "02_b"}})
	ev, err = Evidence(res.TaskDir)
	if err != nil || len(ev.Marked) != 1 || ev.Marked[0] != "B" {
		t.Fatalf("con todos los subchunks DONE, B se marca: %+v %v", ev, err)
	}
	after, _ := os.ReadFile(doc)
	if !strings.Contains(string(after), "`echo b2` → código de salida 0 (gengis 02b2") {
		t.Fatalf("falta la evidencia de los subchunks:\n%s", after)
	}
}

func TestPlanSpecPathMustMatchSpecID(t *testing.T) {
	t.Parallel()
	vault := newVault(t)
	wi := triagedWI(t, map[string]string{"authorizes_change": "yes", "scope_size": "large", "decisions_interdependent": "false", "affected_paths": "[src/]"}, "Formato — condiciona: el test")
	spec, _ := specwriter.New(specwriter.NewOptions{WorkItemPath: wi, Vault: vault, Project: "pedidos", Now: now})
	for h, c := range map[string]string{"## What the user can do": "x", "## Expected result": "y\nReference: z", "## What it must respect": "x", "## How it proves it": "x", "## Out of scope": "x", "## Open decisions": "- [x] Formato — condiciona: el test — CSV"} {
		replaceSection(t, spec, h, c)
	}
	specwriter.Approve(spec, "Ana", now)
	plan, err := Plan(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(plan)
	os.WriteFile(plan, []byte(strings.Replace(string(raw), "spec: spec-pedidos-", "spec: spec-otro-", 1)), 0o644)
	if err := checkPlanSpec(plan); err == nil || !strings.Contains(err.Error(), "spec_path apunta") {
		t.Fatalf("un plan cuyo spec no coincide con spec_path debe rechazarse: %v", err)
	}
}

func TestReadyIgnoresAngleTextInDescriptionAndChecksDuplicateIDs(t *testing.T) {
	t.Parallel()
	_, res := taskFor(t, "- [ ] Escapar <HTML> en la salida — la salida no contiene <SCRIPT>")
	fillChunks(t, res.TaskDir, map[string]string{"01_escapar-html-en-la-salida": "true", "02_integracion": "true"})
	if issues := Ready(res.TaskDir); len(issues) > 0 {
		t.Fatalf("<HTML> en la descripción no es un marcador: %v", issues)
	}
	if out := validateChunks([]ring.Chunk{{ID: "a", Spec: "s", Acceptance: []string{"x"}, FailureProof: "f", VerifyCommands: []string{"true"}},
		{ID: "a", Spec: "s", Acceptance: []string{"x"}, FailureProof: "f", VerifyCommands: []string{"true"}}}); len(out) != 1 || !strings.Contains(out[0], "duplicado") {
		t.Fatalf("IDs duplicados: %v", out)
	}
}

func TestTaskFromKeepsPriorWorkAndReviewBase(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	main, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	// Trabajo previo en otra rama (p. ej. la de un FTD promovido).
	runGit(t, repo, "checkout", "-q", "-b", "bf/previo")
	os.WriteFile(filepath.Join(repo, "src", "export", "orders.txt"), []byte("id,margen\n"), 0o644)
	runGit(t, repo, "commit", "-qam", "trabajo previo")
	prev, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	runGit(t, repo, "checkout", "-q", "-")
	doc := readyFTD(t, vault)
	res, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: filepath.Join(t.TempDir(), "gt"), WorktreeRoot: filepath.Join(t.TempDir(), "wt"), From: "bf/previo", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	head, _ := exec.Command("git", "-C", res.Worktree, "rev-parse", "HEAD").Output()
	if string(head) != string(prev) {
		t.Fatal("el worktree debe partir del trabajo previo")
	}
	var man Manifest
	raw, _ := os.ReadFile(filepath.Join(res.TaskDir, "build.json"))
	json.Unmarshal(raw, &man)
	if man.BaseCommit != strings.TrimSpace(string(main)) {
		t.Fatalf("la base de revisión debe ser el merge-base con HEAD (incluye el trabajo previo en la revisión): %s", man.BaseCommit)
	}
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Branch: "bf/otra", From: "no-existe", Now: now}); err == nil {
		t.Fatal("--from inexistente")
	}
	if res.Branch != "bf/total-en-el-csv-de-pedidos-asdd" || !strings.HasSuffix(res.TaskDir, "-asdd") {
		t.Fatalf("con --from los nombres por defecto no chocan con los del FTD: %+v", res)
	}
	// HEAD en la propia rama --from: la revisión excluiría el trabajo previo.
	runGit(t, repo, "checkout", "-q", "bf/previo")
	if _, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: t.TempDir(), WorktreeRoot: t.TempDir(), Branch: "bf/x2", From: "bf/previo", Now: now}); err == nil || !strings.Contains(err.Error(), "rama principal") {
		t.Fatalf("HEAD = --from: %v", err)
	}
}

func TestIDWidthKeepsOrder(t *testing.T) {
	t.Parallel()
	if idWidth(9) != 2 || idWidth(99) != 2 || idWidth(100) != 3 {
		t.Fatal("ancho de ID")
	}
	a, b := fmt.Sprintf("%0*d_x", idWidth(100), 10), fmt.Sprintf("%0*d_integracion", idWidth(100), 100)
	if !(a < b) {
		t.Fatalf("%s debe ordenarse antes que %s", a, b)
	}
}

func TestTask_RejectsInventedCoverPathsAndCitesSiblings(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)
	os.MkdirAll(filepath.Join(repo, "client", "test"), 0o755)
	os.WriteFile(filepath.Join(repo, "client", "test", "smoke.txt"), []byte("ok\n"), 0o644)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "client test dir")

	doc := readyFTD(t, vault)
	raw, _ := os.ReadFile(doc)
	updated, err := intake.SetFrontmatter(string(raw), []string{"covers_paths"}, map[string]string{
		"covers_paths": "[client/tests/]",
	})
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(doc, []byte(updated), 0o644)

	tasks := filepath.Join(t.TempDir(), "gt")
	wt := filepath.Join(t.TempDir(), "wt")
	_, err = Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: tasks, WorktreeRoot: wt, Now: now})
	if err == nil {
		t.Fatal("debía rechazar client/tests/ cuando solo existe client/test/")
	}
	if !strings.Contains(err.Error(), "client/tests/") || !strings.Contains(err.Error(), "test/") {
		t.Fatalf("error debía citar ruta inválida y hermano real test/: %v", err)
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "bf/*").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("no debía crear rama tras rechazar covers_paths: %s", out)
	}
}

func TestTask_LoadsProjectConfigFromBaseCommitAndPropagatesToRing(t *testing.T) {
	t.Parallel()
	vault, repo := newVault(t), newRepo(t)

	// Commit inicial con .blackfactory.json en BaseCommit.
	cfgJSON := `{
  "maturity": "beta",
  "formatters": [{"extensions": [".go"], "command": ["gofmt", "-w"]}],
  "sidecars": [".uid"],
  "ignore_generated": [".godot/**", ".DS_Store"]
}
`
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(cfgJSON), 0o644)
	runGit(t, repo, "add", ".blackfactory.json")
	runGit(t, repo, "commit", "-qm", "project config")

	// Modificación sucia sin commitear en el working tree (NO debe leerse).
	dirtyJSON := `{
  "maturity": "prod",
  "formatters": [{"extensions": [".go"], "command": ["eviltool"]}],
  "sidecars": [".bad"],
  "ignore_generated": ["dirty/**"]
}
`
	os.WriteFile(filepath.Join(repo, ".blackfactory.json"), []byte(dirtyJSON), 0o644)

	doc := readyFTD(t, vault)
	tasks := filepath.Join(t.TempDir(), "gengis_task")
	wt := filepath.Join(t.TempDir(), "wt")

	// 1) Sin overrides: hereda todo de BaseCommit (ignorando working tree sucio).
	res, err := Task(TaskOptions{DocPath: doc, Repo: repo, TasksRoot: tasks, WorktreeRoot: wt, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var man Manifest
	rawMan, _ := os.ReadFile(filepath.Join(res.TaskDir, "build.json"))
	if err := json.Unmarshal(rawMan, &man); err != nil {
		t.Fatal(err)
	}
	if man.Maturity != bfcore.MaturityBeta {
		t.Fatalf("Maturity = %q, esperado beta (desde BaseCommit)", man.Maturity)
	}
	if len(man.Formatters) != 1 || man.Formatters[0].Command[0] != "gofmt" {
		t.Fatalf("Formatters inesperados: %+v", man.Formatters)
	}
	if strings.Join(man.Sidecars, ",") != ".uid" || strings.Join(man.IgnoreGenerated, ",") != ".godot/**,.DS_Store" {
		t.Fatalf("Sidecars/IgnoreGenerated inesperados: %v / %v", man.Sidecars, man.IgnoreGenerated)
	}

	// Propagación a index.md y .ring/state.json vía ring.PlanTask.
	fillChunks(t, res.TaskDir, map[string]string{
		"01_anadir-columna-total": "true",
		"02_documentar-columna":   "true",
		"03_integracion":          "true",
	})
	var outBuf bytes.Buffer
	cfg := ring.CLIConfig{
		GengisRoot: filepath.Dir(tasks),
		TaskDir:    res.TaskDir,
		Now:        func() time.Time { return now },
		In:         strings.NewReader("s\nok\n"),
		Out:        &outBuf,
	}
	if err := ring.PlanTask(context.Background(), cfg); err != nil {
		t.Fatalf("PlanTask: %v", err)
	}
	rawState, err := os.ReadFile(filepath.Join(res.TaskDir, ".ring", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st ring.State
	if err := json.Unmarshal(rawState, &st); err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.Scope.Sidecars, ",") != ".uid" || strings.Join(st.Scope.IgnoreGenerated, ",") != ".godot/**,.DS_Store" {
		t.Fatalf("state.json Scope = %+v", st.Scope)
	}

	// 2) Overrides en TaskOptions tienen precedencia sobre BaseCommit.
	doc2 := readyFTD(t, newVault(t))
	res2, err := Task(TaskOptions{
		DocPath:         doc2,
		Repo:            repo,
		TasksRoot:       filepath.Join(t.TempDir(), "gt2"),
		WorktreeRoot:    filepath.Join(t.TempDir(), "wt2"),
		Branch:          "bf/override-test",
		Maturity:        bfcore.MaturityProd,
		Sidecars:        []string{".import"},
		IgnoreGenerated: []string{"*.tmp"},
		Now:             now,
	})
	if err != nil {
		t.Fatal(err)
	}
	var man2 Manifest
	rawMan2, _ := os.ReadFile(filepath.Join(res2.TaskDir, "build.json"))
	_ = json.Unmarshal(rawMan2, &man2)
	if man2.Maturity != bfcore.MaturityProd || strings.Join(man2.Sidecars, ",") != ".import" || strings.Join(man2.IgnoreGenerated, ",") != "*.tmp" {
		t.Fatalf("overrides no aplicados: %+v", man2)
	}
}
