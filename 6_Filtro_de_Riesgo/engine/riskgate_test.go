package riskgate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	approver "blackfactory/approver"
	builder "blackfactory/builder"
	"blackfactory/builder/buildtest"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

var now = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type opts struct {
	initFiles map[string]string // contenido del commit base
	files     map[string]string // los escribe el chunk de gengis
	covers    []string
	extra     map[string]string // commit manual posterior al anillo (p. ej. fuera de alcance)
	zones     string            // filas extra de risk_zones.md
	reports   map[string]string
	irisDir   string // captura que se copia a la tarea antes de la revisión
	// irisScreen copia irisDir a iris/<irisScreen> y escribe iris.json del HEAD
	irisScreen string
	remove     string // ruta que borra un commit manual posterior al anillo
	// provenance es la procedencia del informe de cada rol (vacía: revisor normal)
	provenance map[string]reviewers.Provenance
}

// pipeline construye una tarea real (3_Builder + gengis + evidencia), genera
// el paquete, entrega los informes y deja la decisión de 5_Cycle_Approver.
func pipeline(t *testing.T, o opts) (task, wt string) {
	t.Helper()
	b := buildtest.Built(t, buildtest.Options{InitFiles: o.initFiles, Files: o.files, Covers: o.covers})
	for p, c := range o.extra {
		os.MkdirAll(filepath.Dir(filepath.Join(b.Worktree, p)), 0o755)
		os.WriteFile(filepath.Join(b.Worktree, p), []byte(c), 0o644)
	}
	if o.remove != "" {
		if err := os.RemoveAll(filepath.Join(b.Worktree, o.remove)); err != nil {
			t.Fatal(err)
		}
	}
	if len(o.extra) > 0 || o.remove != "" {
		runGit(t, b.Worktree, "add", "-A")
		runGit(t, b.Worktree, "commit", "-qm", "extra")
		if rv, _, err := builder.Reverify(b.TaskDir, now); err != nil || !rv.Passed {
			t.Fatalf("reverify: %+v %v", rv, err)
		}
	}
	if o.zones != "" {
		rz := filepath.Join(b.Vault, "wiki", "risk_zones.md")
		raw, _ := os.ReadFile(rz)
		os.WriteFile(rz, []byte(strings.Replace(string(raw), "| `RZ-001`", strings.TrimRight(o.zones, "\n")+"\n| `RZ-001`", 1)), 0o644)
	}
	if o.irisDir != "" {
		dir := filepath.Join(b.TaskDir, "iris", o.irisScreen)
		if err := os.CopyFS(dir, os.DirFS(o.irisDir)); err != nil {
			t.Fatal(err)
		}
		if o.irisScreen != "" {
			head, err := gitC(b.Worktree, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			hashes, err := reviewers.IrisFileHashes(o.irisScreen, dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := reviewers.WriteIrisManifest(b.TaskDir, reviewers.IrisManifest{Commit: strings.TrimSpace(head), Screens: []reviewers.IrisManifestScreen{hashes}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err := reviewers.Packet(b.TaskDir, b.Vault, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		content, ok := o.reports[role]
		if !ok {
			content = "[✅ LGTM]"
		}
		f := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(f, []byte(content), 0o644)
		if _, err := reviewers.SubmitFrom(b.TaskDir, p.ID, role, f, o.provenance[role], now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, now); err != nil {
		t.Fatal(err)
	}
	return b.TaskDir, b.Worktree
}

// Un informe gratuito vigente exige una persona en cualquier nivel, aunque
// todo lo demás permita la vía rápida.
func TestFreeReviewerForcesHITL(t *testing.T) {
	t.Parallel()
	free := reviewers.Provenance{Provider: "opencode", Free: true}
	normal := reviewers.Provenance{Provider: "agy"}
	type prov = map[string]reviewers.Provenance
	for _, tc := range []struct {
		name, level string
		provenance  prov
		reason      string // motivo del revisor gratuito; vacío si no debe haberlo
	}{
		{"nivel A", reviewers.LevelA, prov{"quality": free}, "revisor gratuito: quality"},
		{"nivel B", reviewers.LevelB, prov{"quality": free}, "revisor gratuito: quality"},
		{"nivel C, los dos", reviewers.LevelC, prov{"security": free, "quality": free}, "revisor gratuito: security, quality"},
		{"nivel C, solo uno", reviewers.LevelC, prov{"security": free, "quality": normal}, "revisor gratuito: security"},
		{"proveedor normal", reviewers.LevelB, prov{"quality": normal}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := map[string]string{}
			if tc.level != reviewers.LevelB {
				base[".blackfactory.json"] = fmt.Sprintf(`{"levels":{"%s":["src/"]}}`, tc.level)
			}
			task, _ := pipeline(t, opts{initFiles: base, files: map[string]string{"src/x.go": "package x\n"},
				covers: []string{"src/"}, provenance: tc.provenance})
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if tc.level == reviewers.LevelC {
				want = append(want, "nivel C (HITL fijo): src/x.go")
			}
			if tc.reason != "" {
				want = append(want, tc.reason)
			}
			route := RouteFast
			if len(want) > 0 {
				route = RouteHITL
			}
			if r.Level != tc.level || r.Route != route || !slices.Equal(r.Reasons, want) || len(r.SoftNotes) != 0 {
				t.Fatalf("nivel %s, ruta %s, motivos %q, notas %q; esperado %s %q", r.Level, r.Route, r.Reasons, r.SoftNotes, route, want)
			}
			md, err := os.ReadFile(filepath.Join(task, "gate", "gate.md"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if strings.Contains(string(md), "revisor gratuito") {
					t.Fatalf("gate.md no debe hablar de un revisor gratuito:\n%s", md)
				}
				return
			}
			if !strings.Contains(string(md), "\n- "+tc.reason+"\n") {
				t.Fatalf("gate.md no muestra %q:\n%s", tc.reason, md)
			}
			if st, err := GetStatus(task); err != nil || st.Cleared {
				t.Fatalf("sin firma humana no se libera: %+v %v", st, err)
			}
			if _, err := Approve(task, "Ana", shown(t, task), now); err != nil {
				t.Fatal(err)
			}
			if st, err := GetStatus(task); err != nil || !st.Cleared {
				t.Fatalf("con la aprobación humana se libera: %+v %v", st, err)
			}
		})
	}
}

// Un informe anterior a la procedencia (sin provider ni free) es de un revisor
// normal: la vía rápida sigue igual.
func TestReportWithoutProvenanceUnchanged(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/x.go": "package x\n"}, covers: []string{"src/"}})
	path := filepath.Join(task, "review", "quality.json")
	var fields map[string]any
	if err := readJSON(path, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"provider", "free"} {
		if _, ok := fields[k]; ok {
			t.Fatalf("el informe antiguo no lleva %q: %v", k, fields)
		}
	}
	r, err := Check(task, nil, now)
	if err != nil || r.Route != RouteFast || len(r.Reasons) != 0 {
		t.Fatalf("informe antiguo: ruta %s, motivos %q, %v", r.Route, r.Reasons, err)
	}
	if st, err := GetStatus(task); err != nil || !st.Cleared {
		t.Fatalf("informe antiguo: %+v %v", st, err)
	}

	// Si el informe vigente pasa a ser gratuito, la comprobación anterior no vale.
	fields["provider"], fields["free"] = "opencode", true
	if err := writeJSON(path, fields); err != nil {
		t.Fatal(err)
	}
	if _, err := GetStatus(task); err == nil {
		t.Fatal("un informe gratuito posterior a gate check debe invalidar la vía rápida")
	}
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteHITL || !slices.Equal(r.Reasons, []string{"revisor gratuito: quality"}) {
		t.Fatalf("informe gratuito: ruta %s, motivos %q, %v", r.Route, r.Reasons, err)
	}
}

const testBCSXRegistry = `{"version":1,"reglas":[{"id":"BCSX-R01","nombre":"Rutas","enunciado":"Revisar rutas.",
	"origen":"AM7","archivos":["src/z.go","src/a.go"],"pruebas":["TestGateBCSXGuard"]}]}`

func TestGateBCSXGuard(t *testing.T) {
	t.Parallel()
	const path = "BCSX/reglas.json"
	const reason = "regla BCSX cambiada sin tocar el núcleo (BCSX/reglas.json): src/a.go, src/z.go"
	for _, tc := range []struct {
		name         string
		base, update bool
		route        string
	}{
		{"solo archivos de regla", true, false, RouteHITL},
		{"también el registro", true, true, RouteFast},
		{"sin registro en la base", false, false, RouteFast},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := map[string]string{"src/a.go": "package src\n"}
			if tc.base {
				base[path] = testBCSXRegistry
			}
			files := map[string]string{"src/a.go": "package src\nvar A = 1\n", "src/z.go": "package src\n"}
			covers := []string{"src/"}
			if tc.update {
				files[path] = strings.Replace(testBCSXRegistry, "Revisar rutas.", "Revisar ambas rutas.", 1)
				covers = append(covers, path)
			}
			task, _ := pipeline(t, opts{initFiles: base, files: files, covers: covers})
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != tc.route || containsStr(r.Reasons, reason) != (tc.route == RouteHITL) || len(r.SoftNotes) != 0 {
				t.Fatalf("ruta %s, motivos %q, notas %q", r.Route, r.Reasons, r.SoftNotes)
			}
		})
	}

	for _, level := range []string{reviewers.LevelA, reviewers.LevelB, reviewers.LevelC, reviewers.LevelD} {
		p := reviewers.PacketInfo{Level: level, BCSXGuard: []string{"src/a.go", "src/z.go"}}
		reasons, notes := contentRulesWithNotes(p)
		if !containsStr(reasons, reason) || len(notes) != 0 {
			t.Errorf("nivel %s: motivos %q, notas %q", level, reasons, notes)
		}
	}
}

func TestGateBastionPreexisting(t *testing.T) {
	t.Parallel()
	p := reviewers.PacketInfo{Level: reviewers.LevelB, BastionScanned: true, Bastion: []bfcore.BastionFinding{
		{Tool: "opengrep", Rule: "bastion.test", File: "a.go", Line: 4, Severity: "ERROR", Preexisting: true},
	}}
	const note = "BASTION (preexistente, error): opengrep bastion.test en a.go:4"
	route, reasons, notes := BenchRoute(p)
	if route != RouteFast || len(reasons) != 0 || len(notes) != 1 || notes[0] != note {
		t.Errorf("hallazgo previo: ruta %s, motivos %q, notas %q", route, reasons, notes)
	}

	// Grave tiene prioridad incluso si el secreto llega marcado como preexistente.
	p.Bastion = append(p.Bastion, bfcore.BastionFinding{
		Tool: "gitleaks", Rule: "aws", File: "app.env", Line: 3, Severity: "SECRET", Grave: true, Preexisting: true,
	})
	route, reasons, notes = BenchRoute(p)
	const reason = "BASTION, hallazgos graves de seguridad: gitleaks aws en app.env:3"
	if route != RouteHITL || !containsStr(reasons, reason) || len(notes) != 1 || notes[0] != note {
		t.Errorf("con secreto grave: ruta %s, motivos %q, notas %q", route, reasons, notes)
	}
}

// El paquete y el recálculo del gate deben comparar con el mismo BaseCommit.
func TestGateBastionEndToEndDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scripts POSIX")
	}
	bin := t.TempDir()
	tool := func(name, body string) {
		t.Helper()
		script := "#!/bin/sh\nset -eu\n" +
			"if [ \"$1\" = --version ]; then echo " + bfcore.BastionVersions[name] + "; exit 0; fi\n" + body
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tool("gitleaks", `src=$2
while [ "$1" != --report-path ]; do shift; done
if grep -q 'secreto' "$src/src/a.txt"; then
  echo '[{"RuleID":"test","File":"src/a.txt","StartLine":1}]' > "$2"
else
  echo '[]' > "$2"
fi
`)
	tool("opengrep", `for src; do :; done
if grep -q 'error' "$src/src/a.txt"; then
  echo '{"results":[{"check_id":"bastion.test","path":"src/a.txt","start":{"line":1},"extra":{"severity":"ERROR","message":"fallo"}}]}'
else
  echo '{"results":[]}'
fi
`)
	tool("trivy", `for src; do :; done
if grep -q 'alto' "$src/src/a.txt"; then
  echo '{"Results":[{"Target":"src/a.txt","Misconfigurations":[{"ID":"CFG-1","Severity":"HIGH"}]}]}'
else
  echo '{"Results":[]}'
fi
`)
	t.Setenv("BF_BASTION_BIN", bin)

	const highNote = "BASTION (preexistente, high): trivy CFG-1 en src/a.txt"
	const errorNote = "BASTION (preexistente, error): opengrep bastion.test en src/a.txt:1"
	for _, tc := range []struct {
		name, base, current, route, grave string
		notes                             []string
	}{
		{"solo previos", "alto error", "alto error", RouteFast, "", []string{highNote, errorNote}},
		{"error con espacios distintos", "error previo", "  error  \tprevio  ", RouteFast, "", []string{errorNote}},
		{"error nuevo", "alto", "alto error", RouteHITL, "opengrep bastion.test en src/a.txt:1", []string{highNote}},
		{"alto nuevo", "error", "error\nalto", RouteHITL, "trivy CFG-1 en src/a.txt", []string{errorNote}},
		{"error reescrito", "error viejo", "error nuevo", RouteHITL, "opengrep bastion.test en src/a.txt:1", nil},
		{"secreto previo", "secreto", "secreto", RouteHITL, "gitleaks test en src/a.txt:1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, _ := pipeline(t, opts{
				initFiles: map[string]string{".blackfactory.json": `{"bastion":true}`, "src/a.txt": tc.base + "\n"},
				files:     map[string]string{"src/a.txt": tc.current + "\ncambio\n", "src/b.txt": "nuevo\n"},
				covers:    []string{"src/"},
				// HEAD^ ya contiene los hallazgos nuevos de la tarea.
				extra: map[string]string{"src/b.txt": "otro cambio\n"},
			})
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != tc.route || len(r.SoftNotes) != len(tc.notes) {
				t.Fatalf("ruta %s, motivos %q, notas %q", r.Route, r.Reasons, r.SoftNotes)
			}
			for _, note := range tc.notes {
				if !containsStr(r.SoftNotes, note) {
					t.Errorf("falta %q en %q", note, r.SoftNotes)
				}
			}
			if tc.grave != "" && !containsStr(r.Reasons, "BASTION, hallazgos graves de seguridad: "+tc.grave) {
				t.Errorf("falta el motivo de HITL por %q en %q", tc.grave, r.Reasons)
			}
		})
	}
}

func TestSamePacketIncludesBCSXGuard(t *testing.T) {
	a := reviewers.PacketInfo{ChangedFiles: []string{"src/a.go"}}
	b := a
	b.BCSXGuard = []string{"src/a.go"}
	if samePacket(a, b) {
		t.Fatal("samePacket ignoró la guardia BCSX")
	}
}

func TestBCSXGateAndBenchWithCanonicalRegistry(t *testing.T) {
	t.Parallel()
	const registry = "BCSX/reglas.json"
	// Varias reglas comparten riskgate.go. Su ruta debe aparecer una sola
	// vez y el archivo ajeno al registro debe quedar fuera del motivo.
	const shared = "6_Filtro_de_Riesgo/engine/riskgate.go"
	const core = "pkg/bfcore/bcsx.go"
	const raw = `{"version":1,"reglas":[
		{"id":"BCSX-R01","nombre":"Filtro","enunciado":"Revisar el filtro.","origen":"test",
		 "archivos":["` + shared + `"],"pruebas":["TestFiltro"]},
		{"id":"BCSX-R02","nombre":"Rutas","enunciado":"Revisar las rutas.","origen":"test",
		 "archivos":["` + shared + `"],"pruebas":["TestRutas"]},
		{"id":"BCSX-R03","nombre":"Guardia","enunciado":"Revisar la guardia.","origen":"test",
		 "archivos":["` + core + `"],"pruebas":["TestGuardia"]}
	]}`
	task, wt := pipeline(t, opts{
		initFiles: map[string]string{registry: raw},
		files:     map[string]string{shared: "package riskgate\n", core: "package bfcore\n", "otro.go": "package otro\n"},
		covers:    []string{shared, core, "otro.go"},
	})
	result, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	const want = "regla BCSX cambiada sin tocar el núcleo (BCSX/reglas.json): " + shared + ", " + core
	if result.Route != RouteHITL || len(result.Reasons) != 1 || result.Reasons[0] != want {
		t.Fatalf("gate: ruta %s, motivos %q", result.Route, result.Reasons)
	}

	// Reconstruir el paquete del banco sin reutilizar la guardia de la revisión.
	files, err := gitFiles(wt, "diff", "--name-only", "-z", "HEAD^", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	diff, err := gitC(wt, "diff", "HEAD^", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	p := BenchPacket(reviewers.AssessDiff(diff, files, nil, nil), diff, files, nil)
	if err := ApplyBenchBCSXGuard(wt, "HEAD^", &p); err != nil {
		t.Fatal(err)
	}
	if route, reasons, _ := BenchRoute(p); route != result.Route || len(reasons) != 1 || reasons[0] != want {
		t.Fatalf("banco: ruta %s, motivos %q", route, reasons)
	}
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	src := []string{"src/"}
	cases := []struct {
		name   string
		o      opts
		route  string
		reason string
	}{
		{"código acotado", opts{files: map[string]string{"src/export.go": "package x\n"}, covers: src}, RouteFast, ""},
		{"nota P2 no bloquea", opts{files: map[string]string{"src/export.go": "package x\n"}, covers: src, reports: map[string]string{"quality": "- [P2] src/export.go:1 — pulir — mensaje"}}, RouteFast, ""},
		{"nivel 2 (auth)", opts{files: map[string]string{"src/auth/login.go": "package a\n"}, covers: src}, RouteHITL, "nivel de riesgo 2"},
		{"zona de riesgo", opts{files: map[string]string{"src/export/o.go": "package e\n"}, covers: src, zones: "| `RZ-9` | `app` | `src/export/` | `ALTO` | PR | x |\n"}, RouteHITL, "RZ-9"},
		{"cookie de sesión en ruta inocua", opts{files: map[string]string{"src/app.js": "res.cookie('sid', token)\n"}, covers: src}, RouteHITL, "sesión o cookie): src/app.js:1"},
		{"base de datos", opts{files: map[string]string{"src/db/query.go": "package db\n"}, covers: src}, RouteHITL, "G3"},
		{"fuera de alcance", opts{files: map[string]string{"src/a.go": "package a\n"}, covers: src, extra: map[string]string{"tools/b.go": "package b\n"}}, RouteHITL, "tools/b.go"},
		{"diff grande", opts{files: map[string]string{"src/big.go": strings.Repeat("// relleno de prueba\n", 6000)}, covers: src}, RouteHITL, "diff grande"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			task, _ := pipeline(t, c.o)
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != c.route || !strings.Contains(strings.Join(r.Reasons, " | "), c.reason) {
				t.Fatalf("ruta %s motivos %v; esperado %s con %q", r.Route, r.Reasons, c.route, c.reason)
			}
			st, err := GetStatus(task)
			if err != nil || st.Cleared != (c.route == RouteFast) {
				t.Fatalf("estado: %+v %v", st, err)
			}
		})
	}
}

func TestRoutesByLevel(t *testing.T) {
	t.Parallel()
	const prod, test = "src/x.go", "src/x_test.go"
	const plain = "package x\n"
	const dedup = plain + "func deduplicate() {}\n"
	const command = plain + "var run = exec.Command\n"
	const g4 = plain + `var dsn = "postgres://admin:` + `sample@db:5432/app"` + "\n"
	// buildtest ejecuta su comprobación roja con las pruebas ya presentes.
	// Incluye un archivo de código nuevo para que esa comprobación pueda fallar.
	withTest := func(content string) map[string]string {
		return map[string]string{test: content, "src/z.go": plain}
	}
	many := map[string]string{}
	for i := range 30 {
		many[fmt.Sprintf("src/x%02d.go", i)] = plain
	}

	for _, tc := range []struct {
		name, level         string
		files               map[string]string
		route, reason, note string
	}{
		{"dedup en prueba", "B", withTest(dedup), RouteFast, "", "deduplicación"},
		{"exec en prueba", "B", withTest(command), RouteFast, "", "ejecución de comandos"},
		{"dedup en código", "B", map[string]string{prod: dedup}, RouteFast, "", "deduplicación"},
		{"exec en código", "B", map[string]string{prod: command}, RouteHITL, "ejecución de comandos", ""},
		{"motivos mixtos", "B", map[string]string{test: dedup, prod: command}, RouteHITL, "ejecución de comandos", "deduplicación"},
		{"C con dedup", "C", withTest(dedup), RouteHITL, "nivel C (HITL fijo): " + test + ", src/z.go", "deduplicación"},
		{"C sin señales", "C", map[string]string{prod: plain}, RouteHITL, "nivel C (HITL fijo): " + prod, ""},
		{"D", "D", map[string]string{prod: plain}, "", "", ""},
		{"30 archivos A", "A", many, RouteFast, "", ""},
		{"30 archivos B", "B", many, RouteHITL, "cambio extenso", ""},
		{"G4 en prueba", "B", withTest(g4), RouteFast, "", "(G4): 1"},
		{"G4 en código", "B", map[string]string{prod: g4}, RouteHITL, "posibles datos sensibles en el diff (G4)", ""},
		{"G4 en prueba C", "C", withTest(g4), RouteHITL, "posibles datos sensibles en el diff (G4)", ""},
		{"señal eliminada", "B", map[string]string{test: plain, prod: plain}, RouteHITL, "ELIMINADA", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := map[string]string{}
			if tc.level != "B" {
				base[".blackfactory.json"] = fmt.Sprintf(`{"levels":{"%s":["src/"]}}`, tc.level)
			}
			if tc.reason == "ELIMINADA" {
				base[test] = dedup
			}
			task, _ := pipeline(t, opts{initFiles: base, files: tc.files, covers: []string{"src/"}})
			if tc.level == "D" {
				want := "nivel D: src/x.go solo cambia con un commit manual del autor; esta tarea no puede integrarse"
				if _, err := Evaluate(task, nil); err == nil || err.Error() != want {
					t.Fatalf("Evaluate: %v, esperado %q", err, want)
				}
				if _, err := Check(task, nil, now); err == nil || err.Error() != want {
					t.Fatalf("Check: %v, esperado %q", err, want)
				}
				if _, err := os.Stat(filepath.Join(task, "gate", "gate.json")); !os.IsNotExist(err) {
					t.Fatalf("gate.json debe estar ausente: %v", err)
				}
				return
			}
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			reasons := strings.Join(r.Reasons, "\n")
			if r.Level != tc.level || r.Route != tc.route || !strings.Contains(reasons, tc.reason) {
				t.Fatalf("nivel %s, ruta %s, motivos %v", r.Level, r.Route, r.Reasons)
			}
			if strings.HasPrefix(tc.name, "G4") && tc.route == RouteHITL && !containsStr(r.Reasons, tc.reason) {
				t.Errorf("falta el motivo independiente de G4: %v", r.Reasons)
			}
			if tc.note == "" {
				if len(r.SoftNotes) != 0 {
					t.Errorf("notas inesperadas: %v", r.SoftNotes)
				}
				return
			}
			if len(r.SoftNotes) != 1 || !strings.Contains(r.SoftNotes[0], tc.note) || strings.Contains(reasons, tc.note) {
				t.Fatalf("nota esperada %q, notas %v, motivos %v", tc.note, r.SoftNotes, r.Reasons)
			}
			report, err := os.ReadFile(filepath.Join(task, "gate", "gate.md"))
			if err != nil || !strings.Contains(string(report), "Notas del filtro (no bloquean)\n\n- "+r.SoftNotes[0]) {
				t.Fatalf("gate.md: %v\n%s", err, report)
			}
		})
	}
}

func TestSoftNotesLevelCOnlyInTests(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ line, note string }{
		{"func deduplicate() {}", "deduplicación"},
		{"var run = exec.Command", "ejecución de comandos"},
	} {
		t.Run(tc.note, func(t *testing.T) {
			t.Parallel()
			task, _ := pipeline(t, opts{
				initFiles: map[string]string{".blackfactory.json": `{"levels":{"C":["src/"]}}`},
				covers:    []string{"src/"},
				files: map[string]string{
					"src/x.go":      "package x\n",
					"src/x_test.go": "package x\n" + tc.line + "\n",
				},
			})
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != RouteHITL || len(r.Reasons) != 1 || !strings.HasPrefix(r.Reasons[0], "nivel C (HITL fijo): ") ||
				strings.Contains(r.Reasons[0], tc.note) {
				t.Errorf("se esperaba solo HITL fijo de nivel C, ruta %q, motivos %q", r.Route, r.Reasons)
			}
			if len(r.SoftNotes) != 1 || !strings.Contains(r.SoftNotes[0], tc.note) || !strings.HasSuffix(r.SoftNotes[0], " [prueba]") {
				t.Errorf("se esperaba la nota de %s en pruebas, notas %q", tc.note, r.SoftNotes)
			}
		})
	}
}

