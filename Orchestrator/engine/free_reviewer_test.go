package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	reviewers "blackfactory/reviewers"
	riskgate "blackfactory/riskgate"
)

// Estas pruebas no son paralelas: cambian freeIntakeTempParent y ejecutan un
// opencode falso recién escrito (ver free_providers_test.go).

const (
	freeReviewerPermits = `{"free_providers": true, "free_reviewers": true}`
	freeReviewerLGTM    = "[✅ LGTM]"
)

// fakeFreeReviewerScript es un opencode falso: registra cada llamada (prompt,
// argumentos y una copia de su carpeta de trabajo) y responde con resp.<n> o
// resp.last.
const fakeFreeReviewerScript = `#!/bin/sh
R='%s'
n=$(cat "$R/count" 2>/dev/null || echo 0)
n=$((n+1))
echo "$n" > "$R/count"
cat > "$R/prompt.$n"
for a in "$@"; do printf '%%s\n' "$a"; done > "$R/args.$n"
mkdir "$R/dir.$n"
cp -R . "$R/dir.$n/"
r="$R/resp.$n"
[ -f "$r" ] || r="$R/resp.last"
if [ "$(cat "$r")" = "FAIL" ]; then
  echo "el modelo gratuito se cayó" >&2
  exit 1
fi
cat "$r"
`

type fakeFreeReviewer struct{ fakeFreeIntake }

