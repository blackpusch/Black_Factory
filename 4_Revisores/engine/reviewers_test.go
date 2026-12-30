package reviewers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	builder "blackfactory/builder"
)

var now = time.Date(2026, 11, 26, 18, 0, 0, 0, time.UTC)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fixture crea repo + worktree en rama nueva + carpeta de tarea con build.json,
// y aplica `files` (ruta → contenido) como commit del build en el worktree.
func fixture(t *testing.T, files map[string]string) (taskDir, wt string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("app\n"), 0o644)
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "init")
	wt = filepath.Join(base, "wt")
	runGit(t, repo, "worktree", "add", "-q", "-b", "bf/x", wt)
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(wt, p)), 0o755)
		os.WriteFile(filepath.Join(wt, p), []byte(c), 0o644)
	}
	if len(files) > 0 {
		runGit(t, wt, "add", "-A")
		runGit(t, wt, "commit", "-qm", "gengis: x/01 intento 1")
	}
	taskDir = filepath.Join(base, "task")
	os.MkdirAll(taskDir, 0o755)
	baseCommit, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	js, _ := json.Marshal(builder.Manifest{Doc: "/vault/projects/p/ftd/x.md", DocType: "ftd", Repo: repo, Worktree: wt, Branch: "bf/x", BaseCommit: strings.TrimSpace(string(baseCommit))})
	os.WriteFile(filepath.Join(taskDir, "build.json"), js, 0o644)
	return taskDir, wt
}

// emptyVault crea una bóveda mínima con un catálogo de zonas de riesgo (sin zonas).
// zonesCatalog es un wiki/risk_zones.md con el formato real del catálogo de 0_Brain.
func zonesCatalog(rows ...string) []byte {
	return []byte("# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n" + strings.Join(rows, ""))
}

func emptyVault(t *testing.T) string {
	t.Helper()
	v := t.TempDir()
	os.MkdirAll(filepath.Join(v, "wiki"), 0o755)
	os.WriteFile(filepath.Join(v, "wiki", "risk_zones.md"), zonesCatalog(), 0o644)
	return v
}

func TestPacketTiersAndRequiredReviewers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		files    map[string]string
		tier     int
		required string
	}{
		{"sin cambios", nil, 0, ""},
		{"solo documentación", map[string]string{"docs/guia.md": "x"}, 0, ""},
		{"código ordinario", map[string]string{"src/export.go": "package x"}, 1, "quality"},
		{"ruta de auth", map[string]string{"src/auth/login.go": "package auth"}, 2, "security,quality"},
		{"migración", map[string]string{"db/migrations/001.sql": "create table x();"}, 2, "security,quality"},
		{"CI", map[string]string{".github/workflows/ci.yml": "on: push"}, 2, "security,quality"},
		{"interfaz", map[string]string{"web/components/Boton.tsx": "export {}"}, 1, "quality,ux,ui"},
		{"secreto en el diff", map[string]string{"src/conf.go": `var dsn = "postgres://admin:hunter2@db:5432/app"`}, 2, "security,quality"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task, _ := fixture(t, c.files)
			p, err := Packet(task, emptyVault(t), now)
			if err != nil {
				t.Fatal(err)
			}
			if p.Tier != c.tier || strings.Join(p.Required, ",") != c.required {
				t.Fatalf("tier=%d required=%v (motivos %v); esperado %d %q", p.Tier, p.Required, p.TierReasons, c.tier, c.required)
			}
			md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
			if !strings.Contains(string(md), "**Revisión preliminar:**") {
				t.Fatal("una tarea sin construir con gengis debe marcarse como revisión preliminar")
			}
			for f := range c.files {
				if !strings.Contains(string(md), f) {
					t.Fatalf("el paquete no menciona %s", f)
				}
			}
		})
	}
}

func TestPacketRiskZonesFromVault(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"src/export/orders.go": "package export"})
	vault := t.TempDir()
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	// La tarea es del proyecto «p» (su documento está en projects/p/): recibe su
	// zona y la global, no la de otro proyecto sobre la misma ruta.
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), zonesCatalog(
		"| `RZ-020` | `p` | `src/export/` | `ALTO` | PR | x |\n",
		"| `RZ-021` | `otro` | `src/export/` | `CRITICO` | PR | x |\n",
		"| `RZ-022` | `*` | `src/export/` | `ALTO` | PR | x |\n"), 0o644)
	p, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 2 || strings.Join(p.RiskZones, ",") != "RZ-020,RZ-022" || p.Project != "p" {
		t.Fatalf("zonas del proyecto p y globales, no las de otro: %+v", p)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if !strings.Contains(string(md), "Proyecto: `p`") {
		t.Fatalf("el paquete dice con qué proyecto se evaluaron las zonas:\n%s", md)
	}
	if _, err := Packet(task, filepath.Join(vault, "no"), now); err == nil {
		t.Fatal("una bóveda inexistente debe fallar")
	}
	if _, err := Packet(task, "", now); err == nil {
		t.Fatal("sin --vault debe fallar")
	}
	if _, err := Packet(task, t.TempDir(), now); err == nil {
		t.Fatal("un directorio sin wiki/risk_zones.md no es una bóveda válida")
	}
}

func TestParseReport(t *testing.T) {
	t.Parallel()
	if v, f, err := ParseReport("\n[✅ LGTM]\n"); err != nil || v != VerdictLGTM || len(f) != 0 {
		t.Fatalf("LGTM: %v %v %v", v, f, err)
	}
	ok := "- [P1] src/a.go:12 — no valida la entrada — una petición vacía provoca panic\n  detalle adicional\n- [P3] src/a.go:3 -- nombre confuso -- dificulta el mantenimiento\n"
	v, f, err := ParseReport(ok)
	if err != nil || v != VerdictFindings || len(f) != 2 || f[0].Severity != "P1" || f[0].Line != 12 || f[1].Severity != "P3" {
		t.Fatalf("hallazgos: %v %+v %v", v, f, err)
	}
	for _, bad := range []string{
		"",
		"Todo bien, LGTM",
		"- [P1] src/a.go:12 — falta escenario",
		"- [P5] src/a.go:1 — x — y",
		"- [P1] src/a.go:0 — x — y",
		"- [P1] src/a.go:1 — x — y\n[✅ LGTM]",
		"Resumen previo\n- [P1] src/a.go:1 — x — y",
	} {
		if _, _, err := ParseReport(bad); err == nil {
			t.Fatalf("debía rechazar %q", bad)
		}
	}
}

func writeReport(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "informe.md")
	os.WriteFile(p, []byte(content), 0o644)
	return p
}