func TestSoftNotesLevelCKeepsExecInCode(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{
		initFiles: map[string]string{".blackfactory.json": `{"levels":{"C":["src/"]}}`},
		covers:    []string{"src/"},
		files:     map[string]string{"src/x.go": "package x\nvar run = exec.Command\n"},
	})
	r, err := Evaluate(task, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != RouteHITL || len(r.SoftNotes) != 0 || len(r.Reasons) != 2 ||
		!strings.HasPrefix(r.Reasons[0], "nivel C (HITL fijo): ") ||
		!strings.HasPrefix(r.Reasons[1], "nivel de riesgo 2: ") || !strings.Contains(r.Reasons[1], "ejecución de comandos") {
		t.Fatalf("exec en código debe seguir como motivo duro, ruta %q, motivos %q, notas %q", r.Route, r.Reasons, r.SoftNotes)
	}
}

func TestSoftNotePreservesScopeCheck(t *testing.T) {
	t.Parallel()
	const outside = "tools/helper.go"
	task, _ := pipeline(t, opts{
		initFiles: map[string]string{".blackfactory.json": `{"levels":{"A":["src/","tools/"]}}`},
		covers:    []string{"src/"},
		files:     map[string]string{"src/x.go": "package x\nfunc deduplicate() {}\n"},
		extra:     map[string]string{outside: "package tools\n"},
	})
	r, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Level != "A" || r.Route != RouteHITL {
		t.Fatalf("nivel %q, ruta %q, motivos %v", r.Level, r.Route, r.Reasons)
	}
	if len(r.OutOfScope) != 1 || r.OutOfScope[0] != outside ||
		len(r.Reasons) != 1 || !strings.Contains(r.Reasons[0], outside) {
		t.Errorf("fuera de alcance %v, motivos %v", r.OutOfScope, r.Reasons)
	}
	if len(r.SoftNotes) != 1 || !strings.Contains(r.SoftNotes[0], "deduplicación") {
		t.Errorf("falta la nota de deduplicación en %v", r.SoftNotes)
	}
}

