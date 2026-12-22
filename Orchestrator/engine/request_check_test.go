package orchestrator

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRequestPaths(t *testing.T) {
	text := "Toca server/match/zone.go y «client/scripts/net/online_session.gd»; crea server/store/ " +
		"y (server/store/progress.go). Fuera: content/golden/, http/https, TLS/IPv6, " +
		"https://example.com/a/b.go, $HOME/x/y.go, ~/a/b.txt y /abs/c.go. Repite server/match/zone.go."
	got := RequestPaths(text)
	want := []string{"server/match/zone.go", "client/scripts/net/online_session.gd", "server/store/", "server/store/progress.go", "content/golden/"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RequestPaths = %q\nwant %q", got, want)
	}
}

// Regresión de M4a (The Game, 2026-12-19): el pedido daba server/store/ como
// directorio nuevo y el triaje lo rechazó tres veces. bf check --request-file
// lo detecta sin llamar a ningún agente.
func TestCheckRequestFindsNewDirAndRiskZones(t *testing.T) {
	repo := t.TempDir()
	for _, f := range []string{"server/match/zone.go", "server/main.go"} {
		writeFile(t, filepath.Join(repo, f), "package x\n")
	}
	vault := t.TempDir()
	writeFile(t, filepath.Join(vault, "wiki", "risk_zones.md"), "# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas cubiertas (`covers_paths`) | Nivel | Compuerta obligatoria | Evidencia `G5` |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n| `RZ-005` | `the-game` | `server/match/` | `CRITICO` | revisión | brief |\n")

	bad := CheckRequest("Crea server/store/ y cambia server/match/zone.go.\n## Encabezado\n", repo, vault, "the-game")
	if len(bad.PathIssues) != 1 || !strings.Contains(bad.PathIssues[0].String(), "server/store/") {
		t.Fatalf("PathIssues = %+v", bad.PathIssues)
	}
	if !reflect.DeepEqual(bad.RiskZones, []string{"RZ-005"}) || !reflect.DeepEqual(bad.Headings, []int{2}) || bad.Errors() != 1 {
		t.Fatalf("RiskZones %v Headings %v Errors %d", bad.RiskZones, bad.Headings, bad.Errors())
	}
	var out bytes.Buffer
	PrintRequestCheck(&out, "M4a.txt", bad)
	for _, s := range []string{"[error] «server/store/» no existe", "    RZ-005: server/match/zone.go\n", "[aviso] línea 2", "resultado: 1 error(es)"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("falta %q en:\n%s", s, out.String())
		}
	}

	good := CheckRequest("Crea server/store/progress.go y cambia server/match/zone.go.\n", repo, vault, "the-game")
	if good.Errors() != 0 || len(good.PathIssues) != 0 {
		t.Fatalf("un archivo nuevo en un directorio nuevo bajo uno existente debe pasar: %+v", good)
	}
	out.Reset()
	PrintRequestCheck(&out, "M4a.txt", good)
	if !strings.HasSuffix(out.String(), "resultado: OK\n") {
		t.Fatalf("salida:\n%s", out.String())
	}
}

func TestCheckRequestG4AndEmpty(t *testing.T) {
	home := "/Us" + "ers/ana/proyecto/a.go" // ruta personal partida para no disparar G4 en este archivo
	c := CheckRequest("Edita "+home+"\n", "", "", "")
	if len(c.G4) == 0 || c.Errors() == 0 || c.PathsSkip == "" || c.ZonesSkip == "" {
		t.Fatalf("G4 %v Errors %d skip %q/%q", c.G4, c.Errors(), c.PathsSkip, c.ZonesSkip)
	}
	if e := CheckRequest("  \n", "", "", ""); e.Lines != 0 || e.Errors() != 1 {
		t.Fatalf("vacío: %+v", e)
	}
}

func TestCheckRequestUncoveredTests(t *testing.T) {
	repo := t.TempDir()
	const file = "client/tests/zone_test.go"
	const zone = `{"zone":"town"}`
	writeFile(t, filepath.Join(repo, "server/zone.go"), "package server\n")
	writeFile(t, filepath.Join(repo, file), "want := `"+zone+"`\nt.Fatal(\"zona inválida\")\n")
	writeFile(t, filepath.Join(repo, "web/zone.spec.ts"), "zona inválida")

	c := CheckRequest("Cambia server/zone.go, `"+zone+"` y «zona inválida».", repo, "", "")
	want := []UncoveredTestHit{
		{File: file, Tokens: []string{zone, "zona inválida"}},
		{File: "web/zone.spec.ts", Tokens: []string{"zona inválida"}},
	}
	if !reflect.DeepEqual(c.UncoveredTests, want) || c.Errors() != 0 {
		t.Fatalf("UncoveredTests = %+v, Errors = %d, se esperaba %+v sin errores", c.UncoveredTests, c.Errors(), want)
	}

	var out bytes.Buffer
	PrintRequestCheck(&out, "pedido.txt", c)
	const avisos = `  [aviso] prueba fuera de las rutas mencionadas contiene {"zone":"town"}, zona inválida: client/tests/zone_test.go (revisa si debe entrar en la lista cerrada)
  [aviso] prueba fuera de las rutas mencionadas contiene zona inválida: web/zone.spec.ts (revisa si debe entrar en la lista cerrada)
`
	if !strings.Contains(out.String(), avisos) || !strings.HasSuffix(out.String(), "resultado: OK\n") {
		t.Fatalf("se esperaban los avisos y resultado: OK en:\n%s", out.String())
	}
}