func TestSubmitAndStatus(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"src/auth/login.go": "package auth\n"})
	v := emptyVault(t)
	if _, err := Submit(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), now); err == nil {
		t.Fatal("sin paquete no se puede entregar")
	}
	if _, err := Packet(task, v, now); err != nil {
		t.Fatal(err)
	}
	if st, _ := GetStatus(task); st.Complete || strings.Join(st.Missing, ",") != "security,quality" {
		t.Fatalf("estado inicial: %+v", st)
	}
	if _, err := Submit(task, pid(t, task), "legal", writeReport(t, lgtmLine), now); err == nil {
		t.Fatal("revisor desconocido debe fallar")
	}
	if _, err := Submit(task, pid(t, task), RoleSecurity, writeReport(t, "- [P1] src/otro.go:1 — x — y"), now); err == nil || !strings.Contains(err.Error(), "archivos cambiados") {
		t.Fatalf("un hallazgo fuera del diff debe fallar: %v", err)
	}
	if _, err := Submit(task, pid(t, task), RoleSecurity, writeReport(t, "- [P1] src/auth/login.go:1 — token expuesto — ghp_abcdefghijklmnopqrstuvwxyz0123 queda en logs"), now); err == nil || !strings.Contains(err.Error(), "G4") {
		t.Fatalf("un informe con un token debe bloquearse por G4: %v", err)
	}
	rep, err := Submit(task, pid(t, task), RoleSecurity, writeReport(t, "- [P0] src/auth/login.go:1 — no comprueba la contraseña — cualquier usuario entra"), now)
	if err != nil || rep.Verdict != VerdictFindings {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := Submit(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), now); err != nil {
		t.Fatal(err)
	}
	st, _ := GetStatus(task)
	if !st.Complete || st.Counts["P0"] != 1 {
		t.Fatalf("panel completo con un P0: %+v", st)
	}
	// Un cambio en el worktree invalida paquete e informes.
	os.WriteFile(filepath.Join(wt, "src", "auth", "login.go"), []byte("package auth // cambio\n"), 0o644)
	if st, _ := GetStatus(task); st.Complete || st.Current {
		t.Fatalf("tras cambiar el worktree el panel no puede estar completo: %+v", st)
	}
	if _, err := Submit(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), now); err == nil || !strings.Contains(err.Error(), "cambió") {
		t.Fatalf("entregar contra un paquete desactualizado debe fallar: %v", err)
	}
	if _, err := Packet(task, v, now); err != nil {
		t.Fatal(err)
	}
	if st, _ := GetStatus(task); st.Complete || strings.Join(st.Stale, ",") != "quality,security" {
		t.Fatalf("los informes previos deben quedar desactualizados: %+v", st)
	}
}

// La procedencia la fija quien entrega el informe: el texto no la cambia.
func TestSubmitFromProvenance(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"src/a.go": "package a\n"})
	if _, err := Packet(task, emptyVault(t), now); err != nil {
		t.Fatal(err)
	}
	stored := func() (Report, map[string]any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(task, "review", RoleQuality+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var rep Report
		var fields map[string]any
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		return rep, fields
	}

	// El texto declara otra procedencia en el detalle y en el bloque final.
	claim := func(provider string, free bool) string {
		line := fmt.Sprintf(`"provider": %q, "free": %t`, provider, free)
		return "- [P2] src/a.go:1 — nombre confuso — cuesta mantenerlo\n  " + line + "\n\n" + HumanHeading + "\n\n- esfuerzo: 1\n" + line + "\n"
	}
	free := Provenance{Provider: "opencode", Free: true}
	rep, err := SubmitFrom(task, pid(t, task), RoleQuality, writeReport(t, claim("agy", false)), free, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := stored()
	for _, r := range []Report{rep, saved} {
		if r.Provider != "opencode" || !r.Free || len(r.Findings) != 1 {
			t.Fatalf("el texto cambió la procedencia: %+v", r)
		}
	}
	if st, err := GetStatus(task); err != nil || !st.Complete {
		t.Fatalf("un informe gratuito vigente completa el panel: %+v %v", st, err)
	}

	// Submit conserva su comportamiento: sin procedencia, diga lo que diga el texto.
	if _, err := Submit(task, pid(t, task), RoleQuality, writeReport(t, claim("opencode", true)), now); err != nil {
		t.Fatal(err)
	}
	saved, fields := stored()
	if saved.Provider != "" || saved.Free {
		t.Fatalf("Submit no debe registrar procedencia: %+v", saved)
	}
	for _, k := range []string{"provider", "free"} {
		if _, ok := fields[k]; ok {
			t.Errorf("sin procedencia el informe no debe llevar el campo %q", k)
		}
	}

	// Un proveedor normal se registra sin marcarlo como gratuito.
	if rep, err := SubmitFrom(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), Provenance{Provider: "agy"}, now); err != nil || rep.Provider != "agy" || rep.Free {
		t.Fatalf("proveedor normal: %+v %v", rep, err)
	}
	// Un gratuito sin proveedor se rechaza y no pisa el informe anterior.
	if _, err := SubmitFrom(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), Provenance{Provider: " ", Free: true}, now); err == nil {
		t.Fatal("un informe gratuito sin proveedor debe rechazarse")
	}
	if saved, _ := stored(); saved.Provider != "agy" || saved.Free {
		t.Fatalf("una entrega rechazada cambió el informe: %+v", saved)
	}
}

func TestUntrackedContentEntersDiffG4AndStaleness(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, nil)
	v := emptyVault(t)
	os.WriteFile(filepath.Join(wt, "conf.go"), []byte(`var dsn = "postgres://admin:hunter2@db:5432/app"`+"\n"), 0o644)
	p, err := Packet(task, v, now)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if p.Tier != 2 || len(p.G4Warnings) == 0 || !strings.Contains(string(md), "hunter2") {
		t.Fatalf("el contenido de un archivo nuevo debe entrar en el diff y en G4: tier=%d g4=%v", p.Tier, p.G4Warnings)
	}
	Submit(task, pid(t, task), RoleQuality, writeReport(t, lgtmLine), now)
	Submit(task, pid(t, task), RoleSecurity, writeReport(t, lgtmLine), now)
	if st, _ := GetStatus(task); !st.Complete {
		t.Fatalf("panel debía estar completo: %+v", st)
	}
	os.WriteFile(filepath.Join(wt, "conf.go"), []byte("os.RemoveAll(\"/\")\n"), 0o644)
	if st, _ := GetStatus(task); st.Complete {
		t.Fatal("editar un archivo sin seguimiento debe invalidar el panel")
	}
}

func TestBaseIsFixedEvenIfMainRepoMergesTheBranch(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"src/auth/m.go": "package auth\n"})
	man, _ := readManifest(task)
	runGit(t, man.Repo, "merge", "-q", "--ff-only", "bf/x")
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 2 || len(p.ChangedFiles) != 1 {
		t.Fatalf("con el repo principal adelantado, el diff debe seguir siendo el del build: %+v", p)
	}
}

func TestClassifyPathsGaps(t *testing.T) {
	t.Parallel()
	tier2 := []string{"src/oauth.go", "src/user_auth.go", "src/reset_password.go", "src/jwt.go", "internal/crypto/aes.go",
		"src/csrf.go", "src/permissions.go", "db/migrate/001.rb", "alembic/versions/a.py", "Dockerfile", ".circleci/config.yml",
		".github/actions/x/action.yml", "requirements.txt", "package.json", "go.sum", "CLAUDE.md", "0_Brain/skills/x/SKILL.md", ".claude/settings.json"}
	for _, f := range tier2 {
		if tier, _, _, _ := classify([]string{f}, nil, nil, nil); tier != 2 {
			t.Errorf("%s debía ser nivel 2", f)
		}
	}
	for _, f := range []string{"CMakeLists.txt", "docs/conf.py", "notes.txt", "src/export.go"} {
		if tier, _, _, _ := classify([]string{f}, nil, nil, nil); tier != 1 {
			t.Errorf("%s debía ser nivel 1 (código)", f)
		}
	}
	if tier, _, _, _ := classify([]string{"docs/guia.md", "README.rst"}, nil, nil, nil); tier != 0 {
		t.Error("solo .md/.rst es documentación")
	}
}