func TestLevelASizeLimits(t *testing.T) {
	files := make([]string, 41)
	for i := range files {
		files[i] = fmt.Sprintf("src/f%d.go", i)
	}
	for _, tc := range []struct {
		count, bytes int
		reason       string
	}{
		{40, 200 * 1024, ""},
		{41, 200 * 1024, "cambio extenso"},
		{40, 200*1024 + 1, "diff grande"},
	} {
		p := reviewers.PacketInfo{Level: "A", ChangedFiles: files[:tc.count], DiffBytes: tc.bytes}
		reasons, _ := rules(p, []string{"src/"}, nil)
		if tc.reason == "" && len(reasons) != 0 || tc.reason != "" && (len(reasons) != 1 || !strings.Contains(reasons[0], tc.reason)) {
			t.Errorf("%d archivos, %d bytes: motivos %v, esperado %q", tc.count, tc.bytes, reasons, tc.reason)
		}
	}
}

func TestSamePacketIncludesLevelAndSoftReasons(t *testing.T) {
	base := reviewers.PacketInfo{Level: "C", LevelFiles: map[string][]string{"C": {"src/x.go"}}, SoftReasons: []string{"nota"}}
	for _, change := range []struct {
		name string
		edit func(*reviewers.PacketInfo)
	}{
		{"Level", func(p *reviewers.PacketInfo) { p.Level = "A" }},
		{"LevelFiles", func(p *reviewers.PacketInfo) { p.LevelFiles = map[string][]string{"C": {"src/y.go"}} }},
		{"SoftReasons", func(p *reviewers.PacketInfo) { p.SoftReasons = nil }},
	} {
		other := base
		change.edit(&other)
		if samePacket(base, other) {
			t.Errorf("samePacket ignora %s", change.name)
		}
	}
}