func newFakeFreeReviewer(t *testing.T, responses ...string) fakeFreeReviewer {
	t.Helper()
	f := fakeFreeReviewer{newFakeFreeIntake(t, responses...)}
	if err := os.WriteFile(f.bin, []byte(fmt.Sprintf(fakeFreeReviewerScript, f.rec)), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// material devuelve los archivos de la carpeta que recibió en su llamada n.
func (f fakeFreeReviewer) material(t *testing.T, n int) map[string]string {
	t.Helper()
	root := filepath.Join(f.rec, "dir."+strconv.Itoa(n))
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			t.Errorf("%s no es un archivo normal", p)
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = readFreeIntakeFile(t, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// assertPrivate comprueba que lo que recibió el gratuito en su llamada n no
// contiene rutas del equipo ni ninguno de los textos prohibidos.
func (f fakeFreeReviewer) assertPrivate(t *testing.T, o Options, n int, forbidden ...string) {
	t.Helper()
	all := f.material(t, n)
	all["(prompt)"], all["(argumentos)"] = f.read(t, "prompt", n), f.read(t, "args", n)
	forbidden = append(freeIntakeForbiddenPaths(&run{o: o}), forbidden...)
	for name, text := range all {
		for _, bad := range forbidden {
			if strings.Contains(text, bad) {
				t.Errorf("llamada %d: %s contiene %q", n, name, bad)
			}
		}
	}
	if strings.Contains(all["(argumentos)"], "--add-dir") {
		t.Errorf("el gratuito recibió carpetas adicionales:\n%s", all["(argumentos)"])
	}
}

// ---------------------------------------------------------------- corrida completa

type freeReviewerRun struct {
	o            Options
	log          bytes.Buffer
	fake         fakeFreeReviewer
	parent       string
	primaryCalls int
}

// newFreeReviewerRun prepara una corrida en la que el revisor de calidad no
// tiene cuota y su único respaldo es el gratuito. config es el
// .blackfactory.json del commit base.
func newFreeReviewerRun(t *testing.T, config string, responses ...string) *freeReviewerRun {
	t.Helper()
	f := &freeReviewerRun{fake: newFakeFreeReviewer(t, responses...), parent: useFreeIntakeTempParent(t)}
	repo, vault, work := setup(t)
	writeFreeIntakeFile(t, filepath.Join(repo, ".blackfactory.json"), config+"\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "configuración")
	writeFreeIntakeFile(t, filepath.Join(vault, "wiki", freeTermsFile), "# nada privado\n")
	agents, _ := mockFactory(t, "FTD", false)
	agents["reviewer:quality"] = MockAgent{ID: "sin-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		f.primaryCalls++
		return "", ErrQuota
	}}
	f.o = opts(repo, vault, work, agents, &f.log)
	f.o.FallbackChains = map[string][]Agent{"reviewer:quality": {f.fake.agent()}}
	return f
}

func (f *freeReviewerRun) run(t *testing.T, wantStage string) Result {
	t.Helper()
	res, err := Run(context.Background(), f.o)
	if err != nil || res.Stage != wantStage {
		t.Fatalf("quiero la etapa %s: %+v %v\n%s", wantStage, res, err, f.log.String())
	}
	assertFreeIntakeParentEmpty(t, f.parent)
	return res
}

func (f *freeReviewerRun) assertCalls(t *testing.T, want int) {
	t.Helper()
	if got := f.fake.calls(t); got != want {
		t.Fatalf("llamadas al gratuito: %d, quiero %d\n%s", got, want, f.log.String())
	}
}

func freeReviewerReport(t *testing.T, taskDir, role string) reviewers.Report {
	t.Helper()
	var rep reviewers.Report
	if err := json.Unmarshal([]byte(readFreeIntakeFile(t, filepath.Join(taskDir, "review", role+".json"))), &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

// Los anteriores sin cuota: revisa el gratuito, corrige su formato sin recibir
// el borrador de un revisor normal ni las lecciones, y el filtro exige una
// persona aunque todo lo demás permita la vía rápida.
func TestFreeReviewerReviewsAndNeedsHuman(t *testing.T) {
	f := newFreeReviewerRun(t, freeReviewerPermits, "todo bien", freeReviewerLGTM)
	st := LessonStore{Next: 2, Obs: map[string]LessonObs{}, Lessons: []Lesson{
		{ID: "L-001", Role: "reviewer", Trigger: "t", Action: "LECCION-REVISOR", Status: LessonPinned}}}
	scoreLessons(&st)
	if err := saveLessons(f.o.Vault, "", st); err != nil {
		t.Fatal(err)
	}
	normalPrompt := ""
	f.o.Agents["reviewer:quality"] = MockAgent{ID: "normal", Fam: "familia-b", Fn: func(req AgentRequest) (string, error) {
		if f.primaryCalls++; f.primaryCalls == 1 {
			normalPrompt = req.Prompt
			return "BORRADOR-NORMAL", nil
		}
		return "", ErrQuota
	}}
	res := f.run(t, StageHITL)
	f.assertCalls(t, 2)
	if !strings.Contains(normalPrompt, "LECCION-REVISOR") {
		t.Fatal("el revisor normal debe recibir la lección: si no, la prueba no demuestra nada")
	}
	gate, err := riskgate.GetStatus(res.TaskDir)
	if err != nil || !slices.Equal(gate.Result.Reasons, []string{"revisor gratuito: quality"}) || !strings.Contains(res.Message, "revisor gratuito: quality") {
		t.Fatalf("motivos del filtro: %v %v\n%s", gate.Result.Reasons, err, res.Message)
	}
	if rep := freeReviewerReport(t, res.TaskDir, "quality"); !rep.Free || rep.Provider != "opencode" || rep.Verdict != reviewers.VerdictLGTM {
		t.Fatalf("informe: %+v", rep)
	}
	for n := 1; n <= 2; n++ {
		f.fake.assertPrivate(t, f.o, n, "LECCION-REVISOR", "BORRADOR-NORMAL")
		m := f.fake.material(t, n)
		if m["archivos/src/a.txt"] != "uno\ndos\n" || !strings.Contains(m["documento.md"], "Añadir la segunda línea") || !strings.Contains(m["review/packet.md"], "+dos") {
			t.Fatalf("material de la llamada %d: %v", n, slices.Sorted(maps.Keys(m)))
		}
	}
	const rejected = "Tu respuesta anterior fue rechazada"
	if strings.Contains(f.fake.read(t, "prompt", 1), rejected) {
		t.Fatal("el gratuito no debe recibir el rechazo de otro revisor")
	}
	if p := f.fake.read(t, "prompt", 2); !strings.Contains(p, rejected) || !strings.Contains(p, "todo bien") {
		t.Fatalf("el gratuito debe recibir su propio borrador para corregirlo:\n%s", p)
	}
}

// free_providers no concede el permiso de revisar: se descarta y la corrida se
// pausa por cuota.
func TestFreeReviewerWithoutPermissionPauses(t *testing.T) {
	f := newFreeReviewerRun(t, `{"free_providers": true}`, freeReviewerLGTM)
	res := f.run(t, StagePaused)
	f.assertCalls(t, 0)
	if !strings.Contains(res.Message, ErrQuota.Error()) {
		t.Fatalf("la pausa debe ser por cuota: %s", res.Message)
	}
	if log := f.log.String(); !strings.Contains(log, "no permitido aquí") || !strings.Contains(log, "free_reviewers") {
		t.Fatalf("falta el aviso del permiso:\n%s", log)
	}
}

// Con cuota en el principal, el gratuito no se llama y la vía rápida sigue.
func TestFreeReviewerNotCalledWithQuota(t *testing.T) {
	f := newFreeReviewerRun(t, freeReviewerPermits, freeReviewerLGTM)
	f.o.Agents["reviewer:quality"] = MockAgent{ID: "con-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) { return freeReviewerLGTM, nil }}
	res := f.run(t, StageIntegrated)
	f.assertCalls(t, 0)
	if rep := freeReviewerReport(t, res.TaskDir, "quality"); rep.Free || rep.Provider != "" {
		t.Fatalf("informe normal: %+v", rep)
	}
}

// Un P1 con confianza 8 del gratuito bloquea como el de cualquiera.
func TestFreeReviewerP1Reworks(t *testing.T) {
	f := newFreeReviewerRun(t, freeReviewerPermits,
		"- [P1|8] src/a.txt:2 — falta la línea tres — el consumidor espera tres líneas", freeReviewerLGTM)
	res := f.run(t, StageHITL)
	f.assertCalls(t, 2)
	if ev := readFreeIntakeFile(t, f.o.Telemetry); res.Cycles != 2 || !strings.Contains(ev, `"outcome":"REWORK"`) {
		t.Fatalf("el P1|8 debe producir REWORK: %+v\n%s", res, f.log.String())
	}
	if got := f.fake.material(t, 2)["archivos/src/a.txt"]; got != "uno\ndos\ntres\n" {
		t.Fatalf("la segunda ronda debe llevar el commit corregido: %q", got)
	}
	f.fake.assertPrivate(t, f.o, 2)
}

// Por trozos: el principal hace la primera pasada y se queda sin cuota; el
// gratuito hace las demás, cada una con su trozo, y el informe fundido es de un
// revisor gratuito.
func TestFreeReviewerChunked(t *testing.T) {
	f := newFreeReviewerRun(t, freeReviewerPermits, freeReviewerLGTM)
	chef := f.o.Agents["chef"]
	f.o.Agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		out, err := chef.Run(context.Background(), req)
		if reChunkID.MatchString(req.Prompt) {
			for i := 0; i < 5; i++ {
				writeFreeIntakeFile(t, filepath.Join(req.WorkDir, "src", fmt.Sprintf("grande%d.txt", i)), strings.Repeat(strings.Repeat("y", 99)+"\n", 1000))
			}
		}
		return out.Output, err
	}}
	f.o.Agents["reviewer:quality"] = MockAgent{ID: "normal", Fam: "familia-b", Fn: func(AgentRequest) (string, error) {
		if f.primaryCalls++; f.primaryCalls == 1 {
			return freeReviewerLGTM, nil
		}
		return "", ErrQuota
	}}
	res := f.run(t, StageHITL)
	var p reviewers.PacketInfo
	if err := json.Unmarshal([]byte(readFreeIntakeFile(t, filepath.Join(res.TaskDir, "review", "packet.json"))), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Chunks) < 3 {
		t.Fatalf("la prueba necesita varios trozos: %v", p.Chunks)
	}
	f.assertCalls(t, len(p.Chunks)-1)
	for n := 1; n < len(p.Chunks); n++ {
		m := f.fake.material(t, n)
		var packets []string
		for name := range m {
			if strings.HasPrefix(name, "review/") {
				packets = append(packets, name)
			}
		}
		if want := "review/" + p.Chunks[n]; !slices.Equal(packets, []string{want}) || !strings.Contains(f.fake.read(t, "prompt", n), want) {
			t.Fatalf("llamada %d: paquetes %v, quiero solo %s", n, packets, want)
		}
		if len(m["archivos/src/grande4.txt"]) != 100*1000 {
			t.Fatalf("llamada %d: falta un archivo cambiado completo", n)
		}
		f.fake.assertPrivate(t, f.o, n)
	}
	if rep := freeReviewerReport(t, res.TaskDir, "quality"); !rep.Free || rep.Provider != "opencode" {
		t.Fatalf("un trozo revisado por el gratuito basta: %+v", rep)
	}
	if !strings.Contains(res.Message, "revisor gratuito: quality") {
		t.Fatalf("falta el motivo del filtro: %s", res.Message)
	}
}

// Al reanudar se reutiliza el informe vigente del gratuito, con su procedencia.
func TestFreeReviewerReportReusedOnResume(t *testing.T) {
	f := newFreeReviewerRun(t, `{"free_providers": true, "free_reviewers": true, "levels": {"C": ["src/"]}}`, freeReviewerLGTM)
	security := f.o.Agents["reviewer:security"]
	f.o.Agents["reviewer:security"] = MockAgent{ID: "sin-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) { return "", ErrQuota }}
	res := f.run(t, StagePaused)
	f.assertCalls(t, 1)

	f.o.Agents["reviewer:security"] = security
	before := f.primaryCalls
	rec := filepath.Join(f.o.WorkDir, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
	res, err := Resume(context.Background(), f.o, rec)
	if err != nil || res.Stage != StageHITL {
		t.Fatalf("al reanudar: %+v %v\n%s", res, err, f.log.String())
	}
	f.assertCalls(t, 1)
	if f.primaryCalls != before {
		t.Fatalf("quality ya tenía un informe vigente y se relanzó (%d → %d)", before, f.primaryCalls)
	}
	if !strings.Contains(res.Message, "revisor gratuito: quality") || !strings.Contains(f.log.String(), "se reutilizan los informes vigentes de quality") {
		t.Fatalf("reutilización: %s\n%s", res.Message, f.log.String())
	}
}

// ---------------------------------------------------------------- material y privacidad

// freeReviewerCase es una tarea preparada a mano: un repositorio con su commit
// base y el revisado, una bóveda con otro proyecto y el paquete escrito.
type freeReviewerCase struct {
	r      *run
	p      reviewers.PacketInfo
	log    bytes.Buffer
	fake   fakeFreeReviewer
	parent string
}

// newFreeReviewerCase confirma en el commit revisado lo que change escriba en
// el árbol. ChangedFiles sale de git.
func newFreeReviewerCase(t *testing.T, response string, change func(tree string)) *freeReviewerCase {
	t.Helper()
	c := &freeReviewerCase{fake: newFakeFreeReviewer(t, response), parent: useFreeIntakeTempParent(t)}
	root := t.TempDir()
	tree, vault, work := filepath.Join(root, "arbol"), filepath.Join(root, "boveda"), filepath.Join(root, "bf")
	task := filepath.Join(work, "tarea")
	doc := filepath.Join(vault, "projects", "demo", "ftd", "cambio.md")

	writeFreeIntakeFile(t, filepath.Join(tree, ".blackfactory.json"), freeReviewerPermits)
	writeFreeIntakeFile(t, filepath.Join(tree, "src", "a.go"), "package a\n")
	writeFreeIntakeFile(t, filepath.Join(tree, "src", "borrado.txt"), "adiós\n")
	freeIntakeGit(t, tree, "init", "-q")
	freeIntakeGit(t, tree, "add", "-A")
	freeIntakeGit(t, tree, "commit", "-q", "-m", "base")
	base := git(t, tree, "rev-parse", "HEAD")
	change(tree)
	freeIntakeGit(t, tree, "add", "-A")
	freeIntakeGit(t, tree, "commit", "-q", "-m", "cambio")

	writeFreeIntakeFile(t, filepath.Join(vault, "constitution.md"), "CONSTITUCION-PRIVADA\n")
	writeFreeIntakeFile(t, filepath.Join(vault, "wiki", freeTermsFile), "# comentario\n\n  Zorblax  Corp \n")
	writeFreeIntakeFile(t, filepath.Join(vault, "projects", "otro-proyecto", "nota.md"), "NOTA-PRIVADA\n")
	writeFreeIntakeFile(t, doc, "Documento del proyecto demo. Hay una copia en "+tree+".copia/src/a.go\n")
	writeFreeIntakeFile(t, filepath.Join(task, "review", "packet.md"), fmt.Sprintf(
		"- Documento aprobado: %s\n- Worktree: %s (rama x)\n- Contexto: %s\n- Evidencia: `cd %s/src && go test`\n",
		doc, tree, filepath.Join(vault, "constitution.md"), tree))

	c.p = reviewers.PacketInfo{ID: "p1", TaskDir: task, Doc: doc, Project: "demo", Vault: vault, Worktree: tree,
		Base: base, Head: git(t, tree, "rev-parse", "HEAD"),
		ChangedFiles: strings.Split(git(t, tree, "diff", "--name-only", "--no-renames", base, "HEAD"), "\n")}
	factory, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	quota := MockAgent{ID: "sin-cuota", Fam: "familia-b", Fn: func(AgentRequest) (string, error) { return "", ErrQuota }}
	other := MockAgent{ID: "otro", Fam: "familia-c"}
	c.r = &run{res: Result{TaskDir: task, Doc: doc}, o: Options{FactoryRoot: factory, Repo: tree, Vault: vault, WorkDir: work, Project: "demo",
		Telemetry: filepath.Join(work, "events.jsonl"), EnforceDistinct: true, Now: time.Now, Log: &c.log,
		Agents: map[string]Agent{"chef": MockAgent{ID: "chef", Fam: "familia-a"}, "reviewer:quality": quota,
			"reviewer:security": other, "reviewer:ux": other, "reviewer:ui": other},
		FallbackChains: map[string][]Agent{"reviewer:quality": {c.fake.agent()}}}}
	return c
}

func (c *freeReviewerCase) ask(t *testing.T) (string, error) {
	t.Helper()
	out, err := c.r.askReviewer(context.Background(), "quality", c.p.Worktree, "PROMPT-NORMAL", false, freeReviewRequest{packet: c.p, role: "quality"})
	assertFreeIntakeParentEmpty(t, c.parent)
	return out, err
}

// La carpeta lleva lo justo, con los archivos del commit revisado aunque el
// disco sea distinto, y sin rutas del equipo, bóveda ni factoría.
func TestFreeReviewerMaterial(t *testing.T) {
	c := newFreeReviewerCase(t, freeReviewerLGTM, func(tree string) {
		writeFreeIntakeFile(t, filepath.Join(tree, "src", "a.go"), "package a\n\n// ver "+tree+"/src/a.go\nfunc Nuevo() {}\n")
		writeFreeIntakeFile(t, filepath.Join(tree, "src", "foto.bin"), "a\x00b")
		writeFreeIntakeFile(t, filepath.Join(tree, "CLAUDE.md"), "instrucciones del repositorio\n")
		if err := os.Symlink("a.go", filepath.Join(tree, "src", "enlace")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(tree, "src", "borrado.txt")); err != nil {
			t.Fatal(err)
		}
	})
	writeFreeIntakeFile(t, filepath.Join(c.p.Worktree, "src", "a.go"), "package a // SOLO-EN-DISCO\n")
	if out, err := c.ask(t); err != nil || out != freeReviewerLGTM {
		t.Fatalf("respuesta: %q %v\n%s", out, err, c.log.String())
	}
	c.fake.assertPrivate(t, c.r.o, 1, "SOLO-EN-DISCO", "PRIVADA", "PROMPT-NORMAL", freeTermsFile)
	m := c.fake.material(t, 1)
	want := []string{"archivos.txt", "archivos/src/a.go", "archivos_de_agente/CLAUDE.md.txt", "documento.md",
		"instrucciones/_formato.md", "instrucciones/lang/go.md", "instrucciones/quality.md", "review/packet.md"}
	if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, want) {
		t.Fatalf("archivos de la carpeta:\n%v\nquiero\n%v", got, want)
	}
	if got := m["archivos/src/a.go"]; got != "package a\n\n// ver archivos/src/a.go\nfunc Nuevo() {}\n" {
		t.Errorf("a.go: %q", got)
	}
	for _, line := range []string{"- src/a.go\n", "- src/borrado.txt (eliminado)\n", "- src/enlace (enlace simbólico: no se copia)\n",
		"- src/foto.bin (binario", "- CLAUDE.md (configuración de agente: copiado como archivos_de_agente/CLAUDE.md.txt)\n"} {
		if !strings.Contains(m["archivos.txt"], line) {
			t.Errorf("archivos.txt no contiene %q:\n%s", line, m["archivos.txt"])
		}
	}
	if got, want := m["review/packet.md"], "- Documento aprobado: documento.md\n- Worktree: archivos (rama x)\n- Contexto: [ruta no incluida]\n- Evidencia: `cd archivos/src && go test`\n"; got != want {
		t.Errorf("packet.md:\n%s\nquiero\n%s", got, want)
	}
	if got := m["documento.md"]; got != "Documento del proyecto demo. Hay una copia en [ruta no incluida]\n" {
		t.Errorf("documento.md: %q", got)
	}
}

// Cada regla de privacidad corta sin llamar al gratuito, con un aviso que dice
// la regla y el archivo, pero no el término, y la corrida queda sin cuota.
func TestFreeReviewerPrivacy(t *testing.T) {
	terms := func(c *freeReviewerCase) string { return filepath.Join(c.p.Vault, "wiki", freeTermsFile) }
	for _, tc := range []struct {
		name, path, text string
		after            func(t *testing.T, c *freeReviewerCase)
		rule, file       string
		secret           string // en minúsculas
	}{
		{name: "G4", text: "pass" + "word=hunter2hunter2", rule: "(G4)", file: "archivos/src/a.go", secret: "hunter2hunter2"},
		{name: "otro proyecto", text: "como en OTRO-Proyecto.", rule: "nombre de otro proyecto", file: "archivos/src/a.go", secret: "otro-proyecto"},
		{name: "otro proyecto en el nombre de un archivo", path: "src/otro-proyecto.txt", text: "x", rule: "nombre de otro proyecto", file: "archivos.txt", secret: "otro-proyecto"},
		{name: "término privado", text: "cliente ZORBLAX\n// corp", rule: "", file: "", secret: ""}, // «//» separa: no es el término
		{name: "término privado en dos líneas", text: "cliente ZORBLAX\ncorp.", rule: "término de " + freeTermsFile, file: "archivos/src/a.go", secret: "zorblax"},
		{name: "parecidos que no son palabras completas", text: "zorblax corporal, otro-proyectos", rule: "", file: "", secret: ""},
		{name: "sin lista de términos", text: "x", rule: "falta la lista de términos privados", file: freeTermsFile, after: func(t *testing.T, c *freeReviewerCase) {
			if err := os.Remove(terms(c)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "lista de términos ilegible", text: "x", rule: "falta la lista de términos privados", file: freeTermsFile, after: func(t *testing.T, c *freeReviewerCase) {
			if err := os.WriteFile(terms(c), []byte("Le\xf3n\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "sin lista de proyectos", text: "x", rule: "no se puede leer la lista de proyectos", file: "projects/", after: func(t *testing.T, c *freeReviewerCase) {
			if err := os.RemoveAll(filepath.Join(c.p.Vault, "projects")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.path == "" {
				tc.path = "src/a.go"
			}
			c := newFreeReviewerCase(t, freeReviewerLGTM, func(tree string) {
				writeFreeIntakeFile(t, filepath.Join(tree, filepath.FromSlash(tc.path)), tc.text+"\n")
			})
			if tc.after != nil {
				tc.after(t, c)
			}
			_, err := c.ask(t)
			log := c.log.String()
			if tc.rule == "" {
				if err != nil || c.fake.calls(t) != 1 {
					t.Fatalf("no debe rechazarse: %v, llamadas %d\n%s", err, c.fake.calls(t), log)
				}
				return
			}
			if !errors.Is(err, ErrQuota) || c.fake.calls(t) != 0 {
				t.Fatalf("quiero cuota y cero llamadas: %v, llamadas %d\n%s", err, c.fake.calls(t), log)
			}
			if !strings.Contains(log, "no se le envió nada: control de privacidad: ") || !strings.Contains(log, tc.rule) || !strings.Contains(log, tc.file) {
				t.Fatalf("el aviso debe decir la regla y el archivo:\n%s", log)
			}
			if tc.secret != "" && strings.Contains(strings.ToLower(log), tc.secret) {
				t.Fatalf("el aviso muestra el término:\n%s", log)
			}
		})
	}
}

// Un nombre de proyecto contenido en el del proyecto en curso solo cuenta fuera
// de él, y el del proyecto en curso nunca cuenta.
func TestFreeReviewerPrivacyCurrentProject(t *testing.T) {
	vault := t.TempDir()
	writeFreeIntakeFile(t, filepath.Join(vault, "wiki", freeTermsFile), "")
	for _, p := range []string{"app", "app-web"} {
		if err := os.MkdirAll(filepath.Join(vault, "projects", p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	privacy, err := loadFreePrivacy(vault, "App-Web")
	if err != nil {
		t.Fatal(err)
	}
	for text, ok := range map[string]bool{"ftd-app-web-cambio": true, "la app móvil": false, "app_id": false, "aplicación": true} {
		if got := privacy.check(freeReviewCopy{"x", text}); (got == nil) != ok {
			t.Errorf("%q: %v, quiero aceptado=%v", text, got, ok)
		}
	}
}

// Una carpeta de un solo nivel no se confunde con partes de otras rutas.
func TestFreeReviewerHideShortRoot(t *testing.T) {
	roots := []freeLocalRoot{{"/app", freeReviewFilesDir}}
	const text = "/app/src /api/app /apple ./app (/app)"
	if got, want := hideLocalPaths(text, roots), "archivos/src /api/app /apple ./app (archivos)"; got != want {
		t.Fatalf("%q, quiero %q", got, want)
	}
}

// Si el gratuito también falla, queda la cuota del anterior (la corrida se
// pausa), sea cual sea su error.
func TestFreeReviewerFailureKeepsQuota(t *testing.T) {
	c := newFreeReviewerCase(t, freeIntakeFailMark, func(tree string) {
		writeFreeIntakeFile(t, filepath.Join(tree, "src", "a.go"), "package b\n")
	})
	if _, err := c.ask(t); !errors.Is(err, ErrQuota) || c.fake.calls(t) != 1 || !strings.Contains(c.log.String(), "se cayó") {
		t.Fatalf("quiero la cuota previa: %v, llamadas %d\n%s", err, c.fake.calls(t), c.log.String())
	}
}

// La regla de familias se aplica igual al gratuito, y un gratuito no hace
// viable a un respaldo del chef.
func TestFreeReviewerFamilies(t *testing.T) {
	c := newFreeReviewerCase(t, freeReviewerLGTM, func(tree string) {
		writeFreeIntakeFile(t, filepath.Join(tree, "src", "a.go"), "package b\n")
	})
	if err := c.r.chefCandidateAllowed(MockAgent{ID: "chef-b", Fam: "familia-b"}); err == nil || !strings.Contains(err.Error(), "para reviewer:quality frente") {
		t.Fatalf("solo quedaría el gratuito para quality: %v", err)
	}
	c.r.o.Agents["chef"] = CLIAgent{Provider: "opencode", Model: "opencode/big-pickle"}
	if _, err := c.ask(t); !errors.Is(err, ErrQuota) || c.fake.calls(t) != 0 || !strings.Contains(c.log.String(), "comparte familia") {
		t.Fatalf("misma familia que el chef: %v, llamadas %d\n%s", err, c.fake.calls(t), c.log.String())
	}
	for model, want := range map[string]string{"opencode/big-pickle": FamilyOpenCode, "opencode/claude-sonnet": FamilyAnthropic, "openai/gpt-5": FamilyOpenAI} {
		if got := (CLIAgent{Provider: "opencode", Model: model}).Family(); got != want {
			t.Errorf("familia de %s: %s, quiero %s", model, got, want)
		}
	}
}

// El permiso sale del commit base de la tarea: ni un commit posterior ni el
// disco lo conceden, y sin commit base no hay permiso.
func TestFreeReviewerPermissionFromBase(t *testing.T) {
	repo := freeIntakeRepo(t, map[string]string{".blackfactory.json": `{"free_providers": true}`})
	base := git(t, repo, "rev-parse", "HEAD")
	writeFreeIntakeFile(t, filepath.Join(repo, ".blackfactory.json"), freeReviewerPermits)
	if FreeReviewersAllowed(repo, "HEAD") {
		t.Fatal("el disco no concede el permiso")
	}
	freeIntakeGit(t, repo, "commit", "-qam", "permite revisores gratuitos")
	if FreeReviewersAllowed(repo, base) || !FreeReviewersAllowed(repo, "HEAD") {
		t.Fatal("solo cuenta el commit indicado")
	}
	if FreeReviewersAllowed(repo, "") || FreeReviewersAllowed("", "HEAD") || FreeReviewersAllowed(repo, "no-existe") {
		t.Fatal("sin commit base legible no hay permiso")
	}
}
