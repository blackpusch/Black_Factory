package intake

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustNew(t *testing.T, dir, title, request string) string {
	t.Helper()
	p, err := New(NewOptions{Dir: dir, Title: title, Request: request, Source: "cli",
		Now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fill rellena los campos que en producción completa el agente.
func fill(t *testing.T, path string, fields map[string]string, decisions ...string) WorkItem {
	t.Helper()
	raw, _ := os.ReadFile(path)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	s, err := SetFrontmatter(string(raw), keys, fields)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) > 0 {
		var b strings.Builder
		for _, d := range decisions {
			b.WriteString("- " + d + "\n")
		}
		s = strings.Replace(s, SectionDecision+"\n", SectionDecision+"\n\n"+b.String(), 1)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	wi, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return wi
}

func TestTemplateMatchesSchemaFile(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "schemas", "workitem.template.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != Template {
		t.Fatal("1_Intake/schemas/workitem.template.md no coincide con intake.Template")
	}
}

func TestNewAssignsSequentialIDs(t *testing.T) {
	dir := t.TempDir()
	a := mustNew(t, dir, "Uno", "petición uno")
	b := mustNew(t, dir, "Dos", "petición dos")
	if filepath.Base(a) != "WI-20261126-001.md" || filepath.Base(b) != "WI-20261126-002.md" {
		t.Fatalf("IDs inesperados: %s, %s", a, b)
	}
	wi, err := Load(a)
	if err != nil {
		t.Fatal(err)
	}
	if wi.ID != "WI-20261126-001" || wi.Status != StatusDraft || wi.Request != "petición uno" || wi.Source != "cli" {
		t.Fatalf("WorkItem mal construido: %+v", wi)
	}
}

func TestClassify_ExamplesFromMethodology(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, request string
		fields        map[string]string
		decisions     []string
		lane          string
	}{
		{
			name:    "columna CSV acotada → FTD",
			request: "Añade una columna al CSV de pedidos con el total que ya muestra la pantalla",
			fields:  map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"},
			lane:    LaneFTD,
		},
		{
			name:    "exportar por organización con roles sin decidir → ASDD",
			request: "Permite exportar pedidos por organización",
			fields:  map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true"},
			decisions: []string{"Qué pedidos puede ver cada rol — condiciona: la consulta y el contenido del archivo",
				"Contenido del archivo exportado según el rol — condiciona: las pruebas de aceptación", "Pruebas de aceptación por rol — condiciona: el criterio de cierre"},
			lane: LaneASDD,
		},
		{
			name:    "cambio grande sin decisiones → FTD",
			request: "Aplicar el nuevo estilo de botón en cuarenta pantallas",
			fields:  map[string]string{"authorizes_change": "yes", "scope_size": "large", "decisions_interdependent": "false"},
			lane:    LaneFTD,
		},
		{
			name:      "una decisión que condiciona la implementación → ASDD",
			request:   "Migrar la autenticación a OIDC",
			fields:    map[string]string{"authorizes_change": "yes", "scope_size": "large", "decisions_interdependent": "false"},
			decisions: []string{"Proveedor OIDC — condiciona: el flujo de login y los tests de aceptación"},
			lane:      LaneASDD,
		},
		{
			name:      "decisiones abiertas independientes y acotado → FTD",
			request:   "Renombrar el botón y cambiar su color",
			fields:    map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"},
			decisions: []string{"Texto exacto del botón"},
			lane:      LaneFTD,
		},
		{
			name:    "solo evaluar opciones → CONSULTA",
			request: "¿Qué librería de colas nos conviene?",
			fields:  map[string]string{"authorizes_change": "no"},
			lane:    LaneConsulta,
		},
		{
			name:    "autorización dudosa → ACLARAR",
			request: "Lo del export, a ver qué opinas",
			fields:  map[string]string{"authorizes_change": "unclear", "clarification_question": Quote("¿Quieres que lo implemente o solo una recomendación?")},
			lane:    LaneAclarar,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wi := fill(t, mustNew(t, dir, c.name, c.request), c.fields, c.decisions...)
			if issues := Validate(wi); len(issues) > 0 {
				t.Fatalf("Validate: %v", issues)
			}
			if got := Classify(wi).Lane; got != c.lane {
				t.Fatalf("carril = %s, esperado %s", got, c.lane)
			}
		})
	}
}