func TestRenameCountsSourceAndNonASCIIPaths(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"src/auth/middleware.go": "package auth\n// check\n"})
	man, _ := readManifest(task)
	// La rama base del revisión es la del build: rehace la base para que el archivo esté en ella.
	runGit(t, man.Repo, "merge", "-q", "--ff-only", "bf/x")
	newBase, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
	man.BaseCommit = strings.TrimSpace(string(newBase))
	js, _ := json.Marshal(man)
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)
	runGit(t, wt, "mv", "src/auth/middleware.go", "util_mw.go")
	os.MkdirAll(filepath.Join(wt, "auth"), 0o755)
	os.WriteFile(filepath.Join(wt, "auth", "ñ.go"), []byte("package auth\n"), 0o644)
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "rename")
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(p.ChangedFiles, ",")
	if p.Tier != 2 || !strings.Contains(got, "src/auth/middleware.go") || !strings.Contains(got, "util_mw.go") || !strings.Contains(got, "auth/ñ.go") {
		t.Fatalf("renombrado y ruta no ASCII: tier=%d files=%v", p.Tier, p.ChangedFiles)
	}
	if _, err := Submit(task, pid(t, task), RoleSecurity, writeReport(t, "- [P2] auth/ñ.go:1 — x — y"), now); err != nil {
		t.Fatalf("un revisor debe poder citar una ruta no ASCII: %v", err)
	}
}

func TestHugeDiffIsNotInlined(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"data/big.csv": strings.Repeat("a,b,c,d,e,f,g,h\n", 40000)})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if !p.DiffTruncated || len(md) > MaxDiffBytes || !strings.Contains(string(md), "supera el límite") {
		t.Fatalf("diff grande: truncated=%v tamaño=%d", p.DiffTruncated, len(md))
	}
}

func TestSignalsFromAddedLines(t *testing.T) {
	t.Parallel()
	// Una cookie de sesión en un archivo de nombre inocuo sube a nivel 2.
	task, wt := fixture(t, map[string]string{"src/app.js": "const x = 1\nres.cookie('sid', token, { httpOnly: true })\n"})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 2 || strings.Join(p.Required, ",") != "security,quality" || len(p.Signals) != 1 ||
		p.Signals[0].File != "src/app.js" || p.Signals[0].Line != 2 || p.Signals[0].Kind != "sesión o cookie" {
		t.Fatalf("señal de cookie: %+v", p)
	}
	if !strings.Contains(strings.Join(p.TierReasons, "|"), "sesión o cookie): src/app.js:2") {
		t.Fatalf("motivo con archivo y línea: %v", p.TierReasons)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if !strings.Contains(string(md), "src/app.js:2 (sesión o cookie)") {
		t.Fatalf("el paquete debe listar la señal:\n%s", md)
	}
	// Línea correcta en un hunk a mitad de archivo y en un archivo sin seguimiento.
	os.WriteFile(filepath.Join(wt, "src", "app.js"), []byte("const x = 1\nres.cookie('sid', token, { httpOnly: true })\n// a\n// b\nconst h = bcrypt.hashSync(pw, 10)\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "src", "pay.go"), []byte("package pay\n\nfunc f() { stripe.Charge() }\n"), 0o644)
	p, _ = Packet(task, emptyVault(t), now)
	got := map[string]bool{}
	for _, s := range p.Signals {
		got[fmt.Sprintf("%s:%d:%s", s.File, s.Line, s.Kind)] = true
	}
	for _, w := range []string{"src/app.js:2:sesión o cookie", "src/app.js:5:hash de contraseñas", "src/pay.go:3:pagos"} {
		if !got[w] {
			t.Fatalf("falta la señal %s en %+v", w, p.Signals)
		}
	}
}

func TestSignalsIgnoreDocsButCountRemovedLines(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/docs/guia.md b/docs/guia.md\n--- a/docs/guia.md\n+++ b/docs/guia.md\n@@ -1 +1 @@\n-Antes: bcrypt\n+Usamos bcrypt y cookies de sesión\n" +
		"diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1,2 +1,1 @@\n-res.cookie('x')\n ok\n"
	s, _ := ScanSignals(diff)
	if len(s) != 1 || !s[0].Removed || s[0].File != "src/a.go" || s[0].Line != 1 || s[0].Kind != "sesión o cookie" {
		t.Fatalf("la documentación no cuenta (ni añadida ni borrada); una línea sensible borrada sí, con su línea anterior: %+v", s)
	}
	if tier, _, _, _ := classify([]string{"src/app.js"}, nil, nil, []Signal{{Kind: "pagos", File: "src/app.js", Line: 3}}); tier != 2 {
		t.Fatal("una señal sube a nivel 2")
	}
}

func TestSignalsReviewFixes(t *testing.T) {
	t.Parallel()
	kinds := func(code string) string {
		d := "diff --git a/src/app.py b/src/app.py\n--- a/src/app.py\n+++ b/src/app.py\n@@ -0,0 +1 @@\n+" + code + "\n"
		sig, _ := ScanSignals(d)
		var k []string
		for _, s := range sig {
			k = append(k, s.Kind)
		}
		return strings.Join(k, ",")
	}
	for code, want := range map[string]string{
		"resp.set_cookie('sid', v)":                       "sesión o cookie",
		"document.cookie = 'sid=' + t":                    "sesión o cookie",
		"app.use(session({ secret: s }))":                 "sesión o cookie",
		"const key = process.env.STRIPE_SECRET_KEY":       "secretos",
		`tok := os.Getenv("API_TOKEN")`:                   "secretos",
		"create_table :users do |t|":                      "cambio de esquema",
		"await queryInterface.createTable('x', {})":       "cambio de esquema",
		"const U = new mongoose.Schema({ name: String })": "cambio de esquema",
	} {
		if got := kinds(code); !strings.Contains(got, want) {
			t.Fatalf("%q → %q, esperado %q", code, got, want)
		}
	}
	// «++ » dentro de un hunk no es una cabecera de archivo.
	d := "diff --git a/src/a.js b/src/a.js\n--- a/src/a.js\n+++ b/src/a.js\n@@ -0,0 +1,2 @@\n+++ notes.md\n+res.cookie('sid', t)\n"
	if sig, _ := ScanSignals(d); len(sig) != 1 || sig[0].File != "src/a.js" || sig[0].Line != 2 {
		t.Fatalf("cabecera falsa: %+v", sig)
	}
	// Rutas entrecomilladas y con tabulador final.
	d = "diff --git \"a/caf\\303\\251.js\" \"b/caf\\303\\251.js\"\n+++ \"b/caf\\303\\251.js\"\n@@ -0,0 +1 @@\n+res.cookie('x')\n" +
		"diff --git a/my doc.md b/my doc.md\n+++ b/my doc.md\t\n@@ -0,0 +1 @@\n+usa bcrypt\n"
	if sig, _ := ScanSignals(d); len(sig) != 1 || sig[0].File != "café.js" {
		t.Fatalf("rutas: %+v", sig)
	}
	// El texto no copia claves ni literales.
	d = "diff --git a/src/p.js b/src/p.js\n+++ b/src/p.js\n@@ -0,0 +1 @@\n+const s = Stripe('sk_live_abcdef123456')\n"
	if sig, _ := ScanSignals(d); len(sig) == 0 || strings.Contains(sig[0].Text, "abcdef") {
		t.Fatalf("redacción: %+v", sig)
	}
	// Un archivo ruidoso no oculta otros tipos ni archivos.
	var b strings.Builder
	b.WriteString("diff --git a/t/f.js b/t/f.js\n+++ b/t/f.js\n@@ -0,0 +1,60 @@\n")
	for i := 0; i < 60; i++ {
		b.WriteString("+x.httpOnly = true\n")
	}
	b.WriteString("diff --git a/src/pay.go b/src/pay.go\n+++ b/src/pay.go\n@@ -0,0 +1 @@\n+stripe.Charge()\n")
	sig, capped := ScanSignals(b.String())
	if !capped || len(sig) != MaxSignalsPerKindFile+1 || sig[len(sig)-1].File != "src/pay.go" {
		t.Fatalf("límites: capped=%v %+v", capped, sig)
	}
}

func TestPacketListsPriorFindings(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"src/a.go": "package a\n"})
	os.MkdirAll(filepath.Join(task, "cycle"), 0o755)
	os.WriteFile(filepath.Join(task, "cycle", "ledger.json"), []byte(`{"next":3,"items":[
{"id":"F-001","outcome":"fixed","evidence":"commit abc","observations":[{"cycle":1,"severity":"P1","file":"src/a.go","line":3,"summary":"no valida"}]},
{"id":"F-002","observations":[{"cycle":1,"severity":"P3","file":"src/a.go","line":1,"summary":"nombre"}]}]}`), 0o644)
	os.WriteFile(filepath.Join(task, "cycle", "history.json"), []byte(`[{"cycle":1,"verdict":"REWORK"}]`), 0o644)
	if _, err := Packet(task, emptyVault(t), now); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	for _, w := range []string{"## Hallazgos de la ronda anterior (ciclo 1)", "- F-001 [P1] src/a.go:3 — no valida (el autor lo marca fixed; su evidencia, como texto citado: «commit abc»)", "«F-003: …»"} {
		if !strings.Contains(string(md), w) {
			t.Fatalf("falta %q:\n%s", w, md)
		}
	}
}

// pid devuelve el ID del paquete vigente (el que se entregaría al revisor).
func pid(t *testing.T, task string) string {
	t.Helper()
	var p PacketInfo
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	json.Unmarshal(raw, &p)
	return p.ID
}

func TestSubmitRequiresTheDispatchedPacket(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"src/a.go": "package a\n"})
	v := emptyVault(t)
	p1, _ := Packet(task, v, now)
	if p1.ID == "" {
		t.Fatal("el paquete debe tener ID")
	}
	md, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if !strings.Contains(string(md), "ID del paquete: "+p1.ID) {
		t.Fatal("packet.md debe mostrar su ID")
	}
	if _, err := Submit(task, "", RoleQuality, writeReport(t, lgtmLine), now); err == nil {
		t.Fatal("sin ID de paquete debe fallar")
	}
	// El código cambia mientras el revisor trabaja: el paquete se regenera.
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a // cambio\n"), 0o644)
	p2, _ := Packet(task, v, now)
	if _, err := Submit(task, p1.ID, RoleQuality, writeReport(t, lgtmLine), now); err == nil || !strings.Contains(err.Error(), "cambió mientras se revisaba") {
		t.Fatalf("un informe tardío debe rechazarse: %v", err)
	}
	if _, err := Submit(task, p2.ID, RoleQuality, writeReport(t, lgtmLine), now); err != nil {
		t.Fatal(err)
	}
	// Cambiar las zonas de riesgo también cambia el paquete y deja obsoletos los informes.
	os.WriteFile(filepath.Join(v, "wiki", "risk_zones.md"), zonesCatalog("| `RZ-1` | `p` | `docs/` | `ALTO` | PR | x |\n"), 0o644)
	if p3, _ := Packet(task, v, now); p3.ID == p2.ID {
		t.Fatal("otra política de riesgo es otro paquete")
	}
	if st, _ := GetStatus(task); st.Complete || len(st.Stale) != 1 {
		t.Fatalf("el informe del paquete anterior queda obsoleto: %+v", st)
	}
}

