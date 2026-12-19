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
