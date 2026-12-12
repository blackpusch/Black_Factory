package orchestrator

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPostIntegrationDefects(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	git := func(at time.Time, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(day int, file, msg string, extra ...string) {
		t.Helper()
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		p := filepath.Join(repo, file)
		os.MkdirAll(filepath.Dir(p), 0o755)
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.WriteString(msg + "\n")
		f.Close()
		git(at, "add", "-A")
		git(at, append([]string{"commit", "-q", "-m", msg}, extra...)...)
	}
	git(base, "init", "-q", "-b", "main")
	commit(0, "README.md", "init")
	commit(1, "src/a.go", "Tarea A", "--trailer", "Work-Item: WI-A")                                                             // con trailer
	commit(2, "src/b.go", "Tarea legada\n\nIntegrado por Black Factory desde bf/x (commit revisado 1234).\nTarea: tarea-legada") // sin trailer
	commit(3, "src/a.go", "fix(a): corrige A")                                                                                   // defecto de A (2 días)
	commit(4, "src/c.go", "fix: otro archivo")                                                                                   // no toca A ni B
	commit(5, "src/a.go", "feat: nueva función en a")                                                                            // no es fix
	commit(6, "src/b.go", `Revert "algo de b"`)                                                                                  // defecto de la legada
	commit(30, "src/a.go", "hotfix: fuera de ventana")                                                                           // > 14 días después de A
	commit(31, "src/d.go", "Tarea D reciente", "--trailer", "Work-Item: WI-D")                                                   // ventana abierta

	now := base.Add(35 * 24 * time.Hour)
	rep := PostIntegrationDefects([]string{repo}, 14, now)
	if len(rep.Errors) != 0 || len(rep.Tasks) != 3 {
		t.Fatalf("esperaba 3 tareas sin errores: %+v", rep)
	}
	byID := map[string]IntegratedTask{}
	for _, tk := range rep.Tasks {
		byID[tk.WorkItem] = tk
	}
	a, legacy, d := byID["WI-A"], byID["tarea:tarea-legada"], byID["WI-D"]
	if len(a.Defects) != 1 || a.Legacy || a.WindowOpen || len(a.Files) != 1 || a.Files[0] != "src/a.go" {
		t.Fatalf("WI-A: %+v", a)
	}
	if !legacy.Legacy || len(legacy.Defects) != 1 || legacy.WindowOpen {
		t.Fatalf("legada: %+v", legacy)
	}
	if !d.WindowOpen || len(d.Defects) != 0 {
		t.Fatalf("WI-D: %+v", d)
	}
	if rep.Closed != 2 || rep.Defective != 2 || rep.OpenWindows != 1 {
		t.Fatalf("totales: closed=%d defective=%d open=%d", rep.Closed, rep.Defective, rep.OpenWindows)
	}
	// Un repo inexistente se informa sin abortar.
	if bad := PostIntegrationDefects([]string{filepath.Join(repo, "no-existe")}, 0, now); len(bad.Errors) != 1 || bad.WindowDays != DefaultDefectWindowDays {
		t.Fatalf("repo inexistente: %+v", bad)
	}
}

func TestPostIntegrationDefectsLineAttribution(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	run := func(at time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	lines := func(n int, tag string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s %d", tag, i+1)
		}
		return out
	}
	commitFile := func(day int, file string, content []string, msg string, extra ...string) string {
		t.Helper()
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		p := filepath.Join(repo, file)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(strings.Join(content, "\n")+"\n"), 0o644)
		run(at, "add", "-A")
		run(at, append([]string{"commit", "-q", "-m", msg}, extra...)...)
		return run(at, "rev-parse", "HEAD")
	}
	run(base, "init", "-q", "-b", "main")
	// Archivo de 40 líneas ajenas; la tarea reemplaza las líneas 20-22.
	file := lines(40, "base")
	commitFile(0, "x.go", file, "init")
	file[19], file[20], file[21] = "tarea 1", "tarea 2", "tarea 3"
	task := commitFile(1, "x.go", file, "Tarea", "--trailer", "Work-Item: WI-T")

	// 1) fix lejos (línea 2): toca el archivo, no las líneas de la tarea.
	file[1] = "fix lejano"
	far := commitFile(2, "x.go", file, "fix: otra cosa del archivo")
	// 2) guarda añadida justo debajo de la tarea (inserción tras la línea 22).
	file = append(file[:22], append([]string{"if err != nil { return }"}, file[22:]...)...)
	guard := commitFile(3, "x.go", file, "fix(x): guarda junto a lo de la tarea")
	// 3) revert que cita otro SHA (el fix lejano): no es defecto de la tarea.
	file[1] = "base 2"
	revOther := commitFile(4, "x.go", file, `Revert "fix: otra cosa del archivo"`+"\n\nThis reverts commit "+far+".")
	// 4) revert que cita el SHA de la tarea: atribución directa.
	file[19], file[20], file[21] = "base 20", "base 21", "base 22"
	revTask := commitFile(5, "x.go", file, `Revert "Tarea"`+"\n\nThis reverts commit "+task[:12]+".")

	rep := PostIntegrationDefects([]string{repo}, 14, base.Add(30*24*time.Hour))
	if len(rep.Tasks) != 1 {
		t.Fatalf("una tarea: %+v", rep)
	}
	tk := rep.Tasks[0]
	has := func(list []string, sha string) bool {
		for _, s := range list {
			if s == sha {
				return true
			}
		}
		return false
	}
	if has(tk.Defects, far) || !has(tk.FileFixes, far) {
		t.Fatalf("fix lejano: por archivo sí, por líneas no: %+v", tk)
	}
	if !has(tk.Defects, guard) {
		t.Fatalf("la guarda junto a la tarea es defecto (vecindad ±%d): %+v", DefectLineNeighborhood, tk)
	}
	if has(tk.Defects, revOther) {
		t.Fatalf("un revert de otro commit no es defecto de la tarea: %+v", tk)
	}
	if !has(tk.Defects, revTask) {
		t.Fatalf("el revert que cita la tarea es defecto directo: %+v", tk)
	}
	if rep.Defective != 1 || rep.FileFlagged != 1 || len(tk.Defects) != 2 || len(tk.FileFixes) != 4 {
		t.Fatalf("totales: defective=%d file=%d defects=%v file=%v", rep.Defective, rep.FileFlagged, tk.Defects, tk.FileFixes)
	}
}