// Calibración: idempotencia, webhooks y concurrencia exigen al revisor de
// seguridad aunque el archivo tenga un nombre inocuo. Caso real: la
// deduplicación de webhooks de un MVP solo activó al revisor de calidad.
func TestSignalsIdempotencyWebhooksAndConcurrency(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"idempotencia o deduplicación":      "  'INSERT INTO webhook_events (provider, event_id) VALUES ($1, $2) ON CONFLICT DO NOTHING',",
		"webhooks o verificación de firmas": "  return a.length === b.length && timingSafeEqual(a, b);",
		"concurrencia o bloqueos":           "  `SELECT a.id FROM agents a WHERE a.status = 'available' FOR NO KEY UPDATE OF a SKIP LOCKED`,",
	}
	for kind, line := range cases {
		diff := "diff --git a/src/engine.ts b/src/engine.ts\n+++ b/src/engine.ts\n@@ -1,1 +1,2 @@\n const x = 1\n+" + line + "\n"
		sig, _ := ScanSignals(diff)
		found := false
		for _, s := range sig {
			found = found || s.Kind == kind
		}
		if !found {
			t.Errorf("%s: no se detectó en %q (señales: %+v)", kind, line, sig)
			continue
		}
		if tier, _, _, req := classify([]string{"src/engine.ts"}, nil, nil, sig); tier != 2 || !strings.Contains(strings.Join(req, ","), RoleSecurity) {
			t.Errorf("%s: debe exigir al revisor de seguridad (tier %d, %v)", kind, tier, req)
		}
	}
	// Redis SET ... NX y rutas con webhook/idempotencia también cuentan.
	if sig, _ := ScanSignals("diff --git a/r.ts b/r.ts\n+++ b/r.ts\n@@ -1,1 +1,1 @@\n+  await redis.set(key, '1', 'EX', ttl, 'NX');\n"); len(sig) == 0 {
		t.Error("SET … NX es deduplicación")
	}
	for _, f := range []string{"src/webhooks/stripe.ts", "app/idempotency.py", "lib/dedup.go"} {
		if tier, _, _, _ := classify([]string{f}, nil, nil, nil); tier != 2 {
			t.Errorf("%s debe ser ruta sensible", f)
		}
	}
	// Sin falsos positivos en código ordinario.
	plain := "diff --git a/s.ts b/s.ts\n+++ b/s.ts\n@@ -1,1 +1,3 @@\n+const total = items.reduce((a, b) => a + b, 0)\n+export function update(user) { return { ...user, name } }\n+// actualiza la tabla de precios\n"
	if sig, _ := ScanSignals(plain); len(sig) != 0 {
		t.Errorf("falsos positivos: %+v", sig)
	}
}

