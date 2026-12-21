package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"blackfactory/approver"
	"blackfactory/builder/buildtest"
	"blackfactory/pkg/bfcore"
	"blackfactory/reviewers"
)

func testEnv(tty bool, in string) (env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return env{in: strings.NewReader(in), out: &out, errOut: &errOut, now: func() time.Time { return time.Unix(0, 0) }, isTTY: tty}, &out, &errOut
}

func TestCheckSoftNotesAndApprove(t *testing.T) {
	t.Parallel()
	b := buildtest.Built(t, buildtest.Options{
		Files:  map[string]string{"src/x.go": "package x\n", "src/x_test.go": "package x\nvar run = exec.Command\n"},
		Covers: []string{"src/"},
	})
	p, err := reviewers.Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "lgtm.md")
	if err := os.WriteFile(report, []byte("[✅ LGTM]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, report, buildtest.Now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, buildtest.Now); err != nil {
		t.Fatal(err)
	}
	e, out, errOut := testEnv(true, "aprobar\n")
	if code := run([]string{"check", b.TaskDir}, e); code != exitOK {
		t.Fatalf("gate check: %d, %s%s", code, out, errOut)
	}
	if len(p.SoftReasons) != 1 || !strings.Contains(out.String(), "Notas del filtro (no bloquean)\n  - "+p.SoftReasons[0]) {
		t.Fatalf("faltan las notas del paquete %v: %s", p.SoftReasons, out)
	}
	if code := run([]string{"check", b.TaskDir, "--hitl", "revisión solicitada"}, e); code != exitPending {
		t.Fatalf("gate check --hitl: %d, %s", code, errOut)
	}
	if code := run([]string{"approve", b.TaskDir, "--by", "Ana"}, e); code != exitOK {
		t.Fatalf("gate approve: %d, %s", code, errOut)
	}
}

func pendingHITL(t *testing.T) string {
	t.Helper()
	b := buildtest.Built(t, buildtest.Options{
		Files:  map[string]string{"src/x.go": "package x\n"},
		Covers: []string{"src/"},
	})
	p, err := reviewers.Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeT(t, dir, "lgtm.md", "[✅ LGTM]\n")
	for _, role := range p.Required {
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, filepath.Join(dir, "lgtm.md"), buildtest.Now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, buildtest.Now); err != nil {
		t.Fatal(err)
	}
	e, _, errOut := testEnv(false, "")
	if code := run([]string{"check", b.TaskDir, "--hitl", "revisión solicitada"}, e); code != exitPending {
		t.Fatalf("gate check: %d, %s", code, errOut)
	}
	return b.TaskDir
}

func TestBFExecutableName(t *testing.T) {
	for _, tc := range []struct{ goos, want string }{
		{"windows", "bf.exe"},
		{"linux", "bf"},
		{"darwin", "bf"},
	} {
		if got := bfExecutableName(tc.goos); got != tc.want {
			t.Errorf("bfExecutableName(%q) = %q, quiero %q", tc.goos, got, tc.want)
		}
	}
}