func TestValidate_RejectsInvalidWorkItems(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name      string
		fields    map[string]string
		decisions []string
		wantField string
	}{
		{"authorizes_change vacío", map[string]string{}, nil, "authorizes_change"},
		{"authorizes_change no permitido", map[string]string{"authorizes_change": "quizas"}, nil, "authorizes_change"},
		{"yes sin scope_size", map[string]string{"authorizes_change": "yes", "decisions_interdependent": "false"}, nil, "scope_size"},
		{"yes sin decisions_interdependent", map[string]string{"authorizes_change": "yes", "scope_size": "bounded"}, nil, "decisions_interdependent"},
		{"interdependientes con una sola decisión", map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true"}, []string{"solo una — condiciona: x"}, "decisions_interdependent"},
		{"interdependientes sin dependencia explícita", map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true"}, []string{"a — condiciona: b", "c sin dependencia"}, "decisions_interdependent"},
		{"condiciona mal formado", map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"}, []string{"Proveedor condiciona el login"}, "open_decisions"},
		{"unclear sin pregunta", map[string]string{"authorizes_change": "unclear"}, nil, "clarification_question"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wi := fill(t, mustNew(t, dir, c.name, "petición"), c.fields, c.decisions...)
			found := false
			for _, i := range Validate(wi) {
				if i.Field == c.wantField {
					found = true
				}
			}
			if !found {
				t.Fatalf("se esperaba un problema en %s; obtenido %v", c.wantField, Validate(wi))
			}
		})
	}
}

func TestValidate_G4BlocksSecrets(t *testing.T) {
	dir := t.TempDir()
	p := mustNew(t, dir, "Con secreto", "Conectar con postgres://admin:hunter2@db.interno:5432/app")
	wi := fill(t, p, map[string]string{"authorizes_change": "no"})
	issues := Validate(wi)
	if len(issues) == 0 || !strings.Contains(strings.ToLower(issues[0].Message), "g4") {
		t.Fatalf("se esperaba violación G4, obtenido %v", issues)
	}
}

func TestRiskZones_FromVaultTable(t *testing.T) {
	vault := t.TempDir()
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	table := "# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n" +
		"| `RZ-001` | `bf` | `GengiSWAP/engine/` | `CRITICO` | PR | x |\n" +
		"| `RZ-007` | `bf` | `db/migrations/**`, `src/auth/` | `ALTO` | PR | x |\n" +
		"| `RZ-009` | `*` | `src/auth/` | `ALTO` | PR | x |\n"
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), []byte(table), 0o644)
	zones, err := LoadRiskZones(vault)
	if err != nil || len(zones) != 3 || len(zones[1].CoversPaths) != 2 {
		t.Fatalf("zonas mal leídas: %+v, %v", zones, err)
	}
	files := []string{"src/auth/login.go", "docs/x.md", "db/migrations/2026/01.sql"}
	// Las zonas de «bf» solo aplican a bf; la global, a todos.
	if got := MatchRiskZones(zones, "bf", files); strings.Join(got, ",") != "RZ-007,RZ-009" {
		t.Fatalf("bf: coincidencias = %v", got)
	}
	if got := MatchRiskZones(zones, "otro", files); strings.Join(got, ",") != "RZ-009" {
		t.Fatalf("otro proyecto: solo la global, got %v", got)
	}
	if none, _ := LoadRiskZones(t.TempDir()); len(none) != 0 {
		t.Fatal("una bóveda sin risk_zones.md debe dar lista vacía")
	}
}

