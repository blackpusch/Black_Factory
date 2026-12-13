package reviewers

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// AssessDiff es la única fuente de verdad: para un diff con señales, avisos G4,
// zona de riesgo y niveles por ruta, da lo mismo que compute sobre la misma
// tarea (Tier, TierReasons, Required, Level y SoftReasons, y también el resto
// de campos compartidos).
func TestAssessDiffMatchesCompute(t *testing.T) {
	t.Parallel()
	levels := map[string][]string{"A": {"docs/**"}, "C": {"core/**"}}
	secret := `var dsn = "postgres://admin:` + `hunter2@db:5432/app"` + "\n"
	task, wt := fixtureWithBase(t,
		map[string]string{".blackfactory.json": `{"levels":{"A":["docs/**"],"C":["core/**"]}}` + "\n"},
		map[string]string{
			"core/run.go":          "package core\n\nvar _ = exec.Command(\"ls\")\n",
			"src/conf_test.go":     "package src\n" + secret,
			"src/x_test.go":        "package src\n\nfunc dedupe(k string) bool { return true }\n",
			"src/export/orders.go": "package export\n",
			"docs/guia.md":         "# Guía\n",
		})
	vault := t.TempDir()
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), zonesCatalog(
		"| `RZ-030` | `p` | `src/export/` | `ALTO` | PR | x |\n"), 0o644)

	p, err := Compute(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	diff, err := git(wt, "diff", "--no-renames", p.Base)
	if err != nil {
		t.Fatal(err)
	}
	a := AssessDiff(diff, p.ChangedFiles, p.RiskZones, levels)

	// El caso debe ejercitar señales, G4, zonas, niveles y motivos blandos.
	if len(a.Signals) == 0 || len(a.G4Hits) == 0 || len(p.RiskZones) == 0 {
		t.Fatalf("el caso necesita señales, G4 y zonas: signals=%+v g4=%+v zonas=%v", a.Signals, a.G4Hits, p.RiskZones)
	}
	if a.Level != LevelC || len(a.LevelFiles[LevelA]) == 0 || len(a.LevelFiles[LevelC]) == 0 {
		t.Fatalf("el caso necesita niveles A y C: %q %v", a.Level, a.LevelFiles)
	}
	if len(a.SoftReasons) == 0 || a.Tier != 2 || !containsReason(a.Required, RoleSecurity) {
		t.Fatalf("el caso necesita motivos blandos, tier 2 y security: %+v", a)
	}
	if !containsReason(a.TierReasons, "zona de riesgo de 0_Brain: RZ-030") {
		t.Fatalf("falta el motivo de zona: %v", a.TierReasons)
	}

	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"Tier", a.Tier, p.Tier},
		{"TierReasons", a.TierReasons, p.TierReasons},
		{"UI", a.UI, p.UI},
		{"Required", a.Required, p.Required},
		{"Level", a.Level, p.Level},
		{"LevelFiles", a.LevelFiles, p.LevelFiles},
		{"SoftReasons", a.SoftReasons, p.SoftReasons},
		{"Signals", a.Signals, p.Signals},
		{"SignalsCapped", a.SignalsCapped, p.SignalsCapped},
		{"G4Hits", a.G4Hits, p.G4Hits},
		{"G4Warnings", a.G4Warnings, p.G4Warnings},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: AssessDiff=%#v compute=%#v", c.name, c.got, c.want)
		}
	}
	if t.Failed() {
		t.Fatalf("AssessDiff y compute difieren con el diff:\n%s", strings.TrimSpace(diff))
	}
}

// Sin niveles (nil) todo es B y no se añade security por nivel.
func TestAssessDiffWithoutLevels(t *testing.T) {
	t.Parallel()
	a := AssessDiff(addedDiff("src/a.go", "x := 1"), []string{"src/a.go"}, nil, nil)
	if a.Tier != 1 || a.Level != LevelB || a.LevelFiles != nil || strings.Join(a.Required, ",") != RoleQuality {
		t.Fatalf("código ordinario en nivel B: %+v", a)
	}
}
