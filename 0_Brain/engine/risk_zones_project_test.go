package brain

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

const twoProjectZones = "# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n" +
	"| ID | Proyecto | Rutas cubiertas (`covers_paths`) | Nivel | Compuerta obligatoria | Evidencia `G5` |\n" +
	"| :--- | :--- | :--- | :--- | :--- | :--- |\n" +
	"| `RZ-A` | `alfa` | `src/auth/` | `ALTO` | revisión | `src/auth/x.go:1` |\n" +
	"| `RZ-G` | `*` | `src/auth/` | `CRITICO` | revisión | `src/auth/x.go:1` |\n" +
	"| `RZ-BF` | `black-factory` | `src/auth/` | `ALTO` | revisión | `src/auth/x.go:1` |\n"

func zoneIDs(hits []RiskZoneHit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.ID)
	}
	sort.Strings(out)
	return out
}

// Criterio de aceptación: misma ruta en dos proyectos, una zona exclusiva de A,
// una global y una local de black-factory.
func TestRiskZonesRespectProject(t *testing.T) {
	t.Parallel()
	zones, err := ParseRiskZonesCatalog(twoProjectZones)
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"src/auth/login.go"}
	cases := map[string][]string{
		"alfa":          {"RZ-A", "RZ-G"},
		"beta":          {"RZ-G"},
		"black-factory": {"RZ-BF", "RZ-G"},
		"":              {"RZ-A", "RZ-BF", "RZ-G"}, // proyecto desconocido: todas (conservador)
	}
	for project, want := range cases {
		if got := zoneIDs(MatchRiskZones(zones, project, files)); !equalStrings(got, want) {
			t.Errorf("proyecto %q: %v, esperaba %v", project, got, want)
		}
	}
	for _, c := range []struct {
		zone, target string
		want         bool
	}{
		{"", "beta", true}, {"*", "beta", true}, {"Alfa", "alfa", true},
		{"alfa; beta", "beta", true}, {"`alfa`, gamma", "gamma", true}, {"alfa", "beta", false},
	} {
		if got := RiskZoneApplies(c.zone, c.target); got != c.want {
			t.Errorf("RiskZoneApplies(%q, %q) = %v", c.zone, c.target, got)
		}
	}
}

func TestLoadRiskZonesFromVault(t *testing.T) {
	t.Parallel()
	v := t.TempDir()
	if zones, err := LoadRiskZones(v); err != nil || zones != nil {
		t.Fatalf("sin risk_zones.md: vacío sin error (%v, %v)", zones, err)
	}
	os.MkdirAll(filepath.Join(v, "wiki"), 0o755)
	os.WriteFile(filepath.Join(v, "wiki", "risk_zones.md"), []byte("---\nid: rz\ntitle: \"Zonas\"\ntype: risk_zones\nproject: black-factory\nstatus: active\ntags: []\ncovers_paths: []\nverified_head: \"\"\nupdated_at: \"2026-11-30\"\n---\n"+twoProjectZones), 0o644)
	zones, err := LoadRiskZones(v)
	if err != nil || len(zones) != 3 {
		t.Fatalf("catálogo con frontmatter: %d zonas, %v", len(zones), err)
	}
	header := "## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n"
	os.WriteFile(filepath.Join(v, "wiki", "risk_zones.md"), []byte("# Zonas\n\n"+header), 0o644)
	if zones, err := LoadRiskZones(v); err != nil || len(zones) != 0 {
		t.Fatalf("catálogo bien formado sin zonas: vacío sin error (%v, %v)", zones, err)
	}
	os.WriteFile(filepath.Join(v, "wiki", "risk_zones.md"), []byte("# sin tabla\n"), 0o644)
	if _, err := LoadRiskZones(v); err == nil {
		t.Fatal("un catálogo sin tabla es un error: el riesgo no se adivina")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