func TestRulesExtensiveChange(t *testing.T) {
	t.Parallel()
	var files []string
	for i := 0; i < MaxFastFiles+1; i++ {
		files = append(files, fmt.Sprintf("src/pantalla%02d.tsx", i))
	}
	reasons, _ := rules(reviewers.PacketInfo{ChangedFiles: files}, []string{"src/"}, nil)
	if !strings.Contains(strings.Join(reasons, " | "), "cambio extenso") {
		t.Fatalf("un FTD de %d archivos debe ir a HITL: %v", len(files), reasons)
	}
	if reasons, _ := rules(reviewers.PacketInfo{ChangedFiles: files[:MaxFastFiles]}, []string{"src/"}, nil); len(reasons) != 0 {
		t.Fatalf("en el límite sigue en vía rápida: %v", reasons)
	}
}

func TestRulesScopeAndDocType(t *testing.T) {
	t.Parallel()
	p := reviewers.PacketInfo{ChangedFiles: []string{"src/a.go"}}
	cases := []struct {
		name    string
		docType string
		covers  []string
		reason  string
	}{
		{"acotado", "ftd", []string{"src/"}, ""},
		{"ASDD acotado no fuerza HITL", "plan", []string{"src/"}, ""},
		{"sin alcance", "ftd", nil, "alcance acotado"},
		{"comodín", "ftd", []string{"**"}, "alcance acotado"},
		{"comodín compuesto", "ftd", []string{"**/*"}, "alcance acotado"},
		{"fuera", "ftd", []string{"docs/"}, "fuera del alcance"},
	}
	for _, c := range cases {
		reasons, _ := rules(p, c.covers, nil)
		got := strings.Join(reasons, " | ")
		if (c.reason == "" && got != "") || !strings.Contains(got, c.reason) {
			t.Fatalf("%s: motivos %q, esperado %q", c.name, got, c.reason)
		}
	}
}

