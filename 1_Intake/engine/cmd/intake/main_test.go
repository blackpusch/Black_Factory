package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	intake "blackfactory/intake"
)

var fixedNow = func() time.Time { return time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC) }

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut, fixedNow)
	return code, out.String(), errOut.String()
}

func setFields(t *testing.T, path string, kv map[string]string, decisions ...string) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	var keys []string
	for k := range kv {
		keys = append(keys, k)
	}
	s, err := intake.SetFrontmatter(string(raw), keys, kv)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range decisions {
		s = strings.Replace(s, intake.SectionDecision+"\n", intake.SectionDecision+"\n- "+d+"\n", 1)
	}
	os.WriteFile(path, []byte(s), 0o644)
}

func TestCLI_NewValidateTriageLifecycle(t *testing.T) {
	dir := t.TempDir()
	vault := t.TempDir()
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"),
		[]byte("# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n| `RZ-010` | `bf` | `src/export/` | `ALTO` | PR | x |\n"), 0o644)

	// new desde archivo
	req := filepath.Join(t.TempDir(), "peticion.md")
	os.WriteFile(req, []byte("Permite exportar pedidos por organización\n"), 0o644)
	code, out, errOut := runCLI(t, "new", "--title", "Export por organización", "--from-file", req, "--dir", dir)
	if code != exitOK {
		t.Fatalf("new: code=%d err=%s", code, errOut)
	}
	path := strings.TrimSpace(out)

	// Borrador sin campos del agente: validate y triage lo rechazan.
	if code, _, _ := runCLI(t, "validate", path); code != exitError {
		t.Fatalf("validate de un borrador vacío debía fallar, code=%d", code)
	}
	if code, _, _ := runCLI(t, "triage", path); code != exitError {
		t.Fatalf("triage de un borrador vacío debía fallar, code=%d", code)
	}

	setFields(t, path, map[string]string{
		"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true",
		"affected_paths": "[src/export/orders.go, src/ui/menu.go]",
	}, "Qué pedidos ve cada rol — condiciona: la consulta del export", "Columnas del archivo según el rol — condiciona: las pruebas de aceptación")

	if code, out, _ := runCLI(t, "validate", path, "--json"); code != exitOK || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("validate: code=%d out=%s", code, out)
	}
	code, out, errOut = runCLI(t, "triage", "--vault", vault, path)
	if code != exitOK || !strings.Contains(out, "ASDD") || !strings.Contains(out, "RZ-010") {
		t.Fatalf("triage: code=%d out=%s err=%s", code, out, errOut)
	}

	raw, _ := os.ReadFile(path)
	s := string(raw)
	for _, want := range []string{"status: triaged", "lane: ASDD", "risk_zones: [RZ-010]", `triaged_at: "2026-11-26T12:00:00Z"`, "- Qué pedidos ve cada rol"} {
		if !strings.Contains(s, want) {
			t.Fatalf("falta %q en el WorkItem triado:\n%s", want, s)
		}
	}
	// El archivo triado sigue siendo un WorkItem válido y re-triable (idempotente).
	if code, _, _ := runCLI(t, "triage", path, "--vault", vault); code != exitOK {
		t.Fatalf("re-triage: code=%d", code)
	}
	raw2, _ := os.ReadFile(path)
	if strings.Count(string(raw2), "lane:") != 1 {
		t.Fatalf("lane duplicado tras re-triage:\n%s", raw2)
	}
}

func TestCLI_TriageExitCodes(t *testing.T) {
	dir := t.TempDir()
	mk := func(kv map[string]string) string {
		_, out, _ := runCLI(t, "new", "--title", "x", "--request", "petición", "--dir", dir)
		p := strings.TrimSpace(out)
		setFields(t, p, kv)
		return p
	}
	consulta := mk(map[string]string{"authorizes_change": "no"})
	if code, out, _ := runCLI(t, "triage", consulta); code != exitConsulta || !strings.Contains(out, "CONSULTA") {
		t.Fatalf("consulta: code=%d out=%s", code, out)
	}
	aclarar := mk(map[string]string{"authorizes_change": "unclear", "clarification_question": `"¿Lo implemento?"`})
	if code, out, _ := runCLI(t, "triage", aclarar, "--json"); code != exitAclarar || !strings.Contains(out, `"lane": "ACLARAR"`) {
		t.Fatalf("aclarar: code=%d out=%s", code, out)
	}
	ftd := mk(map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"})
	if code, out, _ := runCLI(t, "triage", ftd); code != exitOK || !strings.Contains(out, "FTD") {
		t.Fatalf("ftd: code=%d out=%s", code, out)
	}
}

func TestCLI_Usage(t *testing.T) {
	if code, _, _ := runCLI(t); code != exitUsage {
		t.Fatal("sin argumentos debe ser uso incorrecto")
	}
	if code, _, _ := runCLI(t, "new", "--title", "x"); code != exitUsage {
		t.Fatal("new sin --request ni --from-file debe ser uso incorrecto")
	}
	if code, _, _ := runCLI(t, "triage"); code != exitUsage {
		t.Fatal("triage sin archivo debe ser uso incorrecto")
	}
}

func TestCLI_VaultMustExist(t *testing.T) {
	dir := t.TempDir()
	_, out, _ := runCLI(t, "new", "--title", "x", "--request", "petición", "--dir", dir)
	p := strings.TrimSpace(out)
	setFields(t, p, map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[GengiSWAP/engine/ring.go]"})
	if code, _, errOut := runCLI(t, "triage", p, "--vault", filepath.Join(dir, "vaul")); code != exitError || !strings.Contains(errOut, "no existe") {
		t.Fatalf("una bóveda inexistente debe fallar: code=%d err=%s", code, errOut)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "status: triaged") {
		t.Fatal("no debe escribir el triaje si la bóveda no existe")
	}
	empty := t.TempDir()
	if code, _, errOut := runCLI(t, "triage", p, "--vault", empty); code != exitOK || !strings.Contains(errOut, "aviso") {
		t.Fatalf("bóveda sin risk_zones.md: debe avisar y continuar; code=%d err=%s", code, errOut)
	}
}

func TestCLI_NewDefaultDirIsRepoRoot(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "1_Intake", "engine")
	os.MkdirAll(sub, 0o755)
	os.MkdirAll(filepath.Join(root, "0_Brain"), 0o755)
	t.Chdir(sub)
	code, out, errOut := runCLI(t, "new", "--title", "x", "--request", "petición")
	if code != exitOK {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
	want := filepath.Join(root, "1_Intake", "work_items")
	gotDir, _ := filepath.EvalSymlinks(filepath.Dir(strings.TrimSpace(out)))
	wantDir, _ := filepath.EvalSymlinks(want)
	if gotDir != wantDir {
		t.Fatalf("WorkItem en %s, esperado %s", gotDir, wantDir)
	}
	t.Chdir(t.TempDir())
	if code, _, _ := runCLI(t, "new", "--title", "x", "--request", "p"); code != exitUsage {
		t.Fatalf("fuera del repo y sin --dir debe ser uso incorrecto, code=%d", code)
	}
}

func TestCLI_NewWithoutTitleIsUsageError(t *testing.T) {
	if code, _, _ := runCLI(t, "new", "--request", "p", "--dir", t.TempDir()); code != exitUsage {
		t.Fatalf("new sin --title debe salir con %d", exitUsage)
	}
}