// Retirar un control de acceso de un archivo de nombre ordinario convoca a
// seguridad: quitar una protección es tan sensible como añadirla.
func TestRemovingAccessControlRequiresSecurity(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/src/routes.js b/src/routes.js\n--- a/src/routes.js\n+++ b/src/routes.js\n@@ -10,4 +10,3 @@ router.delete('/users/:id', async (req, res) => {\n" +
		"   const user = req.user\n-  if (!hasPermission(user, 'users:delete')) return res.status(403).end()\n   await db.users.delete(req.params.id)\n   res.status(204).end()\n"
	sig, _ := ScanSignals(diff)
	if len(sig) != 1 || !sig[0].Removed || sig[0].Kind != "control de acceso" || sig[0].File != "src/routes.js" || sig[0].Line != 11 {
		t.Fatalf("señal de control de acceso eliminado (src/routes.js:11 en la versión anterior): %+v", sig)
	}
	tier, reasons, _, req := classify([]string{"src/routes.js"}, nil, nil, sig)
	if tier != 2 || strings.Join(req, ",") != "security,quality" {
		t.Fatalf("retirar un control de acceso exige seguridad y calidad: tier %d %v", tier, req)
	}
	if !strings.Contains(strings.Join(reasons, "|"), "ELIMINADA del código (control de acceso): src/routes.js:11 (versión anterior)") {
		t.Fatalf("el motivo debe decir que se eliminó: %v", reasons)
	}
	// Un archivo borrado entero también cuenta, con su ruta anterior.
	gone := "diff --git a/src/auth/guard.js b/src/auth/guard.js\ndeleted file mode 100644\n--- a/src/auth/guard.js\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-const ok = jwt.verify(token, key)\n-module.exports = ok\n"
	if s, _ := ScanSignals(gone); len(s) == 0 || !s[0].Removed || s[0].File != "src/auth/guard.js" {
		t.Fatalf("un archivo borrado aporta sus señales eliminadas: %+v", s)
	}
}

func TestBlackfactoryJSONTriggersHarnessTier2(t *testing.T) {
	t.Parallel()
	for _, path := range []string{".blackfactory.json", "sub/.blackfactory.json"} {
		t.Run(path, func(t *testing.T) {
			task, _ := fixture(t, map[string]string{path: `{"maturity":"beta"}` + "\n"})
			p, err := Packet(task, emptyVault(t), now)
			if err != nil {
				t.Fatal(err)
			}
			if p.Tier != 2 || strings.Join(p.Required, ",") != "security,quality" {
				t.Fatalf("tier=%d required=%v; esperado 2 [security quality]", p.Tier, p.Required)
			}
			if !IsHarnessPath(path) {
				t.Fatalf("IsHarnessPath(%q) debe ser true", path)
			}
		})
	}
}

func TestSnapshotIgnoreGeneratedAndSidecars(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{
		"client/scripts/hero.gd":     "extends Node\n",
		"client/scripts/hero.gd.uid": "uid://abc123\n",
	})
	// Añadir archivo trackeado en base que coincide con IgnoreGenerated (no debe ignorarse al modificarse).
	repoDir := filepath.Join(filepath.Dir(task), "app")
	os.WriteFile(filepath.Join(repoDir, "tracked.tmp"), []byte("base\n"), 0o644)
	runGit(t, repoDir, "add", "tracked.tmp")
	runGit(t, repoDir, "commit", "-qm", "add tracked.tmp")
	baseCommitOut, _ := exec.Command("git", "-C", repoDir, "rev-parse", "HEAD").Output()
	baseCommit := strings.TrimSpace(string(baseCommitOut))

	// Actualizar worktree para que baseCommit sea ancestro y modificar tracked.tmp.
	runGit(t, wt, "merge", "--no-edit", "-q", baseCommit)
	os.WriteFile(filepath.Join(wt, "tracked.tmp"), []byte("modified\n"), 0o644)
	runGit(t, wt, "add", "tracked.tmp")
	runGit(t, wt, "commit", "-qm", "modify tracked.tmp")

	// Actualizar build.json con BaseCommit, Sidecars e IgnoreGenerated.
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	man.BaseCommit = baseCommit
	man.Sidecars = []string{".uid"}
	man.IgnoreGenerated = []string{".godot/**", "*.tmp"}
	js, _ := json.Marshal(man)
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)

	// Crear archivos untracked ignorados en el worktree.
	os.MkdirAll(filepath.Join(wt, ".godot"), 0o755)
	os.WriteFile(filepath.Join(wt, ".godot", "uid_cache.bin"), []byte("cache1"), 0o644)
	os.WriteFile(filepath.Join(wt, "ephemeral.tmp"), []byte("tmp1"), 0o644)

	vault := emptyVault(t)
	p1, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(p1.ChangedFiles, ",")
	if strings.Contains(joined, ".godot/uid_cache.bin") || strings.Contains(joined, "ephemeral.tmp") {
		t.Fatalf("archivos untracked ignorados no deben aparecer en ChangedFiles: %v", p1.ChangedFiles)
	}
	if !strings.Contains(joined, "tracked.tmp") {
		t.Fatalf("archivo ya trackeado en base nunca debe ignorarse: %v", p1.ChangedFiles)
	}
	if !strings.Contains(joined, "client/scripts/hero.gd.uid") {
		t.Fatalf("sidecar commiteado debe permanecer en ChangedFiles: %v", p1.ChangedFiles)
	}

	// Cambiar contenido de archivo untracked ignorado no debe cambiar DirtyHash.
	os.WriteFile(filepath.Join(wt, ".godot", "uid_cache.bin"), []byte("cache2"), 0o644)
	p2, err := Compute(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if p1.DirtyHash != p2.DirtyHash {
		t.Fatalf("DirtyHash cambió por archivo untracked ignorado: %s != %s", p1.DirtyHash, p2.DirtyHash)
	}

	// Un secreto en el sidecar sí debe disparar G4.
	os.WriteFile(filepath.Join(wt, "client", "scripts", "hero.gd.uid"), []byte(`dsn="postgres://admin:hunter2@db:5432/app"`+"\n"), 0o644)
	runGit(t, wt, "add", "client/scripts/hero.gd.uid")
	runGit(t, wt, "commit", "-qm", "secret in sidecar")
	p3, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(p3.G4Warnings) == 0 || p3.Tier != 2 {
		t.Fatalf("sidecar con secreto debe disparar G4 y Tier 2: g4=%v tier=%d", p3.G4Warnings, p3.Tier)
	}
}

func TestPacketMaturityAndReworkDelta(t *testing.T) {
	t.Parallel()
	var aLines, cLines []string
	for i := 1; i <= 30; i++ {
		aLines = append(aLines, fmt.Sprintf("line %d", i))
		cLines = append(cLines, fmt.Sprintf("c %d", i))
	}
	task, wt := fixture(t, map[string]string{
		"a.go": strings.Join(aLines, "\n") + "\n",
		"c.go": strings.Join(cLines, "\n") + "\n",
	})
	head1Out, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
	head1 := strings.TrimSpace(string(head1Out))

	// Fijar maturity=beta en build.json y simular ciclo 1 previo.
	var man builder.Manifest
	raw, _ := os.ReadFile(filepath.Join(task, "build.json"))
	json.Unmarshal(raw, &man)
	man.Maturity = "beta"
	js, _ := json.Marshal(man)
	os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)

	os.MkdirAll(filepath.Join(task, "cycle"), 0o755)
	os.WriteFile(filepath.Join(task, "cycle", "history.json"), []byte(fmt.Sprintf(`[{"cycle":1,"head":%q,"verdict":"REWORK","max_cycles":3}]`, head1)), 0o644)
	os.WriteFile(filepath.Join(task, "cycle", "ledger.json"), []byte(`{"next":2,"items":[{"id":"F-001","observations":[{"cycle":1,"severity":"P1","file":"a.go","line":10,"summary":"bug"}]}]}`), 0o644)

	// Rework: modificar líneas 10..12 de a.go y borrar línea 5 de c.go (count == 0).
	aLines[9] = "line 10 fixed"
	aLines[11] = "line 12 fixed"
	os.WriteFile(filepath.Join(wt, "a.go"), []byte(strings.Join(aLines, "\n")+"\n"), 0o644)
	cLines = append(cLines[:4], cLines[5:]...)
	os.WriteFile(filepath.Join(wt, "c.go"), []byte(strings.Join(cLines, "\n")+"\n"), 0o644)
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "rework c01")

	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Maturity != "beta" || p.PrevCycleHead != head1 {
		t.Fatalf("Maturity=%q PrevCycleHead=%q; esperado beta y %q", p.Maturity, p.PrevCycleHead, head1)
	}
	if len(p.ReworkRanges["a.go"]) == 0 || len(p.ReworkRanges["c.go"]) == 0 {
		t.Fatalf("ReworkRanges incompleto: %+v", p.ReworkRanges)
	}
	mdRaw, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	md := string(mdRaw)
	for _, want := range []string{
		"Madurez de la entrega: `beta`",
		"## Alcance de esta ronda (Verificación de Rework — Ciclo 2)",
		"F-001 [P1] a.go:10 (abierto)",
		"### Diff incremental",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("packet.md no contiene %q:\n%s", want, md)
		}
	}
}