func fakeGateAndBF(t *testing.T, root string, executableBF bool) (gate, bf string) {
	t.Helper()
	writeT(t, root, "6_Filtro_de_Riesgo/gate", "")
	gate = filepath.Join(root, "6_Filtro_de_Riesgo", "gate")
	name := bfExecutableName(runtime.GOOS)
	bf = filepath.Join(root, "Orchestrator", name)
	if !executableBF && runtime.GOOS == "windows" {
		// En Windows chmod no quita el permiso de ejecución. LookPath rechaza un directorio.
		if err := os.MkdirAll(bf, 0o755); err != nil {
			t.Fatal(err)
		}
		return gate, bf
	}
	writeT(t, root, "Orchestrator/"+name, "")
	if executableBF {
		if err := os.Chmod(bf, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return gate, bf
}

func TestApproveResume(t *testing.T) {
	t.Parallel()
	for _, want := range []int{0, 3} {
		t.Run(strconv.Itoa(want), func(t *testing.T) {
			task := pendingHITL(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			gate, bf := fakeGateAndBF(t, root, true)
			link := filepath.Join(root, "gate")
			if err := os.Symlink(gate, link); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(root, "runs", "WI con espacios.json")
			writeT(t, root, "runs/WI con espacios.json", `{"task_dir":`+strconv.Quote(task+"/.")+`,"stage":"hitl"}`)
			writeT(t, task, "gate/run_record", record+"\n")
			e, out, errOut := testEnv(true, "aprobar\n")
			e.executable = func() (string, error) { return link, nil }
			calls := 0
			e.resume = func(binary, path string) int {
				calls++
				if binary != bf || path != record {
					t.Errorf("resume(%q, %q), quiero (%q, %q)", binary, path, bf, record)
				}
				if _, err := os.Stat(filepath.Join(task, "gate", "approval.json")); err != nil {
					t.Fatalf("falta aprobación antes de reanudar: %v", err)
				}
				if !strings.Contains(out.String(), "Escribe «aprobar»") || !strings.HasSuffix(out.String(), "reanudando: "+bf+" resume "+record+"\n") {
					t.Errorf("salida antes de reanudar: %s", out)
				}
				return want
			}
			code := run([]string{"approve", task, "--by", "Ana", "--resume"}, e)
			if code != want || calls != 1 {
				t.Fatalf("código %d, llamadas %d: %s%s", code, calls, out, errOut)
			}
			before, _, asked := strings.Cut(out.String(), "Escribe «aprobar»")
			if !asked || !strings.Contains(before, "\nDespués se reanudará: bf resume "+record+"\n") {
				t.Fatalf("falta el comando de reanudación antes de la pregunta: %s", out)
			}
		})
	}
}

func TestApproveResumeRejectsInvalidInput(t *testing.T) {
	task := pendingHITL(t)
	root := t.TempDir()
	t.Chdir(root)
	valid := `{"task_dir":` + strconv.Quote(task) + `,"stage":"hitl"}`
	runs := filepath.Join(root, "runs")
	record := filepath.Join(runs, "run.json")
	relative, err := filepath.Rel(root, record)
	if err != nil {
		t.Fatal(err)
	}
	writeT(t, runs, "run.json", valid)
	writeT(t, runs, "run.txt", valid)
	writeT(t, runs, "bad.json", "{")
	writeT(t, runs, "other.json", `{"task_dir":`+strconv.Quote(root)+`,"stage":"hitl"}`)
	writeT(t, root, "run.json", valid)
	writeT(t, runs, "ready.json", `{"task_dir":`+strconv.Quote(task)+`,"stage":"ready"}`)
	writeT(t, runs, "missing-stage.json", `{"task_dir":`+strconv.Quote(task)+`}`)
	noResume := func(string, string) int {
		t.Error("no debe reanudar")
		return 0
	}
	for _, tc := range []struct{ name, path string }{
		{"sin run_record", ""},
		{"ruta relativa", relative},
		{"extensión incorrecta", filepath.Join(runs, "run.txt")},
		{"no existe", filepath.Join(runs, "missing.json")},
		{"JSON inválido", filepath.Join(runs, "bad.json")},
		{"otra tarea", filepath.Join(runs, "other.json")},
		{"fuera de runs", filepath.Join(root, "run.json")},
		{"stage distinto de hitl", filepath.Join(runs, "ready.json")},
		{"sin stage", filepath.Join(runs, "missing-stage.json")},
		{"bf sin permiso de ejecución", record},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.path != "" {
				writeT(t, task, "gate/run_record", tc.path+"\n")
			}
			gate, _ := fakeGateAndBF(t, t.TempDir(), tc.path != record)
			e, out, errOut := testEnv(true, "aprobar\n")
			e.executable = func() (string, error) { return gate, nil }
			e.resume = noResume
			code := run([]string{"approve", task, "--by", "Ana", "--resume"}, e)
			if code != exitError || !strings.Contains(errOut.String(), "bf resume "+tc.path) ||
				strings.Contains(out.String(), "Escribe «aprobar»") || e.in.(*strings.Reader).Len() != len("aprobar\n") {
				t.Fatalf("validación previa: %d, %s%s", code, out, errOut)
			}
			if _, err := os.Stat(filepath.Join(task, "gate", "approval.json")); !os.IsNotExist(err) {
				t.Fatalf("no debe haber aprobación: %v", err)
			}
		})
	}
	gate, _ := fakeGateAndBF(t, root, true)
	writeT(t, task, "gate/run_record", record+"\n")
	for _, tc := range []struct{ by, input, want string }{
		{"Ana", "no\n", "cancelado"},
		{"…", "aprobar\n", "firma de ejemplo"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			e, out, errOut := testEnv(true, tc.input)
			e.executable = func() (string, error) { return gate, nil }
			e.resume = noResume
			code := run([]string{"approve", task, "--by", tc.by, "--resume"}, e)
			if code != exitError || !strings.Contains(out.String(), "Escribe «aprobar»") || !strings.Contains(errOut.String(), tc.want) {
				t.Fatalf("confirmación: %d, %s%s", code, out, errOut)
			}
			if _, err := os.Stat(filepath.Join(task, "gate", "approval.json")); !os.IsNotExist(err) {
				t.Fatalf("no debe haber aprobación: %v", err)
			}
		})
	}
}