func TestRequiresCycleApproval(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"},
		reports: map[string]string{"quality": "- [P1] src/a.go:1 — falla — entrada vacía"}})
	if _, err := Check(task, nil, now); err == nil || !strings.Contains(err.Error(), "REWORK") {
		t.Fatalf("sin APPROVE de 5_Cycle_Approver no se evalúa: %v", err)
	}
}

func TestForcedAndApproval(t *testing.T) {
	t.Parallel()
	task, wt := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if _, err := Approve(task, "Ana", shown(t, task), now); err == nil {
		t.Fatal("sin gate check no se aprueba")
	}
	r, err := Check(task, []string{"cambia el formato de un informe que usa finanzas"}, now)
	if err != nil || r.Route != RouteHITL {
		t.Fatalf("la evaluación asistida debe subir a HITL: %+v %v", r, err)
	}
	// Repetir check sin --hitl no retira el motivo forzado.
	if r, _ := Check(task, nil, now); r.Route != RouteHITL || len(r.Forced) != 1 {
		t.Fatalf("el motivo forzado debe conservarse: %+v", r)
	}
	if st, _ := GetStatus(task); st.Cleared {
		t.Fatal("HITL sin aprobación no puede estar despejado")
	}
	if _, err := Approve(task, " ", shown(t, task), now); err == nil {
		t.Fatal("aprobación sin nombre")
	}
	if _, err := Approve(task, "Ana", shown(t, task), now); err != nil {
		t.Fatal(err)
	}
	if st, err := GetStatus(task); err != nil || !st.Cleared || st.Approval.By != "Ana" {
		t.Fatalf("aprobada: %+v %v", st, err)
	}
	// Un motivo nuevo sobre el mismo código invalida la aprobación.
	if _, err := Check(task, []string{"mueve dinero de forma irreversible"}, now); err != nil {
		t.Fatal(err)
	}
	if st, _ := GetStatus(task); st.Cleared {
		t.Fatal("una aprobación no cubre motivos que la persona no vio")
	}
	if _, err := Approve(task, "Ana", shown(t, task), now); err != nil {
		t.Fatal(err)
	}
	// Editar gate.json a mano se detecta.
	p := filepath.Join(task, "gate", "gate.json")
	raw, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(raw), `"route": "HITL"`, `"route": "FAST_TRACK"`, 1)), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("gate.json editado debe detectarse")
	}
	os.WriteFile(p, raw, 0o644)
	// Un cambio en el worktree invalida todo.
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a // cambio\n"), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("tras cambiar el worktree la compuerta no vale")
	}
}

