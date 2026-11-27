package ring

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// RESPLIT inválido: Git no se toca (antes se revertía antes de validar).
func TestResplitInvalidDoesNotRevert(t *testing.T) {
	r := newRig(mk("A"), v(Resplit))
	r.prep.subs = []Chunk{{ID: "A1", Spec: "s", Acceptance: []string{"x"}, VerifyCommands: []string{"v"}}}
	if _, err := r.exec(3); !errors.Is(err, ErrInvalidChunk) {
		t.Fatalf("esperaba ErrInvalidChunk, got %v", err)
	}
	if r.ws.reverts != 0 {
		t.Fatalf("una división inválida no debe revertir Git (reverts=%d)", r.ws.reverts)
	}
}

// Cierre: el último GO_NEXT guarda DONE y un único FIN junto con la decisión.
func TestLastGoNextClosesOnceWithNextBase(t *testing.T) {
	r := newRig(mk("A", "B"), v(GoNext), v(GoNext))
	r.ws.head = "h1"
	st, err := r.exec(3)
	if err != nil || st.Status != "DONE" || st.NextBase != "h1" {
		t.Fatalf("estado: %+v %v", st, err)
	}
	fins := 0
	for _, ev := range st.Events {
		if ev.Kind == "FIN" {
			fins++
		}
	}
	if fins != 1 || markDone(r.eng, st) {
		t.Fatalf("un solo FIN y markDone idempotente (fins=%d)", fins)
	}
	// Estado de una versión anterior: decisión guardada sin cierre.
	st.Status, st.Events = "RUNNING", nil
	if !markDone(r.eng, st) || st.Status != "DONE" || len(st.Events) != 1 {
		t.Fatalf("debe cerrarse al reanudar: %+v", st)
	}
}

func TestRetryLogKeepsRevertMode(t *testing.T) {
	retry := v(RetryChunk)
	retry.Revert = true
	r := newRig(mk("A"), retry, v(GoNext))
	st, err := r.exec(3)
	if err != nil {
		t.Fatal(err)
	}
	if !logHas(st, "RETRY_CHUNK (con reversión)") {
		t.Fatalf("el log debe distinguir la modalidad:\n%s", strings.Join(st.LogLines(), "\n"))
	}
}

func TestBaseRefErrorsPropagate(t *testing.T) {
	dir := t.TempDir()
	// .ring es un archivo: no se puede guardar base_ref.
	os.WriteFile(filepath.Join(dir, ".ring"), []byte("x"), 0o644)
	if err := saveBaseRef(dir, "abc"); err == nil {
		t.Fatal("un error al guardar base_ref debe propagarse")
	}
	// next_base del estado tiene prioridad sobre el archivo.
	if ref, err := loadBaseRef(context.Background(), t.TempDir(), &State{NextBase: "nb"}, &fakeWS{head: "h"}); err != nil || ref != "nb" {
		t.Fatalf("%q %v", ref, err)
	}
	// Un base_ref ilegible (directorio) es un error, no ausencia.
	d2 := t.TempDir()
	os.MkdirAll(filepath.Join(d2, ".ring", "base_ref"), 0o755)
	if _, err := loadBaseRef(context.Background(), d2, &State{}, &fakeWS{head: "h"}); err == nil {
		t.Fatal("un base_ref ilegible no debe tratarse como ausente")
	}
}

func TestRunnerBoundsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comando POSIX")
	}
	ev, err := ShellRunner{MaxOutput: 100}.Run(context.Background(), "i=0; while [ $i -lt 20000 ]; do echo línea-$i; i=$((i+1)); done")
	if err != nil || ev.ExitCode != 0 || !ev.Truncated {
		t.Fatalf("%+v %v", ev, err)
	}
	if len(ev.Output) > 140 || !strings.HasPrefix(ev.Output, "línea-0") || !strings.HasSuffix(strings.TrimSpace(ev.Output), "línea-19999") {
		t.Fatalf("debe conservar principio y final acotados: %q", ev.Output)
	}
	ev, _ = ShellRunner{MaxOutput: 100}.Run(context.Background(), "echo corto")
	if ev.Truncated || strings.TrimSpace(ev.Output) != "corto" {
		t.Fatalf("salida corta intacta: %+v", ev)
	}
}