// Bordes: un fix que solo borra líneas de la tarea, uno que borra el archivo
// entero y una vecindad que se sale del principio del archivo.
func TestPostIntegrationDefectsDeletionsAndEdges(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	run := func(at time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(day int, msg string, files map[string]string, remove ...string) string {
		t.Helper()
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		for f, c := range files {
			os.WriteFile(filepath.Join(repo, f), []byte(c), 0o644)
		}
		for _, f := range remove {
			run(at, "rm", "-q", f)
		}
		run(at, "add", "-A")
		run(at, "commit", "-q", "-m", msg, "--trailer", "Work-Item: WI-"+strings.Fields(msg)[0])
		return run(at, "rev-parse", "HEAD")
	}
	run(base, "init", "-q", "-b", "main")
	write(0, "init base", map[string]string{"a.go": "a1\na2\na3\na4\na5\na6\na7\na8\na9\na10\n", "keep.go": "k\n"})
	// Tarea X: añade dos líneas al principio de a.go y crea solo.go.
	write(1, "X tarea", map[string]string{"a.go": "x1\nx2\na1\na2\na3\na4\na5\na6\na7\na8\na9\na10\n", "solo.go": "s1\ns2\n"})
	// fix que solo BORRA las dos líneas de la tarea (vecindad desde la línea -2).
	del := write(2, "fix: quita lo de X", map[string]string{"a.go": "a1\na2\na3\na4\na5\na6\na7\na8\na9\na10\n"})
	// fix que borra el archivo entero de la tarea.
	gone := write(3, "fix: solo.go sobraba", nil, "solo.go")
	// fix al final de a.go, lejos de la tarea (que ya no tiene líneas en a.go).
	write(4, "fix: final de a", map[string]string{"a.go": "a1\na2\na3\na4\na5\na6\na7\na8\na9\na10 corregida\n"})

	rep := PostIntegrationDefects([]string{repo}, 14, base.Add(30*24*time.Hour))
	var x IntegratedTask
	for _, tk := range rep.Tasks {
		if tk.WorkItem == "WI-X" {
			x = tk
		}
	}
	got := map[string]bool{}
	for _, s := range x.Defects {
		got[s] = true
	}
	if !got[del] || !got[gone] || len(x.Defects) != 2 {
		t.Fatalf("borrado limpio y borrado del archivo son defectos; el fix lejano no: %+v (del=%s gone=%s)", x, del[:7], gone[:7])
	}
}

// Un intento de integración detenido deja refs/blackfactory/integration/<slug>
// con un commit que repite el trailer Work-Item: no es otra tarea.
func TestPostIntegrationDefectsIgnoresBlackFactoryRefs(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	run := func(at time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(day int, file, msg string, extra ...string) string {
		t.Helper()
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		os.WriteFile(filepath.Join(repo, file), []byte(msg+"\n"), 0o644)
		run(at, "add", "-A")
		run(at, append([]string{"commit", "-q", "-m", msg}, extra...)...)
		return run(at, "rev-parse", "HEAD")
	}
	run(base, "init", "-q", "-b", "main")
	commit(0, "README.md", "init")
	// Intento de integración detenido: commit solo alcanzable desde la ref interna.
	run(base, "checkout", "-q", "-b", "intento")
	stopped := commit(1, "a.go", "Tarea 1 (intento)", "--trailer", "Work-Item: WI-1")
	run(base, "update-ref", "refs/blackfactory/integration/x", stopped)
	run(base, "checkout", "-q", "main")
	run(base, "branch", "-q", "-D", "intento")
	// Integración real en main.
	integrated := commit(2, "a.go", "Tarea 1", "--trailer", "Work-Item: WI-1")

	rep := PostIntegrationDefects([]string{repo}, 14, base.Add(30*24*time.Hour))
	if len(rep.Errors) != 0 {
		t.Fatalf("errores: %v", rep.Errors)
	}
	var wi1 []IntegratedTask
	for _, tk := range rep.Tasks {
		if tk.WorkItem == "WI-1" {
			wi1 = append(wi1, tk)
		}
	}
	if len(wi1) != 1 || len(rep.Tasks) != 1 {
		t.Fatalf("esperaba UNA tarea WI-1 (refs/blackfactory/* excluidas): %+v", rep.Tasks)
	}
	if wi1[0].Commit != integrated {
		t.Fatalf("la tarea debe ser la del commit de main %s, no la del intento %s: %+v", integrated[:7], stopped[:7], wi1[0])
	}
}

// Dos commits con el mismo Work-Item en ramas normales distintas son una sola
// tarea: fecha y commit del más antiguo, archivos unidos, y las líneas de
// ambos commits siguen atribuyendo defectos.
func TestPostIntegrationDefectsGroupsByWorkItem(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base, _ := time.Parse(time.RFC3339, "2026-11-01T10:00:00Z")
	run := func(at time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	day := func(n int) time.Time { return base.Add(time.Duration(n) * 24 * time.Hour) }
	commit := func(n int, files map[string][]string, msg string, extra ...string) string {
		t.Helper()
		for f, content := range files {
			os.WriteFile(filepath.Join(repo, f), []byte(strings.Join(content, "\n")+"\n"), 0o644)
		}
		run(day(n), "add", "-A")
		run(day(n), append([]string{"commit", "-q", "-m", msg}, extra...)...)
		return run(day(n), "rev-parse", "HEAD")
	}
	file := make([]string, 40)
	for i := range file {
		file[i] = fmt.Sprintf("base %d", i+1)
	}
	run(base, "init", "-q", "-b", "main")
	commit(0, map[string][]string{"x.go": file}, "init")

	// Rama A (más antigua): WI-2 cambia las líneas 5-7 de x.go.
	run(base, "checkout", "-q", "-b", "rama-a")
	a := append([]string(nil), file...)
	a[4], a[5], a[6] = "wi2 a 1", "wi2 a 2", "wi2 a 3"
	older := commit(1, map[string][]string{"x.go": a}, "Tarea WI-2 (a)", "--trailer", "Work-Item: WI-2")

	// Rama B (más reciente), desde main: WI-2 cambia las líneas 30-32 y crea y.go.
	run(base, "checkout", "-q", "main")
	run(base, "checkout", "-q", "-b", "rama-b")
	b := append([]string(nil), file...)
	b[29], b[30], b[31] = "wi2 b 1", "wi2 b 2", "wi2 b 3"
	newer := commit(2, map[string][]string{"x.go": b, "y.go": {"y"}}, "Tarea WI-2 (b)", "--trailer", "Work-Item: WI-2")

	// Fix posterior que toca solo líneas del commit más reciente.
	b[30] = "wi2 b 2 corregida"
	fix := commit(3, map[string][]string{"x.go": b}, "fix: corrige lo de WI-2")

	rep := PostIntegrationDefects([]string{repo}, 14, day(30))
	if len(rep.Errors) != 0 {
		t.Fatalf("errores: %v", rep.Errors)
	}
	var wi2 []IntegratedTask
	for _, tk := range rep.Tasks {
		if tk.WorkItem == "WI-2" {
			wi2 = append(wi2, tk)
		}
	}
	if len(wi2) != 1 || len(rep.Tasks) != 1 {
		t.Fatalf("esperaba UNA tarea WI-2: %+v", rep.Tasks)
	}
	tk := wi2[0]
	if !tk.Integrated.Equal(day(1)) || tk.Commit != older {
		t.Fatalf("la tarea toma fecha y commit del más antiguo %s (no %s): %+v", older[:7], newer[:7], tk)
	}
	if len(tk.Files) != 2 {
		t.Fatalf("archivos: unión de x.go e y.go: %+v", tk.Files)
	}
	if len(tk.Defects) != 1 || tk.Defects[0] != fix {
		t.Fatalf("el fix sobre las líneas del commit más reciente es defecto de WI-2: %+v", tk)
	}
	if rep.Closed != 1 || rep.Defective != 1 {
		t.Fatalf("totales: closed=%d defective=%d", rep.Closed, rep.Defective)
	}
}

// La misma ruta escrita con barra final, relativa y absoluta es un solo repo;
// se conserva el orden de la primera aparición.
func TestDedupReposNormalizesPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	other := filepath.Join(dir, "otro")
	os.MkdirAll(repo, 0o755)
	os.MkdirAll(other, 0o755)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(cwd, repo)
	if err != nil || filepath.IsAbs(rel) {
		t.Fatalf("no se pudo construir la ruta relativa de %s: %v", repo, err)
	}
	got := DedupRepos([]string{repo + string(filepath.Separator), other, rel, repo, ""})
	if len(got) != 2 {
		t.Fatalf("esperaba dos repos (repo y otro), obtuvo %v", got)
	}
	want, _ := filepath.EvalSymlinks(repo)
	wantOther, _ := filepath.EvalSymlinks(other)
	if got[0] != want || got[1] != wantOther {
		t.Fatalf("orden o normalización incorrectos: %v (esperaba [%s %s])", got, want, wantOther)
	}
}

// Un enlace simbólico al repo y una ruta que no existe (solo Abs + Clean).
func TestDedupReposSymlinksAndMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	os.MkdirAll(repo, 0o755)
	link := filepath.Join(dir, "enlace")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("sin enlaces simbólicos: %v", err)
	}
	missing := filepath.Join(dir, "no-existe")
	got := DedupRepos([]string{link, repo, missing + string(filepath.Separator), missing})
	if len(got) != 2 {
		t.Fatalf("esperaba repo y la ruta inexistente: %v", got)
	}
	if want, _ := filepath.EvalSymlinks(repo); got[0] != want {
		t.Fatalf("el enlace debía resolverse a %s: %v", want, got)
	}
	if got[1] != missing {
		t.Fatalf("la ruta inexistente queda con Abs + Clean: %v", got)
	}
}

func TestReposFromWorkdirsFallsBackToConvention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Repo con workdir por convención y records viejos sin campo repo.
	repo := filepath.Join(dir, "My Game")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	old := repo + ".blackfactory"
	os.MkdirAll(filepath.Join(old, "runs"), 0o755)
	os.WriteFile(filepath.Join(old, "runs", "WI-1.json"), []byte(`{"stage":"integrated"}`), 0o644)
	// Workdir con records nuevos que sí guardan el repo.
	other := filepath.Join(dir, "x", "otro.blackfactory")
	os.MkdirAll(filepath.Join(other, "runs"), 0o755)
	os.WriteFile(filepath.Join(other, "runs", "WI-2.json"), []byte(`{"repo":"/r/otro"}`), 0o644)
	// Workdir sin convención ni repo: se ignora.
	lost := filepath.Join(dir, "suelto")
	os.MkdirAll(filepath.Join(lost, "runs"), 0o755)
	got := ReposFromWorkdirs([]string{old, other, lost})
	if len(got) != 2 || got[0] != "/r/otro" || got[1] != repo {
		t.Fatalf("repos: %v", got)
	}
}