func TestApproveResumeWithoutTTY(t *testing.T) {
	e, out, errOut := testEnv(false, "aprobar\n")
	code := run([]string{"approve", t.TempDir(), "--by", "Ana", "--resume"}, e)
	if code != exitError || out.Len() != 0 || e.in.(*strings.Reader).Len() != len("aprobar\n") ||
		errOut.String() != "error: gate approve requiere una terminal interactiva: la aprobación la hace una persona, nunca un agente\n" {
		t.Fatalf("sin terminal: %d, %s%s", code, out, errOut)
	}
}

func TestUsageAndGuards(t *testing.T) {
	e, _, _ := testEnv(true, "")
	if c := run(nil, e); c != exitUsage {
		t.Fatalf("sin argumentos: %d", c)
	}
	if c := run([]string{"approve", t.TempDir()}, e); c != exitUsage {
		t.Fatalf("approve sin --by: %d", c)
	}
	e, _, errOut := testEnv(false, "aprobar\n")
	if c := run([]string{"approve", t.TempDir(), "--by", "Ana"}, e); c != exitError || !strings.Contains(errOut.String(), "terminal") {
		t.Fatalf("approve sin terminal debe fallar: %d %s", c, errOut.String())
	}
	e, _, errOut = testEnv(true, "")
	if c := run([]string{"check", t.TempDir(), "--hitl", "x"}, e); c != exitError || !strings.Contains(errOut.String(), "5_Cycle_Approver") {
		t.Fatalf("check sin decisión: %d %s", c, errOut.String())
	}
	if c := run([]string{"integrate", t.TempDir()}, e); c != exitUsage {
		t.Fatalf("integrate sin --target: %d", c)
	}
	if c := run([]string{"status", t.TempDir()}, e); c != exitError {
		t.Fatalf("status sin comprobación: %d", c)
	}
}

// benchLongSubject supera los 50 caracteres: la tabla y el JSON lo recortan.
const benchLongSubject = "Primera entrega con un asunto muy largo que supera los cincuenta caracteres"

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeT(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// benchRepo crea en t.TempDir() una bóveda de 0_Brain y un repositorio con
// cuatro commits: tres con trailer Work-Item (uno ordinario, que es la raíz;
// uno con exec en producción; uno que solo toca un _test.go con dedup) y, entre
// ellos, uno sin trailer con exec en producción, que no debe aparecer.
func benchRepo(t *testing.T) (repo, vault string) {
	t.Helper()
	base := t.TempDir()
	vault = filepath.Join(base, "vault")
	_, file, _, _ := runtime.Caller(0)
	schemas := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "0_Brain", "schemas")
	if err := bfcore.InitVault(vault, schemas); err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(base, "app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "init", "-q")
	gitT(t, repo, "config", "user.email", "t@t")
	gitT(t, repo, "config", "user.name", "t")
	gitT(t, repo, "config", "commit.gpgsign", "false")
	commit := func(subject, wi string, files map[string]string) {
		t.Helper()
		for rel, content := range files {
			writeT(t, repo, rel, content)
		}
		gitT(t, repo, "add", "-A")
		args := []string{"commit", "-q", "-m", subject}
		if wi != "" {
			args = append(args, "-m", "Work-Item: "+wi)
		}
		gitT(t, repo, args...)
	}
	commit(benchLongSubject, "WI-20261212-001", map[string]string{
		"README.md": "app\n",
		"src/a.go":  "package a\n\nfunc A() int { return 1 }\n",
	})
	commit("Commit manual sin trailer", "", map[string]string{
		"src/manual.go": "package a\n\nimport \"os/exec\"\n\nvar manual = exec.CommandContext\n",
	})
	commit("Ejecutar comandos en produccion", "WI-20261212-002", map[string]string{
		"src/run.go": "package a\n\nimport \"os/exec\"\n\nvar run = exec.CommandContext\n",
	})
	commit("Prueba de deduplicacion", "WI-20261212-003", map[string]string{
		"src/x_test.go": "package a\n\nfunc dedup(ids []string) []string { return ids }\n",
	})
	return repo, vault
}

func TestBenchTable(t *testing.T) {
	repo, vault := benchRepo(t)
	e, out, errOut := testEnv(false, "")
	if code := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app"}, e); code != exitOK {
		t.Fatalf("gate bench: %d, %s%s", code, out, errOut)
	}
	text := out.String()
	if strings.Contains(text, "Commit manual sin trailer") {
		t.Fatalf("aparece el commit sin trailer Work-Item:\n%s", text)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "COMMIT") {
		t.Fatalf("quiero cabecera, tres filas y total:\n%s", text)
	}
	// Del más reciente al más antiguo: dedup en prueba, exec, ordinario.
	want := []struct{ wi, route, reasons, notes string }{
		{"WI-20261212-003", "FAST_TRACK", "0", "1"},
		{"WI-20261212-002", "HITL", "", "0"},
		{"WI-20261212-001", "FAST_TRACK", "0", "0"},
	}
	for i, w := range want {
		f := strings.Fields(lines[i+1])
		if len(f) < 7 || f[1] != w.wi {
			t.Fatalf("fila %d: quiero %s: %q", i+1, w.wi, lines[i+1])
		}
		n := len(f)
		if f[n-4] != "B" || f[n-3] != w.route || f[n-1] != w.notes {
			t.Errorf("fila %s: nivel %s, ruta %s, notas %s; quiero B, %s, %s", w.wi, f[n-4], f[n-3], f[n-1], w.route, w.notes)
		}
		if w.reasons != "" && f[n-2] != w.reasons {
			t.Errorf("fila %s: %s motivos duros; quiero %s", w.wi, f[n-2], w.reasons)
		}
		if w.route == "HITL" && f[n-2] == "0" {
			t.Errorf("fila %s: HITL sin motivos duros", w.wi)
		}
	}
	if !strings.Contains(lines[3], string([]rune(benchLongSubject)[:50])) {
		t.Errorf("el asunto no sale recortado a 50 caracteres: %q", lines[3])
	}
	if strings.Contains(text, benchLongSubject) {
		t.Errorf("el asunto largo sale sin recortar: %q", lines[3])
	}
	if got, wantTotal := lines[4], "Total por ruta (3 commits): FAST_TRACK 2 · HITL 1 · BLOQUEADO 0"; got != wantTotal {
		t.Errorf("total: %q; quiero %q", got, wantTotal)
	}
}