func TestSanitizedEnvDropsSecrets(t *testing.T) {
	env := SanitizedEnv([]string{"PATH=/bin", "HOME=/h", "GOCACHE=/c", "DUMMY_SECRET_TOKEN=xyz", "AWS_ACCESS_KEY_ID=a",
		"SONAR_TOKEN=s", "GOAUTH=x", "NPM_CONFIG__AUTH=y", "RANDOM_VAR=r", "SSH_AUTH_SOCK=/s", "MY_TOOL_HOME=/t", "GENGIS_ENV_ALLOW=my_tool_home"})
	got := strings.Join(env, " ")
	for _, want := range []string{"PATH=/bin", "HOME=/h", "GOCACHE=/c", "MY_TOOL_HOME=/t"} {
		if !strings.Contains(got, want) {
			t.Fatalf("falta %s en %q", want, got)
		}
	}
	for _, bad := range []string{"xyz", "AWS_", "SONAR_TOKEN", "GOAUTH", "NPM_CONFIG__AUTH", "RANDOM_VAR", "SSH_AUTH_SOCK"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%s no debe llegar a los comandos: %q", bad, got)
		}
	}
}

func TestRunnerDoesNotLeakParentSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comando POSIX")
	}
	t.Setenv("DUMMY_SECRET_TOKEN", "xyz")
	ev, err := ShellRunner{}.Run(context.Background(), "env")
	if err != nil || strings.Contains(ev.Output, "xyz") || !strings.Contains(ev.Output, "PATH=") {
		t.Fatalf("el secreto del entorno padre no debe ser visible: %v\n%s", err, ev.Output)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRedCheckRequiresTestsToFailWithoutTheChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q")
	gitT(t, repo, "config", "user.email", "t@t")
	gitT(t, repo, "config", "user.name", "t")
	gitT(t, repo, "config", "commit.gpgsign", "false")
	os.MkdirAll(filepath.Join(repo, "src"), 0o755)
	os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("viejo\n"), 0o644)
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-qm", "base")
	base := gitT(t, repo, "rev-parse", "HEAD")
	// Entrega: cambia el código y añade un test que lo comprueba.
	os.WriteFile(filepath.Join(repo, "src", "a.txt"), []byte("nuevo\n"), 0o644)
	os.MkdirAll(filepath.Join(repo, "tests"), 0o755)
	os.WriteFile(filepath.Join(repo, "tests", "check.sh"), []byte("grep -q nuevo src/a.txt\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "tests", "trivial.sh"), []byte("true\n"), 0o644)
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-qm", "entrega")
	commit := gitT(t, repo, "rev-parse", "HEAD")

	ws := GitWorkspace{Dir: repo}
	evs, err := ws.RedCheck(context.Background(), base, commit, []string{"sh tests/check.sh", "sh tests/trivial.sh"})
	if err != nil || len(evs) != 2 {
		t.Fatalf("%+v %v", evs, err)
	}
	if evs[0].ExitCode == 0 {
		t.Fatal("un test real debe fallar sin la entrega (rojo)")
	}
	if evs[1].ExitCode != 0 {
		t.Fatal("un test trivial pasa también sin la entrega")
	}
	// El QA lo marca: la comprobación trivial no demuestra el cambio.
	c := Chunk{ID: "01", RedChecks: []string{"sh tests/check.sh", "sh tests/trivial.sh"}}
	c.VerifyCommands = []string{"sh tests/check.sh", "sh tests/trivial.sh"}
	att := Attempt{Evidence: []Evidence{{Command: "v", ExitCode: 0}}, RedEvidence: evs, PrepPassed: true}
	e := &Engine{Store: &MemStore{}, Now: time.Now}
	st := &State{Chunks: []Chunk{c}}
	if err := e.applyQAResult(st, &st.Chunks[0], &att); err != nil {
		t.Fatal(err)
	}
	if att.QAPassed || !strings.Contains(att.QANotes, "RED_CHECK_DID_NOT_FAIL: `sh tests/trivial.sh`") {
		t.Fatalf("QA: %+v", att)
	}
	if out := gitT(t, repo, "worktree", "list"); strings.Contains(out, "gengis-red-") {
		t.Fatalf("el worktree temporal debe eliminarse:\n%s", out)
	}
}

func TestChunkParsesRedCheckField(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "chunks"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.md"), []byte("# Tarea: T\n\n## Alcance\n\n- **Puede modificar:** `src/`\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chunks", "01_a.md"), []byte("# Chunk 01: A\n\n- *Descripción:* a\n- *Criterio de aceptación:* b\n- *Verificación:* `sh tests/check.sh`\n- *Comprobación roja:* `sh tests/check.sh`\n- *Prueba de que puede fallar:* sin el cambio falla\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chunks", "02_b.md"), []byte("# Chunk 02: B\n\n- *Descripción:* a\n- *Criterio de aceptación:* b\n- *Verificación:* `true`\n- *Comprobación roja:* ninguna — solo documentación\n- *Prueba de que puede fallar:* x\n"), 0o644)
	_, _, chunks, _, err := ParseTaskFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(chunks[0].RedChecks, "|") != "sh tests/check.sh" || chunks[1].RedSkip == "" || len(chunks[1].RedChecks) != 0 {
		t.Fatalf("%+v / %+v", chunks[0], chunks[1])
	}
}

func TestRedCheckValidityRules(t *testing.T) {
	e := &Engine{Store: &MemStore{}, Now: time.Now}
	qa := func(c Chunk, red ...Evidence) Attempt {
		att := Attempt{Evidence: []Evidence{{Command: "v", ExitCode: 0}}, RedEvidence: red, PrepPassed: true}
		st := &State{Chunks: []Chunk{c}}
		e.applyQAResult(st, &st.Chunks[0], &att)
		return att
	}
	c := Chunk{ID: "01", VerifyCommands: []string{"npm test"}, RedChecks: []string{"npm test"}}
	if a := qa(c, Evidence{Command: "npm test", ExitCode: 127}); a.QAPassed || !strings.Contains(a.QANotes, "RED_CHECK_INVALID") {
		t.Fatalf("«comando no encontrado» no es un rojo válido: %+v", a)
	}
	if a := qa(c, Evidence{Command: "npm test", ExitCode: 1}); !a.QAPassed {
		t.Fatalf("un fallo de test es un rojo válido: %+v", a)
	}
	c2 := Chunk{ID: "02", VerifyCommands: []string{"npm test"}, RedChecks: []string{"false"}}
	if a := qa(c2, Evidence{Command: "false", ExitCode: 1}); a.QAPassed || !strings.Contains(a.QANotes, "RED_CHECK_NOT_IN_VERIFY") {
		t.Fatalf("el rojo debe ser un comando de verificación: %+v", a)
	}
	// Marcadores sin completar y «ninguna» sin motivo: chunk inválido.
	for _, bad := range []Chunk{
		{ID: "03", Spec: "s", Acceptance: []string{"a"}, FailureProof: "f", VerifyCommands: []string{"go test"}, RedChecks: []string{"<COMANDO_ROJO>"}},
		{ID: "04", Spec: "s", Acceptance: []string{"a"}, FailureProof: "f", VerifyCommands: []string{"go test"}, RedSkip: "ninguna"},
	} {
		if err := validateChunks([]Chunk{bad}, nil); !errors.Is(err, ErrInvalidChunk) {
			t.Fatalf("%s debía ser inválido: %v", bad.ID, err)
		}
	}
}

func TestResplitInheritsRedCheck(t *testing.T) {
	chunks := mk("A")
	chunks[0].RedChecks = []string{"verify A"}
	r := newRig(chunks, v(Resplit))
	r.prep.subs = mk("A1")
	r.aud.script = append(r.aud.script, v(Abort))
	st, _ := r.exec(3)
	for _, c := range st.Chunks {
		if c.ID == "A1" && strings.Join(c.RedChecks, ",") != "verify A" {
			t.Fatalf("el subchunk debe heredar la comprobación roja: %+v", c)
		}
	}
}

func TestEnvAllowlistReviewFixes(t *testing.T) {
	env := strings.Join(SanitizedEnv([]string{"GOOGLE_API=x", "GORELEASER_KEY=y", "GOPATH=/g", "HTTPS_PROXY=http://proxy:3128",
		"https_proxy=http://p", "PIP_INDEX_URL=https://u:secreto@pypi/simple", "PYENV_VERSION=3.12", "DEPLOY_KEY=z", "SSL_CERT_FILE=/c"}), " ")
	for _, want := range []string{"GOPATH=/g", "HTTPS_PROXY=", "https_proxy=", "PYENV_VERSION=3.12", "SSL_CERT_FILE=/c"} {
		if !strings.Contains(env, want) {
			t.Fatalf("falta %s: %q", want, env)
		}
	}
	for _, bad := range []string{"GOOGLE_API", "GORELEASER_KEY", "secreto", "DEPLOY_KEY"} {
		if strings.Contains(env, bad) {
			t.Fatalf("%s no debe pasar: %q", bad, env)
		}
	}
}

func TestTargetRepoIgnoresPlaceholderAndNonPaths(t *testing.T) {
	cases := map[string]string{
		"- **Repositorio destino:** `<RUTA_REPO>` (en `Modo QA` usa el workspace)": "",
		"- **Repositorio destino:** `Modo QA`":                                     "",
		"- **Repositorio destino:** `/tmp/app` (en `Modo QA` no aplica)":           filepath.FromSlash("/tmp/app"),
		"- **Repositorio destino:** `C:\\repos\\app`":                              filepath.FromSlash(`C:\repos\app`),
	}
	for line, want := range cases {
		if got := extractTargetRepo([]string{line}); got != want {
			t.Fatalf("%q → %q, esperado %q", line, got, want)
		}
	}
}