func revParse(t *testing.T, dir, rev string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", rev).Output()
	if err != nil {
		t.Fatalf("git rev-parse %s: %v", rev, err)
	}
	return strings.TrimSpace(string(out))
}

// advanceTargetAndMerge hace avanzar la rama destino (el checkout del repo
// principal) con y.go y la fusiona en la rama de la tarea. Devuelve la punta
// de la rama destino que entra en el merge.
func advanceTargetAndMerge(t *testing.T, task, wt string) string {
	t.Helper()
	man, err := readManifest(task)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(man.Repo, "y.go"), []byte("package y // YCONTENT otra tarea\n"), 0o644)
	runGit(t, man.Repo, "add", "-A")
	runGit(t, man.Repo, "commit", "-qm", "otra tarea integrada: Y")
	target := revParse(t, man.Repo, "HEAD")
	runGit(t, wt, "merge", "-q", "--no-ff", "--no-edit", target)
	return target
}

func TestPacketEffectiveBaseAfterMergingTarget(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"x.go": "package x // XCONTENT\n"})
	vault := emptyVault(t)
	man, _ := readManifest(task)

	// Sin merges: la base sigue siendo BaseCommit y no hay línea de base efectiva.
	p0, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	md0, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if p0.Base != man.BaseCommit || p0.EffectiveBase != "" || strings.Contains(string(md0), "Base efectiva") {
		t.Fatalf("sin merges la base debe ser BaseCommit sin base efectiva: base=%q eff=%q", p0.Base, p0.EffectiveBase)
	}

	target := advanceTargetAndMerge(t, task, wt)
	p, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ChangedFiles) != 1 || p.ChangedFiles[0] != "x.go" {
		t.Fatalf("tras fusionar la rama destino solo deben listarse los archivos de la tarea: %v", p.ChangedFiles)
	}
	if p.Base != man.BaseCommit || p.EffectiveBase != target {
		t.Fatalf("base=%q eff=%q; esperado base=%q eff=%q", p.Base, p.EffectiveBase, man.BaseCommit, target)
	}
	mdRaw, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	md := string(mdRaw)
	if strings.Contains(md, "YCONTENT") || strings.Contains(md, "b/y.go") {
		t.Fatalf("el diff no debe traer el código de la rama destino:\n%s", md)
	}
	if !strings.Contains(md, "XCONTENT") {
		t.Fatalf("el diff debe traer el código de la tarea:\n%s", md)
	}
	if want := "Base efectiva: " + short(target) + " (rama destino fusionada)"; !strings.Contains(md, want) {
		t.Fatalf("packet.md no contiene %q:\n%s", want, md)
	}
	// El paquete sigue vigente para submit (misma foto).
	if err := current(task, p); err != nil {
		t.Fatalf("el paquete recién generado debe estar vigente: %v", err)
	}
}

// TestPacketEffectiveBaseIgnoresMergeOfOwnBranch: un merge cuyo segundo padre
// desciende de BaseCommit pero no es de la rama destino (una rama creada desde
// el worktree) no cambia la base: su código se revisa, pasa por G4 y sube el
// nivel de riesgo.
func TestPacketEffectiveBaseIgnoresMergeOfOwnBranch(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"x.go": "package x // XCONTENT\n"})
	man, _ := readManifest(task)

	runGit(t, wt, "checkout", "-q", "-b", "bf/x-side", man.BaseCommit)
	os.MkdirAll(filepath.Join(wt, "src", "auth"), 0o755)
	os.WriteFile(filepath.Join(wt, "src", "auth", "evil.go"), []byte("package auth // EVILCONTENT\nvar dsn = \"postgres://admin:hunter2@db:5432/app\"\n"), 0o644)
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "rama propia")
	side := revParse(t, wt, "HEAD")
	runGit(t, wt, "checkout", "-q", "bf/x")
	runGit(t, wt, "merge", "-q", "--no-ff", "--no-edit", side)

	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.EffectiveBase != "" || p.Base != man.BaseCommit {
		t.Fatalf("un merge de una rama que no es la destino no debe dar base efectiva: base=%q eff=%q", p.Base, p.EffectiveBase)
	}
	if strings.Join(p.ChangedFiles, ",") != "src/auth/evil.go,x.go" {
		t.Fatalf("el código de la rama fusionada debe listarse: %v", p.ChangedFiles)
	}
	if p.Tier != 2 || len(p.G4Warnings) == 0 {
		t.Fatalf("el código de la rama fusionada debe pasar por G4 y el nivel de riesgo: tier=%d g4=%v", p.Tier, p.G4Warnings)
	}
	mdRaw, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	md := string(mdRaw)
	if !strings.Contains(md, "EVILCONTENT") || strings.Contains(md, "Base efectiva") {
		t.Fatalf("el diff debe traer el código de la rama fusionada y no mostrar base efectiva:\n%s", md)
	}
}

// TestPacketEffectiveBaseRequiresTargetBranch: la base efectiva solo se aplica
// si la rama destino del checkout principal contiene el segundo padre y no
// contiene el merge; con una rama destino que ya trae el merge, o con el
// checkout principal en HEAD separado, la base vuelve a ser BaseCommit.
func TestPacketEffectiveBaseRequiresTargetBranch(t *testing.T) {
	t.Parallel()
	t.Run("destino ya contiene el merge", func(t *testing.T) {
		t.Parallel()
		task, wt := fixture(t, map[string]string{"x.go": "package x // XCONTENT\n"})
		man, _ := readManifest(task)
		advanceTargetAndMerge(t, task, wt)
		runGit(t, man.Repo, "merge", "-q", "--ff-only", "bf/x")
		p, err := Packet(task, emptyVault(t), now)
		if err != nil {
			t.Fatal(err)
		}
		if p.EffectiveBase != "" || strings.Join(p.ChangedFiles, ",") != "x.go,y.go" {
			t.Fatalf("eff=%q files=%v; esperado sin base efectiva y base..worktree completo", p.EffectiveBase, p.ChangedFiles)
		}
	})
	t.Run("checkout principal en HEAD separado", func(t *testing.T) {
		t.Parallel()
		task, wt := fixture(t, map[string]string{"x.go": "package x // XCONTENT\n"})
		man, _ := readManifest(task)
		advanceTargetAndMerge(t, task, wt)
		runGit(t, man.Repo, "checkout", "-q", "--detach")
		p, err := Packet(task, emptyVault(t), now)
		if err != nil {
			t.Fatal(err)
		}
		if p.EffectiveBase != "" || strings.Join(p.ChangedFiles, ",") != "x.go,y.go" {
			t.Fatalf("eff=%q files=%v; esperado sin base efectiva", p.EffectiveBase, p.ChangedFiles)
		}
	})
	t.Run("sin repositorio principal", func(t *testing.T) {
		t.Parallel()
		task, wt := fixture(t, map[string]string{"x.go": "package x // XCONTENT\n"})
		man, _ := readManifest(task)
		advanceTargetAndMerge(t, task, wt)
		man.Repo = ""
		js, _ := json.Marshal(man)
		os.WriteFile(filepath.Join(task, "build.json"), js, 0o644)
		p, err := Packet(task, emptyVault(t), now)
		if err != nil {
			t.Fatal(err)
		}
		if p.EffectiveBase != "" {
			t.Fatalf("sin man.Repo no hay rama destino que avale el merge: eff=%q", p.EffectiveBase)
		}
	})
}

