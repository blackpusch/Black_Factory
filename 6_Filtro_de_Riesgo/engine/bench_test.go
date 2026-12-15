package riskgate

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	reviewers "blackfactory/reviewers"
)

func TestBenchBCSXGuardUsesParentRegistry(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	const path = "BCSX/reglas.json"
	commitOnTarget(t, repo, map[string]string{path: testBCSXRegistry})
	parent := head(t, repo)
	commitOnTarget(t, repo, map[string]string{"src/a.go": "package src\n"})
	// Un commit posterior cambia las reglas que se verían al consultar HEAD.
	commitOnTarget(t, repo, map[string]string{path: `{"version":1,"reglas":[]}`})
	p := reviewers.PacketInfo{Level: reviewers.LevelB, ChangedFiles: []string{"src/a.go"}}
	if err := ApplyBenchBCSXGuard(repo, parent, &p); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.BCSXGuard, []string{"src/a.go"}) {
		t.Fatalf("guardia según el padre: %q", p.BCSXGuard)
	}
	if route, reasons, _ := BenchRoute(p); route != RouteHITL || !containsStr(reasons, "regla BCSX cambiada sin tocar el núcleo (BCSX/reglas.json): src/a.go") {
		t.Fatalf("ruta %s, motivos %q", route, reasons)
	}
	commitOnTarget(t, repo, map[string]string{path: "{"})
	if err := ApplyBenchBCSXGuard(repo, head(t, repo), &p); err == nil {
		t.Fatal("el banco aceptó un registro inválido en el padre")
	}
}

func TestBenchBCSXGuardFastTrack(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.name", "t")
	runGit(t, repo, "config", "user.email", "t@t")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	commitOnTarget(t, repo, map[string]string{"README.md": "app\n"})
	withoutRegistry := head(t, repo)
	const registry = "BCSX/reglas.json"
	commitOnTarget(t, repo, map[string]string{registry: testBCSXRegistry})
	withRegistry := head(t, repo)

	for _, tc := range []struct {
		name, parent string
		files        []string
	}{
		{"sin registro en el padre", withoutRegistry, []string{"src/a.go"}},
		{"regla y registro juntos", withRegistry, []string{"src/a.go", registry}},
		{"archivo ajeno a las reglas", withRegistry, []string{"src/otro.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := BenchPacket(reviewers.AssessDiff("", tc.files, nil, nil), "", tc.files, nil)
			if err := ApplyBenchBCSXGuard(repo, tc.parent, &p); err != nil {
				t.Fatal(err)
			}
			if route, reasons, _ := BenchRoute(p); route != RouteFast || len(reasons) != 0 {
				t.Fatalf("ruta %s, motivos %q", route, reasons)
			}
		})
	}
}

func TestBenchRouteLevelDIsBlocked(t *testing.T) {
	p := reviewers.PacketInfo{
		Tier: 2, TierReasons: []string{"instrucciones o configuración del arnés de agentes: .blackfactory.json"},
		ChangedFiles: []string{".blackfactory.json"}, Level: reviewers.LevelD,
		LevelFiles: map[string][]string{reviewers.LevelD: {".blackfactory.json"}},
	}
	route, reasons, _ := BenchRoute(p)
	if route != "BLOQUEADO" {
		t.Fatalf("ruta = %q; quiero BLOQUEADO", route)
	}
	if len(reasons) == 0 || !strings.Contains(reasons[0], "nivel D") || !strings.Contains(reasons[0], ".blackfactory.json") {
		t.Fatalf("el primer motivo debe ser el de nivel D: %q", reasons)
	}
	// Aunque no haya motivos de contenido, el nivel D sigue bloqueado.
	p.Tier, p.TierReasons = 1, []string{"código ordinario"}
	if route, _, _ := BenchRoute(p); route != RouteBlocked {
		t.Fatalf("nivel D sin motivos de contenido: ruta = %q", route)
	}
}

func TestBenchRouteContentReasonsGiveHITL(t *testing.T) {
	ordinary := []string{"código ordinario"}
	cases := []struct {
		name string
		p    reviewers.PacketInfo
	}{
		{"nivel 2 duro", reviewers.PacketInfo{Tier: 2, TierReasons: []string{"operación sensible en el código añadido (ejecución de comandos o código): a.go:1"}, ChangedFiles: []string{"a.go"}, Level: reviewers.LevelB}},
		{"nivel C", reviewers.PacketInfo{Tier: 1, TierReasons: ordinary, ChangedFiles: []string{"core/a.go"}, Level: reviewers.LevelC, LevelFiles: map[string][]string{reviewers.LevelC: {"core/a.go"}}}},
		{"G3", reviewers.PacketInfo{Tier: 1, TierReasons: ordinary, ChangedFiles: []string{"db/schema.sql"}, Level: reviewers.LevelB}},
		{"zonas", reviewers.PacketInfo{Tier: 2, TierReasons: []string{"zona de riesgo de 0_Brain: RZ-001"}, ChangedFiles: []string{"a.go"}, RiskZones: []string{"RZ-001"}, Level: reviewers.LevelB}},
	}
	for _, c := range cases {
		name, p := c.name, c.p
		route, reasons, _ := BenchRoute(p)
		if route != RouteHITL || len(reasons) == 0 {
			t.Errorf("%s: ruta %q motivos %q; quiero HITL con motivos", name, route, reasons)
		}
		if !reflect.DeepEqual(reasons, contentRules(p)) {
			t.Errorf("%s: los motivos deben ser los de contentRules: %q", name, reasons)
		}
	}
}