func TestBenchJSONAndMax(t *testing.T) {
	repo, vault := benchRepo(t)
	e, out, errOut := testEnv(false, "")
	if code := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app", "--json"}, e); code != exitOK {
		t.Fatalf("gate bench --json: %d, %s%s", code, out, errOut)
	}
	raw := out.Bytes()
	if !json.Valid(raw) {
		t.Fatalf("--json no produce JSON válido:\n%s", raw)
	}
	var objs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &objs); err != nil {
		t.Fatal(err)
	}
	if len(objs) != 3 {
		t.Fatalf("quiero 3 objetos: %d\n%s", len(objs), raw)
	}
	for _, o := range objs {
		for _, k := range []string{"commit", "work_item", "subject", "level", "route", "num_reasons", "num_notes", "reasons", "notes"} {
			if _, ok := o[k]; !ok {
				t.Errorf("falta el campo %q en %s", k, raw)
			}
		}
	}
	var rows []benchRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	type exp struct {
		wi, route, reason, note string
		reasons, notes          int
	}
	want := []exp{
		{wi: "WI-20261212-003", route: "FAST_TRACK", note: "idempotencia o deduplicación", notes: 1},
		{wi: "WI-20261212-002", route: "HITL", reason: "ejecución de comandos", reasons: -1},
		{wi: "WI-20261212-001", route: "FAST_TRACK"},
	}
	for i, w := range want {
		r := rows[i]
		if r.WorkItem != w.wi || r.Route != w.route || r.Level != "B" || r.Commit == "" || r.Subject == "" {
			t.Errorf("fila %d: %+v; quiero %s %s nivel B", i, r, w.wi, w.route)
		}
		if r.NumReasons != len(r.Reasons) || r.NumNotes != len(r.Notes) {
			t.Errorf("%s: contadores %d/%d no cuadran con %q/%q", r.WorkItem, r.NumReasons, r.NumNotes, r.Reasons, r.Notes)
		}
		if w.reasons >= 0 && r.NumReasons != w.reasons {
			t.Errorf("%s: %d motivos duros; quiero %d (%q)", r.WorkItem, r.NumReasons, w.reasons, r.Reasons)
		}
		if w.reasons < 0 && r.NumReasons == 0 {
			t.Errorf("%s: HITL sin motivos duros", r.WorkItem)
		}
		if r.NumNotes != w.notes {
			t.Errorf("%s: %d notas; quiero %d (%q)", r.WorkItem, r.NumNotes, w.notes, r.Notes)
		}
		if w.reason != "" && !strings.Contains(strings.Join(r.Reasons, "\n"), w.reason) {
			t.Errorf("%s: ningún motivo contiene %q: %q", r.WorkItem, w.reason, r.Reasons)
		}
		if w.note != "" && !strings.Contains(strings.Join(r.Notes, "\n"), w.note) {
			t.Errorf("%s: ninguna nota contiene %q: %q", r.WorkItem, w.note, r.Notes)
		}
	}
	if got := rows[2].Subject; got != string([]rune(benchLongSubject)[:50]) {
		t.Errorf("asunto no recortado a 50 caracteres: %q", got)
	}

	e, out, errOut = testEnv(false, "")
	if code := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app", "--max", "2", "--json"}, e); code != exitOK {
		t.Fatalf("gate bench --max 2: %d, %s%s", code, out, errOut)
	}
	rows = nil
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].WorkItem != "WI-20261212-003" || rows[1].WorkItem != "WI-20261212-002" {
		t.Fatalf("--max 2 debe listar los dos más recientes: %+v", rows)
	}
	e, out, errOut = testEnv(false, "")
	if code := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app", "--max", "2"}, e); code != exitOK {
		t.Fatalf("gate bench --max 2 (tabla): %d, %s%s", code, out, errOut)
	}
	if !strings.Contains(out.String(), "Total por ruta (2 commits): FAST_TRACK 1 · HITL 1 · BLOQUEADO 0") {
		t.Errorf("--max 2 (tabla):\n%s", out)
	}
}