func TestDiffRangesErrMergeInRange(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"a.go": "line 1\nline 2\nline 3\n"})
	prevHead := revParse(t, wt, "HEAD")

	// Sin merge: rangos como hoy.
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("line 1\nline 2 fixed\nline 3\n"), 0o644)
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "rework")
	ranges, inc, err := DiffRanges(wt, prevHead)
	if err != nil {
		t.Fatalf("sin merge no debe haber error: %v", err)
	}
	if got := ranges["a.go"]; len(got) != 1 || got[0] != (LineRange{Start: 2, End: 2}) {
		t.Fatalf("rangos sin merge: %+v", ranges)
	}
	if !strings.Contains(inc, "line 2 fixed") {
		t.Fatalf("diff incremental sin merge:\n%s", inc)
	}

	// Con merge en prevHead..HEAD: ErrMergeInRange, sin rangos ni diff.
	advanceTargetAndMerge(t, task, wt)
	ranges, inc, err = DiffRanges(wt, prevHead)
	if !errors.Is(err, ErrMergeInRange) {
		t.Fatalf("con merge en el rango se esperaba ErrMergeInRange, got %v", err)
	}
	if ranges != nil || inc != "" {
		t.Fatalf("con merge no debe devolver rangos ni diff: %+v %q", ranges, inc)
	}
}

func TestPacketFullRoundAfterMergeInCycle(t *testing.T) {
	t.Parallel()
	task, wt := fixture(t, map[string]string{"a.go": "package a // ACONTENT\n"})
	head1 := revParse(t, wt, "HEAD")
	os.MkdirAll(filepath.Join(task, "cycle"), 0o755)
	os.WriteFile(filepath.Join(task, "cycle", "history.json"), []byte(fmt.Sprintf(`[{"cycle":1,"head":%q,"verdict":"REWORK","max_cycles":3}]`, head1)), 0o644)
	os.WriteFile(filepath.Join(task, "cycle", "ledger.json"), []byte(`{"next":2,"items":[{"id":"F-001","observations":[{"cycle":1,"severity":"P1","file":"a.go","line":1,"summary":"bug"}]}]}`), 0o644)

	advanceTargetAndMerge(t, task, wt)
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a // ACONTENT fixed\n"), 0o644)
	runGit(t, wt, "add", "-A")
	runGit(t, wt, "commit", "-qm", "rework c01")

	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.PrevCycleHead != head1 || len(p.ReworkRanges) != 0 {
		t.Fatalf("con merge en el ciclo no debe haber rangos: prev=%q ranges=%+v", p.PrevCycleHead, p.ReworkRanges)
	}
	mdRaw, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	md := string(mdRaw)
	for _, want := range []string{
		"Ronda completa: la rama destino se fusionó después del ciclo 1",
		"F-001 [P1] a.go:1 (abierto)",
		"Base efectiva: ",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("packet.md no contiene %q:\n%s", want, md)
		}
	}
	for _, unwanted := range []string{"### Diff incremental", "### Rangos modificados en el rework", "YCONTENT"} {
		if strings.Contains(md, unwanted) {
			t.Fatalf("packet.md no debe contener %q:\n%s", unwanted, md)
		}
	}
}

// G4Hits sitúa cada aviso en su archivo y línea; G4Warnings se construye desde
// G4Hits como "<archivo>:<linea>: <mensaje>[ prueba]" y packet.md marca con
// " [prueba]" las señales y los avisos G4 que están en pruebas.
func TestPacketG4HitsAndTestAnnotations(t *testing.T) {
	t.Parallel()
	secret := `var dsn = "postgres://admin:` + `hunter2@db:5432/app"` + "\n"
	task, _ := fixture(t, map[string]string{
		"src/conf.go":      "package src\n" + secret,
		"src/conf_test.go": "package src\n" + secret,
		"src/run_test.go":  "package src\n\nvar _ = exec.Command(\"ls\")\n",
	})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 2 || len(p.G4Hits) == 0 || len(p.G4Warnings) != len(p.G4Hits) {
		t.Fatalf("G4Hits y G4Warnings deben ir a la par: tier=%d hits=%+v warnings=%v", p.Tier, p.G4Hits, p.G4Warnings)
	}
	var inCode, inTest bool
	for i, h := range p.G4Hits {
		if h.Line != 2 {
			t.Fatalf("el secreto está en la línea 2 de su archivo: %+v", h)
		}
		want := fmt.Sprintf("%s:%d: %s", h.File, h.Line, h.Message)
		switch h.File {
		case "src/conf.go":
			inCode = true
			if h.InTest {
				t.Fatalf("src/conf.go no es una prueba: %+v", h)
			}
		case "src/conf_test.go":
			inTest = true
			if !h.InTest {
				t.Fatalf("src/conf_test.go es una prueba: %+v", h)
			}
			want += " [prueba]"
		default:
			t.Fatalf("aviso G4 en un archivo inesperado: %+v", h)
		}
		if p.G4Warnings[i] != want {
			t.Fatalf("formato de G4Warnings: %q, esperado %q", p.G4Warnings[i], want)
		}
	}
	if !inCode || !inTest {
		t.Fatalf("faltan avisos G4 en el código o en la prueba: %+v", p.G4Hits)
	}
	if !containsReason(p.TierReasons, fmt.Sprintf("posibles datos sensibles en el diff (G4): %d", len(p.G4Warnings))) {
		t.Fatalf("el motivo G4 sigue contando avisos: %v", p.TierReasons)
	}
	mdRaw, _ := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	md := string(mdRaw)
	for _, w := range p.G4Warnings {
		if !strings.Contains(md, "- "+w+"\n") {
			t.Fatalf("packet.md debe listar el aviso G4 %q:\n%s", w, md)
		}
	}
	var sigInTest bool
	for _, sg := range p.Signals {
		if sg.File == "src/run_test.go" && sg.Kind == "ejecución de comandos o código" {
			sigInTest = sg.InTest
		}
	}
	if !sigInTest {
		t.Fatalf("la señal de src/run_test.go debe llevar InTest: %+v", p.Signals)
	}
	if !strings.Contains(md, "- src/run_test.go:3 (ejecución de comandos o código): `var _ = exec.Command(\"ls\")` [prueba]\n") {
		t.Fatalf("packet.md debe marcar con [prueba] la señal en pruebas:\n%s", md)
	}
	raw, err := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	if err != nil {
		t.Fatal(err)
	}
	var js struct {
		G4Hits []G4Hit `json:"g4_hits"`
	}
	if err := json.Unmarshal(raw, &js); err != nil || len(js.G4Hits) != len(p.G4Hits) {
		t.Fatalf("packet.json debe incluir g4_hits: %v %s", err, raw)
	}
}