func TestCheckRejectsMissingIrisAfterReview(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{
		files:   map[string]string{"src/menu.tscn": "[gd_scene format=3]\n"},
		covers:  []string{"src/"},
		irisDir: "../../IRIS/optics/testdata/ink_720",
	})
	var packet reviewers.PacketInfo
	if err := readJSON(filepath.Join(task, "review", "packet.json"), &packet); err != nil {
		t.Fatal(err)
	}
	if !packet.UI || !slices.Contains(packet.Required, reviewers.RoleUX) || !slices.Contains(packet.Required, reviewers.RoleUI) || len(packet.Iris) != 1 {
		t.Fatalf("paquete de escena incompleto: UI=%v, revisores=%v, capturas=%d", packet.UI, packet.Required, len(packet.Iris))
	}
	if _, err := Check(task, nil, now); err != nil {
		t.Fatalf("la escena revisada debe pasar con su captura: %v", err)
	}
	// El código y el paquete revisado siguen intactos, pero falta la captura original.
	if err := os.Rename(filepath.Join(task, "iris"), filepath.Join(task, "iris-previa")); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(task, nil, now); err == nil || !strings.Contains(err.Error(), "packet.json no coincide") {
		t.Fatalf("Check aceptó la retirada de la captura o falló por otro motivo: %v", err)
	}
}

func TestCheckRejectsAlteredIris(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{
		files:   map[string]string{"src/a.go": "package a\n"},
		covers:  []string{"src/"},
		irisDir: "../../IRIS/optics/testdata/ink_720",
	})
	if _, err := Check(task, nil, now); err != nil {
		t.Fatalf("paquete original con IRIS: %v", err)
	}
	path := filepath.Join(task, "review", "packet.json")
	var original reviewers.PacketInfo
	if err := readJSON(path, &original); err != nil {
		t.Fatal(err)
	}
	if len(original.Iris) != 1 {
		t.Fatalf("se esperaba una captura en packet.json, hay %d", len(original.Iris))
	}

	// Solo cambia una medida. El ID del paquete y la captura siguen intactos.
	altered := original
	altered.Iris = slices.Clone(original.Iris)
	altered.Iris[0].Grid.OnGrid++
	if err := writeJSON(path, altered); err != nil {
		t.Fatal(err)
	}
	if samePacket(original, altered) {
		t.Error("samePacket ignoró el cambio en la retícula de IRIS")
	}
	if _, err := Check(task, nil, now); err == nil || !strings.Contains(err.Error(), "packet.json no coincide") {
		t.Fatalf("Check debía rechazar el paquete alterado por discrepancia con el estado real, obtuvo %v", err)
	}
}

const irisTestCapture = "../../IRIS/optics/testdata/ink_720"

// irisGateOpts es una tarea que cambia la pantalla declarada «inicio», con las
// maestras dadas en iris_maestras/ del commit base.
func irisGateOpts(t *testing.T, masters ...string) opts {
	t.Helper()
	base := map[string]string{".blackfactory.json": `{"iris": {"server": ["node", "serve.js"], "ready": "/salud",
  "screens": [{"name": "inicio", "path": "/", "files": ["web/index.html"]}]}}` + "\n"}
	for _, name := range masters {
		for _, file := range []string{"screen.png", "tree.json", "meta.json"} {
			raw, err := os.ReadFile(filepath.Join(irisTestCapture, file))
			if err != nil {
				t.Fatal(err)
			}
			base["iris_maestras/"+name+"/"+file] = string(raw)
		}
	}
	return opts{
		initFiles:  base,
		files:      map[string]string{"web/index.html": "<h1>inicio</h1>\n"},
		covers:     []string{"web/"},
		irisDir:    irisTestCapture,
		irisScreen: "inicio",
	}
}

func TestIrisWithoutMasterForcesHITL(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, irisGateOpts(t))
	r, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	const want = "IRIS: no hay pantalla maestra aprobada; una persona debe mirar la captura"
	if r.Route != RouteHITL || !slices.Equal(r.Reasons, []string{want}) {
		t.Fatalf("sin maestras: ruta %s, motivos %q", r.Route, r.Reasons)
	}

	task, _ = pipeline(t, irisGateOpts(t, "inicio"))
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteFast {
		t.Fatalf("con maestra en la base: ruta %s, motivos %q, %v", r.Route, r.Reasons, err)
	}
}