func TestCheckRequestUncoveredTestWithPathIssue(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "server/zone.go"), "package server\n")
	writeFile(t, filepath.Join(repo, "client/test_zone.gd"), "zona inválida")

	c := CheckRequest(`Cambia "zona inválida" en server/zone.go y crea server/store/`, repo, "", "")
	if len(c.PathIssues) != 1 || c.Errors() != 1 {
		t.Fatalf("se esperaba solo el error de ruta: %+v", c)
	}
	var out bytes.Buffer
	PrintRequestCheck(&out, "pedido.txt", c)
	for _, s := range []string{
		"[error] «server/store/» no existe",
		"[aviso] prueba fuera de las rutas mencionadas contiene zona inválida: client/test_zone.gd",
		"resultado: 1 error(es); corrige el pedido antes de bf run\n",
	} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("falta %q en:\n%s", s, out.String())
		}
	}
}

func TestCheckRequestCoveredTests(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "server/zone.go"), "package server\n")
	for _, file := range []string{"client/tests/zone_test.go", "web/zone.spec.ts"} {
		writeFile(t, filepath.Join(repo, file), "zona inválida")
	}
	for _, paths := range []string{"client/tests/zone_test.go y web/zone.spec.ts", "client/ y web/"} {
		c := CheckRequest(`Cambia "zona inválida" en server/zone.go, `+paths, repo, "", "")
		if len(c.UncoveredTests) != 0 || c.Errors() != 0 {
			t.Errorf("rutas %q: %+v", paths, c)
		}
		var out bytes.Buffer
		PrintRequestCheck(&out, "pedido.txt", c)
		if strings.Contains(out.String(), "[aviso]") || !strings.HasSuffix(out.String(), "resultado: OK\n") {
			t.Errorf("rutas %q: se esperaba OK sin avisos en:\n%s", paths, out.String())
		}
	}
}

func TestCheckRequestLiteralFilters(t *testing.T) {
	repo := t.TempDir()
	long := strings.Repeat("ñ", 80)
	text := `"src/" "go test" "go vet" "gofmt" "make test" "true" "false" "yes" "no" "large" "bounded" "none" "null" "json"
"abc" "a--2" "a-23" «a-23» «` + long + `» «` + long + `x»
"dos
líneas"`
	writeFile(t, filepath.Join(repo, "src/main.go"), "package main\n")
	writeFile(t, filepath.Join(repo, "test_zone.py"), text)
	c := CheckRequest(text, repo, "", "")
	want := []UncoveredTestHit{{File: "test_zone.py", Tokens: []string{"a-23", long}}}
	if !reflect.DeepEqual(c.UncoveredTests, want) {
		t.Fatalf("UncoveredTests = %+v, se esperaba %+v", c.UncoveredTests, want)
	}
	if c := CheckRequest(`Cambia "a-23"`, repo, "", ""); len(c.UncoveredTests) != 0 {
		t.Errorf("sin rutas: %+v", c.UncoveredTests)
	}
}

func TestCheckRequestTestFilesAndLimit(t *testing.T) {
	repo := t.TempDir()
	const token = "zona inválida"
	files := []string{
		"a.test.js", "a/test_zone.gd", "a/test_zone.py", "a/zone.spec.js", "a/zone.spec.ts",
		"a/zone.spec.tsx", "a/zone.test.ts", "a/zone.test.tsx", "a/zone_test.go", "a/zone_test.py",
	}
	var want []UncoveredTestHit
	for _, file := range files {
		writeFile(t, filepath.Join(repo, file), token)
		want = append(want, UncoveredTestHit{File: file, Tokens: []string{token}})
	}
	for _, file := range []string{"src/main.go", ".git/test_a.py", "a/node_modules/a.spec.js", "a/main.go", "a/test_a.js", "z_test.go"} {
		writeFile(t, filepath.Join(repo, file), token)
	}
	writeFile(t, filepath.Join(repo, "a/big_test.go"), token+strings.Repeat("x", 1<<20))
	writeFile(t, filepath.Join(repo, "a/other_test.go"), "zona válida")
	c := CheckRequest(`Cambia "zona inválida" en src/main.go`, repo, "", "")
	if !reflect.DeepEqual(c.UncoveredTests, want) {
		t.Fatalf("UncoveredTests = %+v, se esperaba %+v", c.UncoveredTests, want)
	}
}