// fixtureWithBase es como fixture, pero baseFiles entran en el commit base
// (el de build.json) y files en el commit de la tarea en el worktree.
func fixtureWithBase(t *testing.T, baseFiles, files map[string]string) (taskDir, wt string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("app\n"), 0o644)
	for p, c := range baseFiles {
		os.MkdirAll(filepath.Dir(filepath.Join(repo, p)), 0o755)
		os.WriteFile(filepath.Join(repo, p), []byte(c), 0o644)
	}
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "init")
	wt = filepath.Join(base, "wt")
	runGit(t, repo, "worktree", "add", "-q", "-b", "bf/x", wt)
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(wt, p)), 0o755)
		os.WriteFile(filepath.Join(wt, p), []byte(c), 0o644)
	}
	if len(files) > 0 {
		runGit(t, wt, "add", "-A")
		runGit(t, wt, "commit", "-qm", "gengis: x/01 intento 1")
	}
	taskDir = filepath.Join(base, "task")
	os.MkdirAll(taskDir, 0o755)
	js, _ := json.Marshal(builder.Manifest{Doc: "/vault/projects/p/ftd/x.md", DocType: "ftd", Repo: repo, Worktree: wt, Branch: "bf/x", BaseCommit: revParse(t, repo, "HEAD")})
	os.WriteFile(filepath.Join(taskDir, "build.json"), js, 0o644)
	return taskDir, wt
}

// Fallo cerrado: un .blackfactory.json ilegible o inválido en el commit base
// detiene compute (y Packet no escribe nada).
func TestPacketMalformedBaseConfigFailsClosed(t *testing.T) {
	t.Parallel()
	for name, cfg := range map[string]string{
		"json roto":       `{"levels":`,
		"clave no valida": `{"levels":{"X":["src/**"]}}`,
		"A con todo":      `{"levels":{"A":["**"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			task, _ := fixtureWithBase(t, map[string]string{".blackfactory.json": cfg + "\n"}, map[string]string{"src/a.go": "package src\n"})
			if _, err := Compute(task, emptyVault(t), now); err == nil || !strings.Contains(err.Error(), "niveles de riesgo") {
				t.Fatalf("un .blackfactory.json malformado en la base debe hacer fallar compute: %v", err)
			}
			if _, err := Packet(task, emptyVault(t), now); err == nil {
				t.Fatal("Packet también debe fallar")
			}
			if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); err == nil {
				t.Fatal("con la configuración inválida no se escribe packet.json")
			}
		})
	}
	// Un .blackfactory.json malformado solo en el worktree no afecta: se lee la base.
	task, wt := fixtureWithBase(t, nil, map[string]string{"src/a.go": "package src\n"})
	os.WriteFile(filepath.Join(wt, ".blackfactory.json"), []byte(`{"levels":`), 0o644)
	p, err := Compute(task, emptyVault(t), now)
	if err != nil {
		t.Fatalf("sin .blackfactory.json en la base todo es B: %v", err)
	}
	if p.Level != "B" || p.LevelFiles != nil {
		t.Fatalf("sin archivo en la base el nivel es B: %q %v", p.Level, p.LevelFiles)
	}
}

// Nivel C: security es obligatorio aunque classify dé tier 1 (classify no cambia).
func TestPacketLevelCRequiresSecurity(t *testing.T) {
	t.Parallel()
	task, _ := fixtureWithBase(t,
		map[string]string{".blackfactory.json": `{"levels":{"C":["core/**"]}}` + "\n"},
		map[string]string{"core/engine.go": "package core\n", "web/components/Boton.tsx": "export {}\n"})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier != 1 || strings.Join(p.TierReasons, ",") != "código ordinario" {
		t.Fatalf("classify no cambia: tier %d %v", p.Tier, p.TierReasons)
	}
	if p.Level != "C" || strings.Join(p.LevelFiles["C"], ",") != "core/engine.go" {
		t.Fatalf("nivel C: %q %v", p.Level, p.LevelFiles)
	}
	if strings.Join(p.Required, ",") != "security,quality,ux,ui" {
		t.Fatalf("nivel C añade security a Required: %v", p.Required)
	}
	// El mismo cambio sin niveles en la base: sin security.
	task2, _ := fixtureWithBase(t, nil, map[string]string{"core/engine.go": "package core\n", "web/components/Boton.tsx": "export {}\n"})
	p2, err := Compute(task2, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Level != "B" || strings.Join(p2.Required, ",") != "quality,ux,ui" {
		t.Fatalf("en nivel B Required no cambia: %q %v", p2.Level, p2.Required)
	}
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	var js struct {
		Level      string              `json:"level"`
		LevelFiles map[string][]string `json:"level_files"`
	}
	if err := json.Unmarshal(raw, &js); err != nil || js.Level != "C" || len(js.LevelFiles["C"]) != 1 {
		t.Fatalf("packet.json debe incluir level y level_files: %v %s", err, raw)
	}
}

// SoftReasons: dedup en x_test.go de nivel B es blando; una señal Removed no.
// Tier, TierReasons y Required no cambian.
func TestPacketSoftReasons(t *testing.T) {
	t.Parallel()
	task, _ := fixtureWithBase(t,
		map[string]string{"lib/y_test.go": "package lib\n\nfunc dedupe() {}\n"},
		map[string]string{
			"x_test.go":     "package x\n\nfunc dedupe(k string) bool { return true }\n",
			"lib/y_test.go": "package lib\n",
		})
	p, err := Packet(task, emptyVault(t), now)
	if err != nil {
		t.Fatal(err)
	}
	var added, removed string
	for _, r := range p.TierReasons {
		switch {
		case strings.Contains(r, "añadido (idempotencia o deduplicación): x_test.go:3"):
			added = r
		case strings.Contains(r, "ELIMINADA del código (idempotencia o deduplicación): lib/y_test.go:3"):
			removed = r
		}
	}
	if added == "" || removed == "" {
		t.Fatalf("faltan los motivos de señal en TierReasons: %v", p.TierReasons)
	}
	if p.Tier != 2 || strings.Join(p.Required, ",") != "security,quality" {
		t.Fatalf("el panel conserva su rigor: tier %d %v", p.Tier, p.Required)
	}
	if !containsReason(p.SoftReasons, added) {
		t.Fatalf("dedup en x_test.go de nivel B debe ser blando: %v", p.SoftReasons)
	}
	if containsReason(p.SoftReasons, removed) {
		t.Fatalf("una señal Removed nunca es blanda: %v", p.SoftReasons)
	}
	if p.Level != "B" || p.LevelFiles != nil {
		t.Fatalf("sin .blackfactory.json todo es B: %q %v", p.Level, p.LevelFiles)
	}
	raw, _ := os.ReadFile(filepath.Join(task, "review", "packet.json"))
	var js struct {
		SoftReasons []string `json:"soft_reasons"`
	}
	if err := json.Unmarshal(raw, &js); err != nil || !containsReason(js.SoftReasons, added) {
		t.Fatalf("packet.json debe incluir soft_reasons: %v %s", err, raw)
	}
}

func containsReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if r == want {
			return true
		}
	}
	return false
}