// benchZones es un catálogo de zonas de riesgo con una zona del proyecto «app»
// (src/a.go) y otra del proyecto «otro» (src/x_test.go).
const benchZones = "---\nid: rz\ntitle: \"Zonas\"\ntype: risk_zones\nproject: black-factory\nstatus: active\ntags: []\ncovers_paths: []\nverified_head: \"\"\nupdated_at: \"2026-12-12\"\n---\n" +
	"# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n" +
	"| ID | Proyecto | Rutas cubiertas (`covers_paths`) | Nivel | Compuerta obligatoria | Evidencia `G5` |\n" +
	"| :--- | :--- | :--- | :--- | :--- | :--- |\n" +
	"| `RZ-APP` | `app` | `src/a.go` | `ALTO` | revisión | `src/a.go:1` |\n" +
	"| `RZ-OTRO` | `otro` | `src/x_test.go` | `ALTO` | revisión | `src/x_test.go:1` |\n"

// commitT hace un commit con todo lo pendiente y los mensajes dados (uno por -m).
func commitT(t *testing.T, repo string, files map[string]string, msgs ...string) {
	t.Helper()
	for rel, content := range files {
		writeT(t, repo, rel, content)
	}
	gitT(t, repo, "add", "-A")
	args := []string{"commit", "-q"}
	for _, m := range msgs {
		args = append(args, "-m", m)
	}
	gitT(t, repo, args...)
}

func benchJSON(t *testing.T, args ...string) (int, []benchRow, string) {
	t.Helper()
	e, out, errOut := testEnv(false, "")
	code := run(append([]string{"bench", "--json"}, args...), e)
	var rows []benchRow
	if code == exitOK {
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatalf("JSON no válido: %v\n%s", err, out)
		}
	}
	return code, rows, errOut.String()
}

func rowByWI(t *testing.T, rows []benchRow, wi string) benchRow {
	t.Helper()
	for _, r := range rows {
		if r.WorkItem == wi {
			return r
		}
	}
	t.Fatalf("falta la fila %s en %+v", wi, rows)
	return benchRow{}
}

func hasFragment(list []string, frag string) bool {
	return strings.Contains(strings.Join(list, "\n"), frag)
}

func TestBenchInvalidParentRegistry(t *testing.T) {
	repo, vault := benchRepo(t)
	const registry = "BCSX/reglas.json"
	commitT(t, repo, map[string]string{registry: `{"version":1}`}, "Registro incompleto")
	commitT(t, repo, map[string]string{registry: `{"version":1,"reglas":[]}`},
		"Reparar registro", "Work-Item: WI-20261212-004")

	code, rows, errOut := benchJSON(t, "--repo", repo, "--vault", vault, "--project", "app")
	if code != exitOK || len(rows) != 4 {
		t.Fatalf("bench: %d, %d filas, %s", code, len(rows), errOut)
	}
	r := rowByWI(t, rows, "WI-20261212-004")
	if r.Route != "HITL" || r.NumReasons != 1 || len(r.Reasons) != 1 ||
		!strings.HasPrefix(r.Reasons[0], "registro BCSX inválido en el padre: ") ||
		!strings.Contains(r.Reasons[0], "BCSX/reglas.json: falta la lista de reglas") {
		t.Errorf("fila con registro inválido en el padre: %+v", r)
	}
	if next := rowByWI(t, rows, "WI-20261212-003"); next.Route != "FAST_TRACK" || next.NumReasons != 0 || next.NumNotes != 1 {
		t.Errorf("el banco debe continuar con la evaluación normal: %+v", next)
	}
}