func TestSetFrontmatter_ReplacesBlockList(t *testing.T) {
	in := "---\nid: x\naffected_paths:\n  - a\n  - b\nlane: \"\"\n---\ncuerpo\n"
	out, err := SetFrontmatter(in, []string{"affected_paths", "nuevo"}, map[string]string{"affected_paths": "[c]", "nuevo": "1"})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: x\naffected_paths: [c]\nlane: \"\"\nnuevo: 1\n---\ncuerpo\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestRequestWithHeadingsAndBulletsStaysLiteral(t *testing.T) {
	dir := t.TempDir()
	req := "## Contexto\nEl export actual falla.\n\n## Decisiones abiertas\n- una\n- dos\n~~~\nbloque del usuario\n~~~"
	p, err := New(NewOptions{Dir: dir, Title: "Con encabezados", Request: req, Source: "file", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wi := fill(t, p, map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"})
	if issues := Validate(wi); len(issues) > 0 {
		t.Fatalf("Validate: %v", issues)
	}
	if wi.Request != req {
		t.Fatalf("petición alterada:\n%q\nesperado:\n%q", wi.Request, req)
	}
	if len(wi.OpenDecisions) != 0 {
		t.Fatalf("las viñetas de la petición no son decisiones del agente: %v", wi.OpenDecisions)
	}
	// Con decisions_interdependent=true y solo las viñetas del usuario, debe exigir decisiones reales.
	wi = fill(t, p, map[string]string{"decisions_interdependent": "true"})
	if len(Validate(wi)) == 0 {
		t.Fatal("true sin decisiones del agente debía ser inválido")
	}
}

func TestValidate_EngineFieldsAndCoherence(t *testing.T) {
	dir := t.TempDir()
	base := map[string]string{"authorizes_change": "no"}
	cases := []struct {
		name  string
		extra map[string]string
		field string
	}{
		{"scope_size no permitido aunque no autorice", map[string]string{"scope_size": "enorme"}, "scope_size"},
		{"decisions_interdependent no permitido", map[string]string{"decisions_interdependent": "quizá"}, "decisions_interdependent"},
		{"lane no permitido", map[string]string{"lane": "FOO"}, "lane"},
		{"status no permitido", map[string]string{"status": "listo"}, "status"},
		{"triaged sin lane_reason", map[string]string{"status": "triaged", "lane": "CONSULTA"}, "status"},
		{"carril obsoleto", map[string]string{"status": "triaged", "lane": "FTD", "lane_reason": `"x"`, "triaged_at": `"t"`}, "lane"},
		{"id con formato inválido", map[string]string{"id": `"X-1"`}, "id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kv := map[string]string{}
			for k, v := range base {
				kv[k] = v
			}
			for k, v := range c.extra {
				kv[k] = v
			}
			wi := fill(t, mustNew(t, dir, c.name, "petición"), kv)
			found := false
			for _, i := range Validate(wi) {
				found = found || i.Field == c.field
			}
			if !found {
				t.Fatalf("se esperaba problema en %s, obtenido %v", c.field, Validate(wi))
			}
		})
	}
	// id que no coincide con el nombre del archivo
	p := mustNew(t, dir, "renombrado", "petición")
	fill(t, p, base)
	q := filepath.Join(dir, "WI-20261126-999.md")
	os.Rename(p, q)
	wi, _ := Load(q)
	found := false
	for _, i := range Validate(wi) {
		found = found || (i.Field == "id" && strings.Contains(i.Message, "nombre del archivo"))
	}
	if !found {
		t.Fatalf("id distinto del nombre de archivo debía fallar: %v", Validate(wi))
	}
}

func TestSetFrontmatter_DotsCloserAndUnindentedList(t *testing.T) {
	in := "---\nid: x\nrisk_zones:\n- RZ-1\n- RZ-2\n...\ncuerpo\n---\nmás\n"
	out, err := SetFrontmatter(in, []string{"risk_zones", "lane"}, map[string]string{"risk_zones": "[RZ-9]", "lane": "FTD"})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: x\nrisk_zones: [RZ-9]\nlane: FTD\n...\ncuerpo\n---\nmás\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestTitleWithQuotesAndBackslashes(t *testing.T) {
	dir := t.TempDir()
	title := `Ruta C:\tmp\ "x"`
	p, err := New(NewOptions{Dir: dir, Title: title, Request: "r", Source: "cli", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if wi.Title != title || !strings.Contains(string(raw), "\n# "+title+"\n") {
		t.Fatalf("título frontmatter=%q; cuerpo:\n%s", wi.Title, raw)
	}
}

func TestInlineTripleBackticksAreNotFences(t *testing.T) {
	dir := t.TempDir()
	p := mustNew(t, dir, "x", "petición")
	raw, _ := os.ReadFile(p)
	s := strings.Replace(string(raw), SectionDecision+"\n", SectionDecision+"\n```json``` es el formato\n- una\n- dos\n", 1)
	os.WriteFile(p, []byte(s), 0o644)
	wi, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(wi.OpenDecisions) != 2 {
		t.Fatalf("```json``` inline no debe ocultar decisiones: %v", wi.OpenDecisions)
	}
}

func TestParseDecisionVariants(t *testing.T) {
	for _, d := range []string{"Proveedor OIDC — condiciona: el login", "Proveedor OIDC – condiciona: el login", "Proveedor OIDC -- Condiciona : el login", "Proveedor OIDC—condiciona: el login"} {
		if what, dep, ok := ParseDecision(d); !ok || what != "Proveedor OIDC" || dep != "el login" {
			t.Fatalf("%q → %q %q %v", d, what, dep, ok)
		}
	}
	for _, d := range []string{"Color del botón", "— condiciona: x", "Proveedor — condiciona:"} {
		if _, _, ok := ParseDecision(d); ok {
			t.Fatalf("%q no es una decisión con dependencia", d)
		}
	}
}

func TestAffectedPathsWithCommasRoundTrip(t *testing.T) {
	dir := t.TempDir()
	paths := []string{"datos/ventas,2025.csv", "src/export/"}
	wi := fill(t, mustNew(t, dir, "coma", "petición"), map[string]string{"authorizes_change": "yes", "scope_size": "bounded",
		"decisions_interdependent": "false", "affected_paths": InlineList(paths)})
	if strings.Join(wi.AffectedPaths, "|") != "datos/ventas,2025.csv|src/export/" {
		t.Fatalf("una ruta con coma no debe dividirse: %q", wi.AffectedPaths)
	}
	zones := MatchRiskZones([]RiskZone{{ID: "RZ-1", CoversPaths: []string{"datos/ventas,2025.csv"}}}, "", wi.AffectedPaths)
	if strings.Join(zones, ",") != "RZ-1" {
		t.Fatalf("la ruta debe coincidir con su zona: %v", zones)
	}
}

func TestConditionalWordIsNotADependency(t *testing.T) {
	dir := t.TempDir()
	wi := fill(t, mustNew(t, dir, "condicional", "petición"), map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"},
		"Formato condicional de las celdas negativas")
	if issues := ValidateInput(wi); len(issues) > 0 {
		t.Fatalf("«condicional» no es un marcador de dependencia: %v", issues)
	}
	if Classify(wi).Lane != LaneFTD {
		t.Fatal("una decisión independiente sigue en FTD")
	}
}

// Criterio de aceptación en el triaje: misma ruta y misma bóveda, dos proyectos.
// El WorkItem guarda su proyecto y solo recibe sus zonas y las globales.
func TestTriageRiskZonesRespectWorkItemProject(t *testing.T) {
	vault := t.TempDir()
	os.MkdirAll(filepath.Join(vault, "wiki"), 0o755)
	os.WriteFile(filepath.Join(vault, "wiki", "risk_zones.md"), []byte("# Zonas\n\n## Catálogo de Zonas de Riesgo\n\n"+
		"| ID | Proyecto | Rutas | Nivel | Compuerta | G5 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n"+
		"| `RZ-A` | `alfa` | `src/auth/` | `ALTO` | PR | x |\n| `RZ-G` | `*` | `src/auth/` | `CRITICO` | PR | x |\n"), 0o644)
	dir := t.TempDir()
	for project, want := range map[string]string{"alfa": "RZ-A,RZ-G", "beta": "RZ-G"} {
		path, err := New(NewOptions{Dir: dir, Title: "Cambio en auth " + project, Request: "Ajusta el login", Source: "cli", Project: project, Now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatal(err)
		}
		wi := fill(t, path, map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[src/auth/login.go]"})
		if wi.Project != project {
			t.Fatalf("el WorkItem debe guardar su proyecto: %q", wi.Project)
		}
		res, issues, err := Triage(path, vault, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		if err != nil || len(issues) > 0 {
			t.Fatalf("%s: %v %v", project, err, issues)
		}
		if got := strings.Join(res.RiskZones, ","); got != want {
			t.Fatalf("%s: zonas %q, esperaba %q", project, got, want)
		}
	}
}

func TestMaturity_NewLoadAndValidate(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	// Valores válidos: beta, prod y vacío.
	for _, m := range []string{"", "beta", "prod"} {
		p, err := New(NewOptions{Dir: dir, Title: "Madurez " + m, Request: "Petición", Source: "cli", Maturity: m, Now: now})
		if err != nil {
			t.Fatalf("New(%q): %v", m, err)
		}
		wi := fill(t, p, map[string]string{"authorizes_change": "no"})
		if wi.Maturity != m {
			t.Fatalf("Maturity = %q, esperado %q", wi.Maturity, m)
		}
		if issues := Validate(wi); len(issues) > 0 {
			t.Fatalf("Validate(%q): %v", m, issues)
		}
	}

	// New rechaza maturity inválido.
	if _, err := New(NewOptions{Dir: dir, Title: "Inválida", Request: "Petición", Source: "cli", Maturity: "alpha", Now: now}); err == nil {
		t.Fatal("New debía rechazar maturity=alpha")
	}

	// Validate rechaza maturity inválido en frontmatter.
	p := mustNew(t, dir, "Editado inválido", "Petición")
	wi := fill(t, p, map[string]string{"authorizes_change": "no", "maturity": `"staging"`})
	var found bool
	for _, iss := range Validate(wi) {
		if iss.Field == "maturity" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Validate debía rechazar maturity=staging: %v", Validate(wi))
	}
}