func TestIrisMastersChangedForcesHITL(t *testing.T) {
	t.Parallel()
	const want = "IRIS: la tarea cambia la carpeta iris_maestras; una persona debe aprobar la referencia"
	const notes = "iris_maestras/inicio/notas.md"
	for _, tc := range []struct {
		name string
		base map[string]string
		edit func(*opts)
	}{
		{"agrega", nil, func(o *opts) { o.extra = map[string]string{notes: "nueva\n"} }},
		{"cambia", map[string]string{notes: "antes\n"}, func(o *opts) { o.extra = map[string]string{notes: "después\n"} }},
		{"borra", map[string]string{notes: "antes\n"}, func(o *opts) { o.remove = notes }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := opts{initFiles: tc.base, files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/", "iris_maestras/"}}
			tc.edit(&o)
			task, _ := pipeline(t, o)
			r, err := Check(task, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if r.Route != RouteHITL || !slices.Equal(r.Reasons, []string{want}) {
				t.Fatalf("ruta %s, motivos %q", r.Route, r.Reasons)
			}
		})
	}
	if reasons := contentRules(reviewers.PacketInfo{ChangedFiles: []string{"iris_maestras_v2/a.md", "src/iris_maestras/a.md"}}); len(reasons) != 0 {
		t.Errorf("solo cuenta iris_maestras de la raíz: %q", reasons)
	}

	// Una maestra que añade la propia tarea no cuenta como aprobada.
	o := irisGateOpts(t)
	o.covers = append(o.covers, "iris_maestras/")
	o.extra = map[string]string{}
	for path, content := range irisGateOpts(t, "inicio").initFiles {
		if strings.HasPrefix(path, "iris_maestras/") {
			o.extra[path] = content
		}
	}
	task, _ := pipeline(t, o)
	r, err := Check(task, nil, now)
	if err != nil || !containsStr(r.Reasons, want) || !containsStr(r.Reasons, reasonIrisNoMaster) {
		t.Fatalf("maestra propia: motivos %q, %v", r.Reasons, err)
	}
}

func TestCheckRejectsChangedSheetOrMaster(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, irisGateOpts(t, "inicio"))
	if _, err := Check(task, nil, now); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"laminas/inicio/lamina.png", "maestras/inicio/screen.png"} {
		path := filepath.Join(task, "review", filepath.FromSlash(rel))
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(slices.Clone(raw), 0), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(task, nil, now); !errors.Is(err, reviewers.ErrIrisReviewFile) {
			t.Errorf("Check con %s cambiado: %v", rel, err)
		}
		if _, err := GetStatus(task); !errors.Is(err, reviewers.ErrIrisReviewFile) {
			t.Errorf("GetStatus con %s cambiado: %v", rel, err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := GetStatus(task); err != nil {
		t.Fatalf("con los archivos restaurados vuelve a valer: %v", err)
	}

	a := reviewers.PacketInfo{IrisMasters: []reviewers.IrisManifestScreen{{Name: "inicio", ScreenPNG: "a"}}}
	b := reviewers.PacketInfo{IrisMasters: []reviewers.IrisManifestScreen{{Name: "inicio", ScreenPNG: "b"}}}
	if samePacket(a, b) {
		t.Error("samePacket ignora las maestras")
	}
}

func TestPacketTamperAndNewZones(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/export/o.go": "package e\n"}, covers: []string{"src/"}})
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteFast {
		t.Fatalf("%+v %v", r, err)
	}
	// Una zona de riesgo nueva en la bóveda invalida el paquete.
	var p reviewers.PacketInfo
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	json.Unmarshal(raw, &p)
	rz := filepath.Join(p.Vault, "wiki", "risk_zones.md")
	orig, _ := os.ReadFile(rz)
	// La fila va dentro de la tabla del catálogo (tras la última zona), no al final del archivo.
	lines := strings.Split(string(orig), "\n")
	last := 0
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "| `RZ-") {
			last = i
		}
	}
	lines = append(lines[:last+1], append([]string{"| `RZ-7` | `app` | `src/export/` | `ALTO` | PR | x |"}, lines[last+1:]...)...)
	os.WriteFile(rz, []byte(strings.Join(lines, "\n")), 0o644)
	if _, err := GetStatus(task); err == nil {
		t.Fatal("una zona nueva debe invalidar la compuerta")
	}
	os.WriteFile(rz, orig, 0o644)
	// Editar packet.json (vaciar archivos) se detecta.
	pj := filepath.Join(task, "review", "packet.json")
	os.WriteFile(pj, []byte(strings.Replace(string(raw), `"src/export/o.go"`, ``, 1)), 0o644)
	if _, err := Check(task, nil, now); err == nil {
		t.Fatal("packet.json editado debe detectarse")
	}
	os.WriteFile(pj, raw, 0o644)
	// gate.json ilegible no borra la evaluación asistida en silencio.
	os.WriteFile(filepath.Join(task, "gate", "gate.json"), []byte("{"), 0o644)
	if _, err := Check(task, nil, now); err == nil {
		t.Fatal("gate.json ilegible debe fallar")
	}
}