func TestBenchInvalidParentRegistryKeepsLevelDBlocked(t *testing.T) {
	repo, vault := benchRepo(t)
	commitT(t, repo, map[string]string{
		".blackfactory.json": `{"levels":{"D":["src/reservado.go"]}}`,
		"BCSX/reglas.json":   `{"version":1}`,
	}, "Configurar nivel D con registro incompleto")
	commitT(t, repo, map[string]string{"src/reservado.go": "package a\n"},
		"Cambiar archivo reservado", "Work-Item: WI-20261212-004")

	code, rows, errOut := benchJSON(t, "--repo", repo, "--vault", vault, "--project", "app")
	if code != exitOK || len(rows) != 4 {
		t.Fatalf("bench: %d, %d filas, %s", code, len(rows), errOut)
	}
	r := rowByWI(t, rows, "WI-20261212-004")
	if r.Level != "D" || r.Route != "BLOQUEADO" || r.NumReasons != 2 || len(r.Reasons) != 2 ||
		r.Reasons[0] != "nivel D (solo commit manual del autor): src/reservado.go" ||
		!strings.HasPrefix(r.Reasons[1], "registro BCSX inválido en el padre: ") {
		t.Errorf("se deben conservar el bloqueo de nivel D y el diagnóstico BCSX: %+v", r)
	}
	if next := rowByWI(t, rows, "WI-20261212-003"); next.Route != "FAST_TRACK" {
		t.Errorf("el banco debe continuar con la evaluación normal: %+v", next)
	}
}