func TestBenchRouteLevelCMatchesCheck(t *testing.T) {
	t.Parallel()
	task, _ := pipeline(t, opts{
		initFiles: map[string]string{".blackfactory.json": `{"levels":{"C":["src/"]}}`},
		covers:    []string{"src/"},
		files: map[string]string{
			"src/x.go":      "package x\n",
			"src/x_test.go": "package x\nvar run = exec.Command\nfunc deduplicate() {}\n",
		},
	})
	r, err := Check(task, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var p reviewers.PacketInfo
	if err := readJSON(filepath.Join(task, "review", "packet.json"), &p); err != nil {
		t.Fatal(err)
	}
	route, reasons, notes := BenchRoute(p)
	if route != RouteHITL || route != r.Route || !reflect.DeepEqual(reasons, r.Reasons) ||
		len(notes) != 2 || !reflect.DeepEqual(notes, r.SoftNotes) {
		t.Fatalf("BenchRoute: %s %q %q, Check: %s %q %q", route, reasons, notes, r.Route, r.Reasons, r.SoftNotes)
	}
}

func TestBenchRouteLevelCNotesInOrderWithoutDuplicates(t *testing.T) {
	const first, second = "exec [prueba]", "deduplicación [prueba]"
	const hard = "exec [prueba] en código"
	p := reviewers.PacketInfo{
		Level: reviewers.LevelC, Tier: 2,
		TierReasons: []string{first, hard, second, first},
		SoftReasons: []string{second},
	}
	route, reasons, notes := BenchRoute(p)
	if route != RouteHITL || len(reasons) != 2 || reasons[1] != "nivel de riesgo 2: "+hard {
		t.Errorf("ruta %q, motivos %q", route, reasons)
	}
	if !reflect.DeepEqual(notes, []string{first, second}) {
		t.Errorf("notas en orden de aparición sin duplicados: %q", notes)
	}
}

func TestBenchRouteOnlyNotesIsFastTrack(t *testing.T) {
	soft := "operación sensible en el código añadido (idempotencia o deduplicación): src/x.go:3"
	p := reviewers.PacketInfo{Tier: 2, TierReasons: []string{soft}, SoftReasons: []string{soft},
		ChangedFiles: []string{"src/x.go"}, Level: reviewers.LevelB}
	route, reasons, notes := BenchRoute(p)
	if route != RouteFast || len(reasons) != 0 {
		t.Fatalf("solo notas: ruta %q motivos %q; quiero FAST_TRACK sin motivos", route, reasons)
	}
	if !reflect.DeepEqual(notes, []string{soft}) {
		t.Fatalf("notes debe ser SoftReasons: %q", notes)
	}
}

// El banco mide el contenido: el alcance (covers_paths) no cuenta, aunque las
// reglas completas sí lo exijan.
func TestBenchRouteIgnoresScope(t *testing.T) {
	p := reviewers.PacketInfo{Tier: 1, TierReasons: []string{"código ordinario"}, ChangedFiles: []string{"src/a.go"}, Level: reviewers.LevelB}
	if route, reasons, _ := BenchRoute(p); route != RouteFast || len(reasons) != 0 {
		t.Fatalf("ruta %q motivos %q; quiero FAST_TRACK", route, reasons)
	}
	if reasons, _ := rules(p, nil, nil); len(reasons) == 0 {
		t.Fatal("rules sin covers_paths debe exigir HITL (control del caso)")
	}
}

// rulesWithSidecars = contentRules + reglas de alcance, en ese orden.
func TestRulesStartWithContentRules(t *testing.T) {
	p := reviewers.PacketInfo{Tier: 2, TierReasons: []string{"motivo duro"}, ChangedFiles: []string{"src/a.go", "fuera/b.go", "db/x.sql"},
		RiskZones: []string{"RZ-009"}, Level: reviewers.LevelC, LevelFiles: map[string][]string{reviewers.LevelC: {"src/a.go"}}}
	content := contentRules(p)
	reasons, out := rules(p, []string{"src/"}, nil)
	if len(reasons) != len(content)+1 || !reflect.DeepEqual(reasons[:len(content)], content) {
		t.Fatalf("motivos %q; quiero %q más el de alcance", reasons, content)
	}
	if !strings.HasPrefix(reasons[len(content)], "archivos fuera del alcance del documento: ") || len(out) != 2 {
		t.Fatalf("motivo de alcance %q, fuera %q", reasons[len(content)], out)
	}
}