func TestFastTrackNeedsNoApproval(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if _, err := Check(task, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Approve(task, "Ana", shown(t, task), now); err == nil {
		t.Fatal("la vía rápida no admite aprobación")
	}
}

// shown devuelve el resultado que gate approve enseñaría a la persona.
func shown(t *testing.T, task string) Result {
	t.Helper()
	st, err := GetStatus(task)
	if err != nil {
		return Result{}
	}
	return st.Result
}

func TestApproveRejectsExampleSignatures(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	seen, err := Check(task, []string{"requiere revisión humana"}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{"<nombre>", " <tu nombre> ", "<revisor>", "...", "…", "NOMBRE", "Tu Nombre", "Persona"} {
		want := fmt.Sprintf("firma de ejemplo %q: usa tu nombre real", strings.TrimSpace(by))
		if _, err := Approve(task, by, seen, now); err == nil || err.Error() != want {
			t.Errorf("Approve(%q): error %v, se esperaba %q", by, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(task, "gate", "approval.json")); !os.IsNotExist(err) {
		t.Fatalf("las firmas de ejemplo deben dejar la tarea sin aprobación: %v", err)
	}
	for _, by := range []string{"Ana", "Black"} {
		if a, err := Approve(task, by, seen, now); err != nil || a.By != by {
			t.Errorf("Approve(%q): firma %q, error %v", by, a.By, err)
		}
	}
}

func TestApproveBindsToShownState(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if _, err := Check(task, []string{"motivo inicial"}, now); err != nil {
		t.Fatal(err)
	}
	seen := shown(t, task)
	// Mientras la persona lee, alguien añade otro motivo.
	if _, err := Check(task, []string{"mueve dinero"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Approve(task, "Ana", seen, now); err == nil || !strings.Contains(err.Error(), "cambió mientras se confirmaba") {
		t.Fatalf("no se aprueba un estado distinto del mostrado: %v", err)
	}
	if _, err := Approve(task, "Ana", shown(t, task), now); err != nil {
		t.Fatal(err)
	}
}

func TestWidenedCoversForcesHITL(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/a.go": "package a\n"}, covers: []string{"src/"}})
	if r, err := Check(task, nil, now); err != nil || r.Route != RouteFast {
		t.Fatalf("%+v %v", r, err)
	}
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	if strings.Join(man.CoversPaths, ",") != "src/" {
		t.Fatalf("build.json debe guardar el alcance inicial: %v", man.CoversPaths)
	}
	doc, _ := os.ReadFile(man.Doc)
	os.WriteFile(man.Doc, []byte(strings.Replace(string(doc), "covers_paths: [src/]", "covers_paths: [src/, \"**\"]", 1)), 0o644)
	r, err := Evaluate(task, nil)
	if err != nil || r.Route != RouteHITL || !strings.Contains(strings.Join(r.Reasons, "|"), "covers_paths ampliado") {
		t.Fatalf("ampliar el alcance del FTD debe forzar HITL: %+v %v", r, err)
	}
}

func TestNarrowedCoversCountsCurrentScope(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{files: map[string]string{"src/secrets/k.go": "package k\n", "src/a.go": "package a\n"}, covers: []string{"src/"}})
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	doc, _ := os.ReadFile(man.Doc)
	os.WriteFile(man.Doc, []byte(strings.Replace(string(doc), "covers_paths: [src/]", "covers_paths: [src/a.go]", 1)), 0o644)
	r, err := Evaluate(task, nil)
	if err != nil || r.Route != RouteHITL || !strings.Contains(strings.Join(r.Reasons, "|"), "covers_paths reducido") {
		t.Fatalf("reducir el alcance debe contar: %+v %v", r, err)
	}
}

func TestSidecarsAndIgnoreGeneratedGodot(t *testing.T) {
	t.Parallel()
	b := buildtest.New(t, buildtest.Options{
		InitFiles: map[string]string{
			".blackfactory.json": `{"sidecars":[".uid"],"ignore_generated":[".godot/**"]}` + "\n",
		},
		Files: map[string]string{
			"client/scripts/hero.gd":     "extends Node\n",
			"client/scripts/hero.gd.uid": "uid://hero123\n",
		},
		Covers: []string{"client/scripts/hero.gd"},
	})
	os.MkdirAll(filepath.Join(b.Worktree, ".godot"), 0o755)
	os.WriteFile(filepath.Join(b.Worktree, ".godot", "uid_cache.bin"), []byte("cache\n"), 0o644)
	b.Finish(t)
	if _, err := os.Stat(filepath.Join(b.Worktree, ".godot", "uid_cache.bin")); !os.IsNotExist(err) {
		t.Fatalf(".godot/uid_cache.bin debe haberse limpiado por ignore_generated")
	}
	p, err := reviewers.Packet(b.TaskDir, b.Vault, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		f := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(f, []byte("[✅ LGTM]\n"), 0o644)
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, f, now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, now); err != nil {
		t.Fatal(err)
	}
	r, err := Check(b.TaskDir, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != RouteFast || len(r.OutOfScope) != 0 {
		t.Fatalf("sidecar de archivo cubierto debe aprobar FAST_TRACK: route=%s reasons=%v out=%v", r.Route, r.Reasons, r.OutOfScope)
	}
}

func TestSidecarOutsideCoversBlocksHITL(t *testing.T) {
	t.Parallel()
	b := buildtest.Built(t, buildtest.Options{
		InitFiles: map[string]string{
			".blackfactory.json": `{"sidecars":[".uid"]}` + "\n",
		},
		Files: map[string]string{
			"client/scripts/hero.gd": "extends Node\n",
		},
		Covers: []string{"client/scripts/hero.gd"},
	})
	os.WriteFile(filepath.Join(b.Worktree, "client", "scripts", "other.gd.uid"), []byte("uid://other\n"), 0o644)
	runGit(t, b.Worktree, "add", "-A")
	runGit(t, b.Worktree, "commit", "-qm", "extra sidecar")
	if rv, _, err := builder.Reverify(b.TaskDir, now); err != nil || !rv.Passed {
		t.Fatalf("reverify: %+v %v", rv, err)
	}
	p, err := reviewers.Packet(b.TaskDir, b.Vault, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range p.Required {
		f := filepath.Join(t.TempDir(), role+".md")
		os.WriteFile(f, []byte("[✅ LGTM]\n"), 0o644)
		if _, err := reviewers.Submit(b.TaskDir, p.ID, role, f, now); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
	if _, err := approver.Decide(b.TaskDir, 0, now); err != nil {
		t.Fatal(err)
	}
	r, err := Check(b.TaskDir, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != RouteHITL || !containsStr(r.OutOfScope, "client/scripts/other.gd.uid") {
		t.Fatalf("sidecar cuya base está fuera de covers_paths debe forzar HITL: %+v", r)
	}
}

func TestBlackfactoryJSONForcesHITL(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{
		files:  map[string]string{".blackfactory.json": `{"maturity":"beta"}` + "\n"},
		covers: []string{".blackfactory.json"},
	})
	r, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != RouteHITL || r.Tier != 2 {
		t.Fatalf("modificar .blackfactory.json debe forzar Tier 2 y HITL: %+v", r)
	}
}

// Dos paquetes que solo difieren en G4Hits no son el mismo: alterar los avisos
// G4 por archivo en packet.json debe notarse.
func TestSamePacketIncludesG4Hits(t *testing.T) {
	t.Parallel()
	base := reviewers.PacketInfo{}
	base.Base = "abc"
	base.Head = "def"
	base.DirtyHash = "h"
	base.Tier = 2
	base.TierReasons = []string{"posibles datos sensibles en el diff (G4): 1"}
	base.ChangedFiles = []string{"src/a.go"}
	base.G4Warnings = []string{"src/a.go:3: aviso"}
	base.G4Hits = []reviewers.G4Hit{{File: "src/a.go", Line: 3, Message: "aviso"}}
	same := base
	same.G4Hits = append([]reviewers.G4Hit(nil), base.G4Hits...)
	if !samePacket(base, same) {
		t.Fatal("dos paquetes idénticos deben ser iguales para samePacket")
	}
	variants := []struct {
		name   string
		mutate func(p *reviewers.PacketInfo)
	}{
		{"in_test", func(p *reviewers.PacketInfo) { p.G4Hits[0].InTest = true }},
		{"line", func(p *reviewers.PacketInfo) { p.G4Hits[0].Line = 4 }},
		{"file", func(p *reviewers.PacketInfo) { p.G4Hits[0].File = "src/b.go" }},
		{"message", func(p *reviewers.PacketInfo) { p.G4Hits[0].Message = "otro" }},
		{"nil", func(p *reviewers.PacketInfo) { p.G4Hits = nil }},
		{"extra", func(p *reviewers.PacketInfo) {
			p.G4Hits = append(p.G4Hits, reviewers.G4Hit{File: "src/c.go", Line: 1, Message: "aviso"})
		}},
	}
	for _, v := range variants {
		other := base
		other.G4Hits = append([]reviewers.G4Hit(nil), base.G4Hits...)
		v.mutate(&other)
		if samePacket(base, other) {
			t.Errorf("%s: dos paquetes que solo difieren en G4Hits no deben ser iguales para samePacket", v.name)
		}
	}
}