// TestBenchLevelsZonesAndConfigRef comprueba que gate bench aplica los niveles
// de .blackfactory.json leídos en --config-ref (HEAD por defecto) y las zonas
// de la bóveda del proyecto indicado, y que los errores de configuración
// salen como error.
func TestBenchLevelsZonesAndConfigRef(t *testing.T) {
	repo, vault := benchRepo(t)
	sinConfig, err := gitOut(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// Commit sin trailer: no aparece en el informe, pero sus niveles se
	// aplican a todo el historial al leerse desde HEAD.
	commitT(t, repo, map[string]string{".blackfactory.json": `{"levels": {"C": ["src/run.go"]}}` + "\n"}, "Configurar niveles")
	writeT(t, vault, "wiki/risk_zones.md", benchZones)
	base := []string{"--repo", repo, "--vault", vault}

	// HEAD: src/run.go es nivel C; la zona RZ-APP (proyecto app) cubre src/a.go.
	code, rows, errOut := benchJSON(t, append(base, "--project", "app")...)
	if code != exitOK || len(rows) != 3 {
		t.Fatalf("bench con niveles y zonas: %d, %d filas, %s", code, len(rows), errOut)
	}
	r2 := rowByWI(t, rows, "WI-20261212-002")
	if r2.Level != "C" || r2.Route != "HITL" || !hasFragment(r2.Reasons, "nivel C (HITL fijo): src/run.go") {
		t.Errorf("WI-002 con levels.C de HEAD: %+v", r2)
	}
	r1 := rowByWI(t, rows, "WI-20261212-001")
	if r1.Level != "B" || r1.Route != "HITL" || !hasFragment(r1.Reasons, "zonas de riesgo de 0_Brain: RZ-APP") || hasFragment(r1.Reasons, "RZ-OTRO") {
		t.Errorf("WI-001 con la zona RZ-APP del proyecto app: %+v", r1)
	}
	if r3 := rowByWI(t, rows, "WI-20261212-003"); r3.Route != "FAST_TRACK" || r3.Level != "B" {
		t.Errorf("WI-003 no está en ninguna zona de app: %+v", r3)
	}

	// Las zonas son las del proyecto pedido: con «otro» solo cuenta RZ-OTRO.
	code, rows, errOut = benchJSON(t, append(base, "--project", "otro")...)
	if code != exitOK {
		t.Fatalf("bench --project otro: %d %s", code, errOut)
	}
	if r := rowByWI(t, rows, "WI-20261212-003"); r.Route != "HITL" || !hasFragment(r.Reasons, "zonas de riesgo de 0_Brain: RZ-OTRO") {
		t.Errorf("WI-003 con la zona RZ-OTRO del proyecto otro: %+v", r)
	}
	if r := rowByWI(t, rows, "WI-20261212-001"); r.Route != "FAST_TRACK" || hasFragment(r.Reasons, "RZ-APP") {
		t.Errorf("WI-001 no está en ninguna zona de otro: %+v", r)
	}

	// --config-ref anterior a .blackfactory.json: sin niveles, todo es B.
	code, rows, errOut = benchJSON(t, append(base, "--project", "app", "--config-ref", sinConfig)...)
	if code != exitOK {
		t.Fatalf("bench --config-ref %s: %d %s", sinConfig, code, errOut)
	}
	for _, r := range rows {
		if r.Level != "B" || hasFragment(r.Reasons, "nivel C") {
			t.Errorf("--config-ref sin .blackfactory.json: %+v", r)
		}
	}
	if r := rowByWI(t, rows, "WI-20261212-002"); r.Route != "HITL" {
		t.Errorf("WI-002 sigue siendo HITL por exec en producción: %+v", r)
	}

	// .blackfactory.json no válido en HEAD: error; con --config-ref HEAD~1
	// (la configuración válida) vuelve a funcionar.
	commitT(t, repo, map[string]string{".blackfactory.json": `{"levels": {"B": ["src/"]}}` + "\n"}, "Romper niveles")
	if code, _, errOut := benchJSON(t, append(base, "--project", "app")...); code != exitError || !strings.Contains(errOut, ".blackfactory.json") {
		t.Errorf(".blackfactory.json no válido en HEAD: %d %s", code, errOut)
	}
	code, rows, errOut = benchJSON(t, append(base, "--project", "app", "--config-ref", "HEAD~1")...)
	if code != exitOK {
		t.Fatalf("bench --config-ref HEAD~1: %d %s", code, errOut)
	}
	if r := rowByWI(t, rows, "WI-20261212-002"); r.Level != "C" {
		t.Errorf("--config-ref HEAD~1 debe leer levels.C: %+v", r)
	}

	// Ref inexistente: error, sin informe.
	if code, _, errOut := benchJSON(t, append(base, "--project", "app", "--config-ref", "no-existe")...); code != exitError || !strings.Contains(errOut, "no-existe") {
		t.Errorf("--config-ref inexistente: %d %s", code, errOut)
	}

	// Catálogo de zonas mal formado: error.
	writeT(t, vault, "wiki/risk_zones.md", "# sin tabla\n")
	if code, _, errOut := benchJSON(t, append(base, "--project", "app", "--config-ref", "HEAD~1")...); code != exitError {
		t.Errorf("risk_zones.md mal formado: %d %s", code, errOut)
	}
}

// TestBenchRejectsInjection comprueba que ni --config-ref ni el texto de los
// mensajes de commit llegan a git como opciones o inventan filas.
func TestBenchRejectsInjection(t *testing.T) {
	repo, vault := benchRepo(t)
	marker := filepath.Join(t.TempDir(), "inyectado")
	for _, ref := range []string{"--output=" + marker, "-p", " --all"} {
		e, out, errOut := testEnv(false, "")
		if c := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app", "--config-ref", ref}, e); c != exitUsage {
			t.Errorf("--config-ref %q: %d; quiero uso incorrecto. %s%s", ref, c, out, errOut)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("--config-ref escribió %s: %v", marker, err)
	}

	// Un commit sin trailer cuyo asunto imita los separadores de registro y
	// campo de git log no debe producir una fila falsa; un asunto con
	// caracteres de control sale limpio.
	fake := strings.Repeat("0", 40)
	commitT(t, repo, map[string]string{"docs/forja.md": "forja\n"},
		"Forja\x1e"+fake+"\x1fabc\x1fFalso\x1fWI-20261212-999\x1f")
	commitT(t, repo, map[string]string{"docs/ctl.md": "ctl\n"},
		"Asunto\x1fcon\x1b[31mcontrol\x1e", "Work-Item: WI-20261212-004")

	code, rows, errOut := benchJSON(t, "--repo", repo, "--vault", vault, "--project", "app")
	if code != exitOK {
		t.Fatalf("bench: %d %s", code, errOut)
	}
	if len(rows) != 4 {
		t.Fatalf("quiero 4 filas (tres de benchRepo y WI-004): %+v", rows)
	}
	for _, r := range rows {
		if r.WorkItem == "WI-20261212-999" || r.Commit == "abc" {
			t.Fatalf("fila falsificada desde el mensaje de un commit: %+v", r)
		}
		for _, s := range []string{r.Commit, r.WorkItem, r.Subject} {
			if strings.IndexFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f }) >= 0 {
				t.Errorf("caracter de control en %q (%+v)", s, r)
			}
		}
	}
	if r := rowByWI(t, rows, "WI-20261212-004"); r.Subject != "Asunto con [31mcontrol" {
		t.Errorf("asunto saneado: %q", r.Subject)
	}

	e, out, tableErr := testEnv(false, "")
	if c := run([]string{"bench", "--repo", repo, "--vault", vault, "--project", "app"}, e); c != exitOK {
		t.Fatalf("bench (tabla): %d %s", c, tableErr)
	}
	if lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n"); len(lines) != 6 {
		t.Errorf("quiero cabecera, cuatro filas y total:\n%s", out)
	}
}

func TestBenchUsage(t *testing.T) {
	repo, vault := benchRepo(t)
	for _, args := range [][]string{
		{"bench"},
		{"bench", "--vault", vault, "--project", "app"},
		{"bench", "--repo", repo, "--project", "app"},
		{"bench", "--repo", repo, "--vault", vault},
		{"bench", "--repo", repo, "--vault", vault, "--project", "app", "--max", "0"},
	} {
		e, _, _ := testEnv(false, "")
		if c := run(args, e); c != exitUsage {
			t.Errorf("%v: %d; quiero uso incorrecto (%d)", args, c, exitUsage)
		}
	}
	e, _, errOut := testEnv(false, "")
	if c := run([]string{"bench", "--repo", repo, "--vault", t.TempDir(), "--project", "app"}, e); c != exitError || !strings.Contains(errOut.String(), "risk_zones.md") {
		t.Errorf("bóveda sin wiki/risk_zones.md: %d %s", c, errOut)
	}
}

// Si el commit base declara approver_keys, gate approve firma con bf-llave
// (junto a gate) y la llave de --llave; sin el ayudante no aprueba.
func TestApproveSignsWithMacKey(t *testing.T) {
	t.Parallel()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	pub := base64.StdEncoding.EncodeToString(der)
	cfg, _ := json.Marshal(map[string]any{"approver_keys": []string{pub}})
	b := buildtest.Built(t, buildtest.Options{
		InitFiles: map[string]string{".blackfactory.json": string(cfg)},
		Files:     map[string]string{"src/x.go": "package x\n"},
		Covers:    []string{"src/"},
	})
	p, err := reviewers.Packet(b.TaskDir, b.Vault, buildtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeT(t, dir, "lgtm.md", "[✅ LGTM]\n")
	for _, role := range p.Required {
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, filepath.Join(dir, "lgtm.md"), buildtest.Now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, buildtest.Now); err != nil {
		t.Fatal(err)
	}
	e, out, errOut := testEnv(true, "aprobar\n")
	if code := run([]string{"check", b.TaskDir, "--hitl", "revisión solicitada"}, e); code != exitPending {
		t.Fatalf("gate check: %d, %s", code, errOut)
	}

	root := t.TempDir()
	gate, _ := fakeGateAndBF(t, root, true)
	var gotHelper, gotKey string
	e.executable = func() (string, error) { return gate, nil }
	e.sign = func(helper, keyFile string, msg []byte) (string, error) {
		gotHelper, gotKey = helper, keyFile
		if !strings.Contains(string(msg), `"formato":"bf-gate-approval-v1"`) {
			t.Errorf("mensaje sin formato: %s", msg)
		}
		h := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, priv, h[:])
		return base64.StdEncoding.EncodeToString(sig), err
	}
	if code := run([]string{"approve", b.TaskDir, "--by", "Black", "--llave", "/x/mi.llave"}, e); code != exitError || !strings.Contains(errOut.String(), "bf-llave") {
		t.Fatalf("sin el ayudante no se aprueba: %d, %s", code, errOut)
	}
	writeT(t, root, "6_Filtro_de_Riesgo/bf-llave", "")
	// Touch ID cancelado: no se aprueba.
	e.sign = func(string, string, []byte) (string, error) { return "", errors.New("firma cancelada") }
	if code := run([]string{"approve", b.TaskDir, "--by", "Black", "--llave", "/x/mi.llave"}, e); code != exitError {
		t.Fatalf("Touch ID cancelado debe fallar: %d", code)
	}
	if _, err := os.Stat(filepath.Join(b.TaskDir, "gate", "approval.json")); !os.IsNotExist(err) {
		t.Fatalf("Touch ID cancelado escribió approval.json: %v", err)
	}
	e.sign = func(helper, keyFile string, msg []byte) (string, error) {
		gotHelper, gotKey = helper, keyFile
		h := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, priv, h[:])
		return base64.StdEncoding.EncodeToString(sig), err
	}
	// Con llave no se pide «aprobar»: la entrada vacía basta y Touch ID confirma.
	e.in = strings.NewReader("")
	out.Reset()
	if code := run([]string{"approve", b.TaskDir, "--by", "Black", "--llave", "/x/mi.llave"}, e); code != exitOK {
		t.Fatalf("gate approve: %d, %s", code, errOut)
	}
	if strings.Contains(out.String(), "Escribe «aprobar»") {
		t.Fatalf("con llave no debe pedir «aprobar»:\n%s", out)
	}
	realGate, _ := filepath.EvalSymlinks(gate)
	if gotHelper != filepath.Join(filepath.Dir(realGate), "bf-llave") || gotKey != "/x/mi.llave" ||
		!strings.Contains(out.String(), "Touch ID") || !strings.Contains(out.String(), "firmado con la llave") {
		t.Fatalf("ayudante %q llave %q\n%s", gotHelper, gotKey, out)
	}
	if code := run([]string{"status", b.TaskDir}, e); code != exitOK {
		t.Fatalf("gate status: %d, %s", code, errOut)
	}
}
