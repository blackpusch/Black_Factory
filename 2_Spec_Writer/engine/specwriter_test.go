package specwriter

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

var now = time.Date(2026, 11, 26, 15, 0, 0, 0, time.UTC)

// newVault crea una bóveda real de 0_Brain desde los esquemas del repo.
func newVault(t *testing.T) string {
	t.Helper()
	v := filepath.Join(t.TempDir(), "vault")
	if err := bfcore.InitVault(v, filepath.Join("..", "..", "0_Brain", "schemas")); err != nil {
		t.Fatal(err)
	}
	return v
}

// triagedWI crea un WorkItem, rellena los campos del agente y lo tría como haría `intake triage`.
func triagedWI(t *testing.T, title, request string, fields map[string]string, decisions ...string) string {
	t.Helper()
	p, err := intake.New(intake.NewOptions{Dir: t.TempDir(), Title: title, Request: request, Source: "cli", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	var keys []string
	for k := range fields {
		keys = append(keys, k)
	}
	s, _ := intake.SetFrontmatter(string(raw), keys, fields)
	for _, d := range decisions {
		s = strings.Replace(s, intake.SectionDecision+"\n", intake.SectionDecision+"\n- "+d+"\n", 1)
	}
	os.WriteFile(p, []byte(s), 0o644)
	wi, err := intake.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if issues := intake.ValidateInput(wi); len(issues) > 0 {
		t.Fatalf("WorkItem de prueba inválido: %v", issues)
	}
	dec := intake.Classify(wi)
	s, _ = intake.SetFrontmatter(wi.Raw, []string{"status", "lane", "lane_reason", "triaged_at"}, map[string]string{
		"status": intake.StatusTriaged, "lane": dec.Lane, "lane_reason": intake.Quote(dec.Reason), "triaged_at": intake.Quote(now.Format(time.RFC3339)),
	})
	os.WriteFile(p, []byte(s), 0o644)
	return p
}

func ftdWI(t *testing.T) string {
	return triagedWI(t, "Total en el CSV de pedidos", "Añade una columna al CSV de pedidos con el total que ya muestra la pantalla",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[src/export/orders_csv.py]"})
}

func asddWI(t *testing.T) string {
	return triagedWI(t, "Exportar pedidos por organización", "Permite exportar pedidos por organización",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true"},
		"Qué pedidos puede ver cada rol — condiciona: la consulta del export", "Columnas del archivo según el rol — condiciona: las pruebas de aceptación")
}

func replaceSection(t *testing.T, path, heading, content string) {
	t.Helper()
	raw, _ := os.ReadFile(path)
	s := string(raw)
	i := strings.Index(s, heading+"\n")
	if i < 0 {
		t.Fatalf("no está %s", heading)
	}
	j := strings.Index(s[i+len(heading):], "\n## ")
	end := len(s)
	if j >= 0 {
		end = i + len(heading) + j + 1
	}
	s = s[:i] + heading + "\n\n" + content + "\n\n" + s[end:]
	os.WriteFile(path, []byte(s), 0o644)
}

func setFM(t *testing.T, path string, kv map[string]string) {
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
	os.WriteFile(path, []byte(s), 0o644)
}

func mustGate(t *testing.T, path string, contentOnly bool) Report {
	t.Helper()
	r, err := Gate(path, contentOnly)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func hasIssue(r Report, section string) bool {
	for _, i := range r.Issues {
		if i.Section == section {
			return true
		}
	}
	return false
}

func TestFTD_Lifecycle(t *testing.T) {
	vault := newVault(t)
	p, err := New(NewOptions{WorkItemPath: ftdWI(t), Vault: vault, Project: "pedidos", Author: "Ana", Branch: "feat/total-csv", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(vault, "projects", "pedidos", "ftd", "total-en-el-csv-de-pedidos.md"); p != want {
		t.Fatalf("ruta %s, esperada %s", p, want)
	}
	raw, _ := os.ReadFile(p)
	for _, w := range []string{"type: ftd", "status: in-progress", "work_item: WI-20261126-001", `author: "Ana"`, "covers_paths: [src/export/orders_csv.py]", "## Intent", "## Evidence"} {
		if !strings.Contains(string(raw), w) {
			t.Fatalf("falta %q:\n%s", w, raw)
		}
	}
	// La bóveda sigue siendo válida para brain verify con el documento nuevo.
	if rep, err := bfcore.ValidateVault(vault); err != nil || !rep.OK {
		t.Fatalf("bfcore.ValidateVault: %v %+v", err, rep.Issues)
	}

	r := mustGate(t, p, false)
	if r.OK || !hasIssue(r, "## Intent") || !hasIssue(r, "## Checklist") {
		t.Fatalf("esqueleto vacío debía fallar en Intent y Checklist: %+v", r.Issues)
	}
	replaceSection(t, p, "## Intent", "Exponer el total por pedido en el CSV para conciliación contable.")
	replaceSection(t, p, "## Scope", "Dentro: columna `total`. Fuera: cambiar formato de otras columnas.")
	replaceSection(t, p, "## Checklist", "- [x] Añadir columna total — test test_csv_total pasa")
	replaceSection(t, p, "## Next", "Abrir PR.")
	if r := mustGate(t, p, false); r.OK || !hasIssue(r, "## Evidence") {
		t.Fatalf("tarea hecha sin evidencia debía fallar: %+v", r.Issues)
	}
	replaceSection(t, p, "## Evidence", "- test_csv_total: 1 passed")
	if r := mustGate(t, p, false); !r.OK {
		t.Fatalf("FTD completo debía pasar: %+v", r.Issues)
	}
	replaceSection(t, p, "## Checklist", "- [x] Añadir columna total — test pasa\n- [ ] Documentar columna — README actualizado")
	setFM(t, p, map[string]string{"status": "done"})
	if r := mustGate(t, p, false); r.OK || !hasIssue(r, "## Checklist") {
		t.Fatalf("done con tareas abiertas debía fallar: %+v", r.Issues)
	}
}

func TestASDD_SpecGateAndApproval(t *testing.T) {
	vault := newVault(t)
	p, err := New(NewOptions{WorkItemPath: asddWI(t), Vault: vault, Project: "pedidos", Author: "Ana", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, filepath.Join("pedidos", "specs", "exportar-pedidos-por-organizacion.md")) {
		t.Fatalf("ruta inesperada %s", p)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "- [ ] Qué pedidos puede ver cada rol") || !strings.Contains(string(raw), "status: draft") {
		t.Fatalf("decisiones no heredadas o status incorrecto:\n%s", raw)
	}

	r := mustGate(t, p, true)
	for _, sec := range []string{"## What the user can do", "## Expected result", "## Out of scope", "## Open decisions"} {
		if !hasIssue(r, sec) {
			t.Fatalf("falta problema en %s: %+v", sec, r.Issues)
		}
	}
	replaceSection(t, p, "## What the user can do", "Un gestor descarga un CSV con los pedidos de su organización.")
	replaceSection(t, p, "## Expected result", "CSV con columnas id, fecha, total.\n\nReference: respuesta de ejemplo en docs/export_ejemplo.csv aprobada por Ana.")
	replaceSection(t, p, "## What it must respect", "Permisos por rol existentes.")
	replaceSection(t, p, "## How it proves it", "Tests de aceptación por rol.")
	replaceSection(t, p, "## Out of scope", "Exportar a Excel.")
	if r := mustGate(t, p, true); r.OK || !hasIssue(r, "## Open decisions") {
		t.Fatalf("decisiones sin resolver debían bloquear: %+v", r.Issues)
	}
	replaceSection(t, p, "## Open decisions", "- [x] Qué pedidos puede ver cada rol — solo los de su organización\n- [x] Columnas según el rol — iguales para todos")
	if r := mustGate(t, p, true); !r.OK {
		t.Fatalf("spec completa debía pasar el gate de contenido: %+v", r.Issues)
	}
	if r := mustGate(t, p, false); r.OK || !hasIssue(r, "status") {
		t.Fatalf("sin aprobar debía fallar el gate completo: %+v", r.Issues)
	}
	if err := Approve(p, "", now); err == nil {
		t.Fatal("aprobar sin --by debía fallar")
	}
	if err := Approve(p, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if r := mustGate(t, p, false); !r.OK || r.Status != StatusApproved {
		t.Fatalf("spec aprobada debía pasar: %+v", r)
	}
	if rep, err := bfcore.ValidateVault(vault); err != nil || !rep.OK {
		t.Fatalf("bfcore.ValidateVault: %v %+v", err, rep.Issues)
	}
}

// Una spec recién generada por New trae las decisiones heredadas sin
// recomendación: «sí» no vale y se resuelven con texto propio.
func TestDecideInheritedDecisionsFromNew(t *testing.T) {
	p, err := New(NewOptions{WorkItemPath: asddWI(t), Vault: newVault(t), Project: "pedidos", Author: "Ana", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if out := mustDecide(t, p, "sí\nlo que acordó el equipo\n\n", 1); !strings.Contains(out, "no tiene recomendación") {
		t.Fatalf("sin recomendación, «sí» no se admite:\n%s", out)
	}
	mustDecide(t, p, "lo mismo para todos\n", 0)
	spec := readFile(t, p)
	for _, want := range []string{") — lo que acordó el equipo\n", ") — lo mismo para todos\n", "decisions_seeded: 2\n", "status: draft\n"} {
		if strings.Count(spec, want) != 1 {
			t.Fatalf("%q debe aparecer una vez:\n%s", want, spec)
		}
	}
	if r := mustGate(t, p, true); hasIssue(r, "## Open decisions") {
		t.Fatalf("decisiones resueltas: %+v", r.Issues)
	}
}

func TestApproveRefusesIncompleteSpec(t *testing.T) {
	vault := newVault(t)
	p, _ := New(NewOptions{WorkItemPath: asddWI(t), Vault: vault, Project: "pedidos", Now: now})
	if err := Approve(p, "Ana", now); err == nil || !strings.Contains(err.Error(), "gate de contenido") {
		t.Fatalf("una spec incompleta no se puede aprobar: %v", err)
	}
}

func TestNewRejectsNonBuildLanesAndDuplicates(t *testing.T) {
	vault := newVault(t)
	consulta := triagedWI(t, "Elegir cola", "¿Qué librería de colas conviene?", map[string]string{"authorizes_change": "no"})
	if _, err := New(NewOptions{WorkItemPath: consulta, Vault: vault, Project: "p", Now: now}); err == nil {
		t.Fatal("CONSULTA no debe generar documento")
	}
	draft, _ := intake.New(intake.NewOptions{Dir: t.TempDir(), Title: "Sin triar", Request: "r", Source: "cli", Now: now})
	if _, err := New(NewOptions{WorkItemPath: draft, Vault: vault, Project: "p", Now: now}); err == nil {
		t.Fatal("un WorkItem sin triar no debe generar documento")
	}
	if _, err := New(NewOptions{WorkItemPath: ftdWI(t), Vault: vault, Project: "p", Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := New(NewOptions{WorkItemPath: ftdWI(t), Vault: vault, Project: "p", Now: now}); err == nil {
		t.Fatal("un segundo documento con el mismo título no debe sobrescribir el primero")
	}
	if _, err := New(NewOptions{WorkItemPath: ftdWI(t), Vault: filepath.Join(vault, "nope"), Project: "p", Now: now}); err == nil {
		t.Fatal("bóveda inexistente debe fallar")
	}
	if _, err := New(NewOptions{WorkItemPath: ftdWI(t), Vault: vault, Project: "Mal Proyecto", Now: now}); err == nil {
		t.Fatal("proyecto con formato inválido debe fallar")
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Exportar pedidos por organización": "exportar-pedidos-por-organizacion",
		"  ¿Añadir ÑANDÚ?  ":                "anadir-nandu",
		"CSV: total / IVA (2026)":           "csv-total-iva-2026",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Fatalf("Slugify(%q) = %q, esperado %q", in, got, want)
		}
	}
	if len(Slugify(strings.Repeat("palabra ", 20))) > 60 {
		t.Fatal("slug demasiado largo")
	}
}

func TestGateIgnoresFencedRequestContent(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Con checklist en la petición", "## Checklist\n- [x] algo hecho\n[enlace](no/existe.md)",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"})
	p, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "p", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	r := mustGate(t, p, false)
	if !hasIssue(r, "## Intent") || !hasIssue(r, "## Checklist") {
		t.Fatalf("el contenido de la petición citada no debe contar como propio: %+v", r.Issues)
	}
	if rep, _ := bfcore.ValidateVault(vault); !rep.OK {
		t.Fatalf("los enlaces dentro de la petición citada no deben romper la bóveda: %+v", rep.Issues)
	}
}

// readySpec deja una spec ASDD con contenido completo (decisiones resueltas).
func readySpec(t *testing.T) (vault, path string) {
	t.Helper()
	vault = newVault(t)
	p, err := New(NewOptions{WorkItemPath: asddWI(t), Vault: vault, Project: "pedidos", Author: "Ana", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, p, "## What the user can do", "Un gestor descarga los pedidos de su organización.")
	replaceSection(t, p, "## Expected result", "CSV con id y total.\nReference: ejemplo aprobado.")
	replaceSection(t, p, "## What it must respect", "Permisos por rol.")
	replaceSection(t, p, "## How it proves it", "Tests de aceptación.")
	replaceSection(t, p, "## Out of scope", "Excel.")
	replaceSection(t, p, "## Open decisions", "- [x] Qué pedidos ve cada rol — los de su organización\n- [x] Columnas según el rol — iguales")
	if r := mustGate(t, p, true); !r.OK {
		t.Fatalf("spec de prueba incompleta: %+v", r.Issues)
	}
	return vault, p
}

func TestApprovalIsBoundToContent(t *testing.T) {
	_, p := readySpec(t)
	if err := Approve(p, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if r := mustGate(t, p, false); !r.OK {
		t.Fatalf("recién aprobada debía pasar: %+v", r.Issues)
	}
	replaceSection(t, p, "## Expected result", "CSV con id, total y datos personales.\nReference: otra.")
	if r := mustGate(t, p, false); r.OK || !hasIssue(r, "status") {
		t.Fatalf("un cambio tras la aprobación debe invalidarla: %+v", r.Issues)
	}
	if err := Approve(p, "Ana", now); err != nil {
		t.Fatal(err)
	}
	if r := mustGate(t, p, false); !r.OK {
		t.Fatalf("tras re-aprobar debía pasar: %+v", r.Issues)
	}
}

func TestManualApprovalEditWithoutHashFails(t *testing.T) {
	_, p := readySpec(t)
	setFM(t, p, map[string]string{"status": "approved", "approved_by": `"Ana"`, "approved_at": `"x"`})
	if r := mustGate(t, p, false); r.OK {
		t.Fatal("editar el frontmatter a mano sin approval_hash válido no debe pasar el gate")
	}
}

func TestInlineTripleBackticksDoNotHideOpenDecisions(t *testing.T) {
	_, p := readySpec(t)
	replaceSection(t, p, "## Open decisions", "```json``` es el formato\n- [ ] Qué pedidos ve cada rol\n- [ ] Columnas según el rol")
	if r := mustGate(t, p, true); r.OK || !hasIssue(r, "## Open decisions") {
		t.Fatalf("```json``` inline no abre un fence: las decisiones abiertas deben contar: %+v", r.Issues)
	}
}

func TestSeededDecisionsCannotBeDeleted(t *testing.T) {
	_, p := readySpec(t)
	replaceSection(t, p, "## Open decisions", "- Columnas")
	if r := mustGate(t, p, true); r.OK || !hasIssue(r, "## Open decisions") {
		t.Fatalf("borrar decisiones sembradas debe fallar: %+v", r.Issues)
	}
}

func TestTasksRequireCheckOrResolution(t *testing.T) {
	_, p := readySpec(t)
	replaceSection(t, p, "## Open decisions", "- [x] Qué pedidos ve cada rol\n- [x] Columnas — iguales")
	if r := mustGate(t, p, true); r.OK || !hasIssue(r, "## Open decisions") {
		t.Fatalf("decisión resuelta sin «— resolución» debe fallar: %+v", r.Issues)
	}
	vault := newVault(t)
	f, _ := New(NewOptions{WorkItemPath: ftdWI(t), Vault: vault, Project: "p", Now: now})
	replaceSection(t, f, "## Intent", "x")
	replaceSection(t, f, "## Scope", "x")
	replaceSection(t, f, "## Next", "x")
	replaceSection(t, f, "## Checklist", "- [x] hecho")
	replaceSection(t, f, "## Evidence", "algo")
	if r := mustGate(t, f, false); r.OK || !hasIssue(r, "## Checklist") {
		t.Fatalf("tarea sin «— comprobación» debe fallar: %+v", r.Issues)
	}
}

func TestLinksInTitleAndDecisionsKeepVaultValid(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Ver [guía](guia.md) de export", "Permite exportar",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "true"},
		"Formato según [rfc](rfc.md) — condiciona: el parser", "Columnas — condiciona: las pruebas")
	p, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "p", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if rep, _ := bfcore.ValidateVault(vault); !rep.OK {
		t.Fatalf("enlaces del título/decisiones no deben romper la bóveda: %+v", rep.Issues)
	}
	replaceSection(t, p, "## Out of scope", "Ver [otra spec](no-existe.md).")
	found := false
	for _, i := range mustGate(t, p, true).Issues {
		found = found || strings.Contains(i.Message, "enlace relativo roto")
	}
	if !found {
		t.Fatal("el gate debe detectar enlaces relativos rotos")
	}
}

func TestDecisionWithDependencyNeedsResolution(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Export", "Permite exportar",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false"},
		"Qué pedidos ve cada rol — condiciona: la consulta del export")
	p, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "p", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "- [ ] Qué pedidos ve cada rol (condiciona: la consulta del export)\n") {
		t.Fatalf("siembra:\n%s", raw)
	}
	// Marcar [x] sin resolución no basta, ni con el formato sembrado ni con el del WorkItem.
	for _, line := range []string{"- [x] Qué pedidos ve cada rol (condiciona: la consulta del export)", "- [x] Qué pedidos ve cada rol — condiciona: la consulta del export"} {
		replaceSection(t, p, "## Open decisions", line)
		if r := mustGate(t, p, true); r.OK || !hasIssue(r, "## Open decisions") {
			t.Fatalf("%q no está resuelta: %+v", line, r)
		}
	}
	replaceSection(t, p, "## Open decisions", "- [x] Qué pedidos ve cada rol — condiciona: la consulta del export — solo los de su organización")
	if r := mustGate(t, p, true); hasIssue(r, "## Open decisions") {
		t.Fatalf("resuelta: %+v", r.Issues)
	}
}

func TestFTDCarriesIndependentDecisions(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Botón", "Cambia el botón",
		map[string]string{"authorizes_change": "yes", "scope_size": "large", "decisions_interdependent": "false", "affected_paths": "[src/]"},
		"Color del botón primario")
	p, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "p", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.ToSlash(p), "/ftd/") {
		t.Fatalf("una decisión independiente no abre ASDD: %s", p)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "- [ ] Decisión: Color del botón primario") {
		t.Fatalf("la decisión debe viajar al FTD:\n%s", raw)
	}
	replaceSection(t, p, "## Intent", "x")
	replaceSection(t, p, "## Scope", "Dentro: botón.\n\n- [ ] Decisión: Color del botón primario")
	replaceSection(t, p, "## Checklist", "- [ ] Cambiar color — captura")
	replaceSection(t, p, "## Next", "Construir.")
	if r := mustGate(t, p, false); r.OK || !hasIssue(r, "## Scope") {
		t.Fatalf("decisión sin resolver debe bloquear: %+v", r)
	}
	replaceSection(t, p, "## Scope", "Dentro: botón.\n\n- [x] Decisión: Color del botón primario — azul corporativo")
	if r := mustGate(t, p, false); !r.OK {
		t.Fatalf("resuelta: %+v", r.Issues)
	}
}

func TestPromoteFTDToSpecKeepsWork(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Columna margen en el export", "Añade la columna margen al export de pedidos",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[src/export/]"})
	ftd, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "pedidos", Author: "Ana", Branch: "bf/columna-margen-en-el-export", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, ftd, "## Intent", "Exponer el margen.")
	replaceSection(t, ftd, "## Scope", "Dentro: columna margen.")
	replaceSection(t, ftd, "## Checklist", "- [x] Añadir columna margen — el CSV tiene la cabecera margen\n- [ ] Documentar columna — README actualizado")
	replaceSection(t, ftd, "## Evidence", "- Añadir columna margen: `grep -q margen out.csv` → código de salida 0 (gengis 01, intento 1, commit abc)")
	replaceSection(t, ftd, "## Next", "Documentar.")
	dec := "Quién puede ver el margen — condiciona: el filtro de la consulta y las pruebas de aceptación por rol"
	bad := []PromoteOptions{
		{FTDPath: ftd, WorkItemPath: wi, Decision: "Quién ve el margen", Contradicts: "x"},
		{FTDPath: ftd, WorkItemPath: wi, Decision: dec},
	}
	for _, o := range bad {
		o.Now = now
		if _, err := Promote(o); err == nil {
			t.Fatalf("debía fallar: %+v", o)
		}
	}
	res, err := Promote(PromoteOptions{FTDPath: ftd, WorkItemPath: wi, Decision: dec, Contradicts: "wiki/decisiones.md: solo finanzas ve márgenes", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.DoneTasks != 1 || res.PriorBranch != "bf/columna-margen-en-el-export" || !strings.HasSuffix(res.Spec, filepath.Join("pedidos", "specs", "columna-margen-en-el-export.md")) {
		t.Fatalf("%+v", res)
	}
	// Mismo WorkItem, ahora ASDD, con la decisión y la nota.
	w, err := intake.Load(wi)
	if err != nil || w.Lane != intake.LaneASDD || len(w.OpenDecisions) != 1 || !strings.Contains(w.Raw, "Promovido de FTD a ASDD") {
		t.Fatalf("WorkItem: %+v %v", w, err)
	}
	if issues := intake.Validate(w); len(issues) > 0 {
		t.Fatalf("el WorkItem debe seguir válido: %v", issues)
	}
	// La spec trae la decisión, la decisión contradicha y el trabajo hecho.
	raw, _ := os.ReadFile(res.Spec)
	s := string(raw)
	for _, want := range []string{"- [ ] Quién puede ver el margen (condiciona: el filtro de la consulta", "decisions_seeded: 1", "Exponer el margen.",
		"solo finanzas ve márgenes", "- Añadir columna margen — el CSV tiene la cabecera margen", "grep -q margen out.csv",
		`prior_branch: "bf/columna-margen-en-el-export"`, "build task --from"} {
		if !strings.Contains(s, want) {
			t.Fatalf("falta %q en la spec:\n%s", want, s)
		}
	}
	if strings.Contains(s, "Documentar columna") {
		t.Fatal("las tareas pendientes no son trabajo hecho")
	}
	// El FTD queda promovido y ya no pasa su gate.
	if r := mustGate(t, ftd, false); r.OK || !hasIssue(r, "status") {
		t.Fatalf("FTD promovido: %+v", r)
	}
	if _, err := Promote(PromoteOptions{FTDPath: ftd, WorkItemPath: wi, Decision: dec, Contradicts: "x", Now: now}); err == nil {
		t.Fatal("no se promueve dos veces")
	}
	// La spec solo se aprueba resolviendo la decisión.
	for h, c := range map[string]string{"## Expected result": "CSV con margen.\nReference: ejemplo aprobado.", "## Out of scope": "Excel."} {
		replaceSection(t, res.Spec, h, c)
	}
	// El material del FTD va citado: no basta, el autor escribe su contenido.
	if r := mustGate(t, res.Spec, true); !hasIssue(r, "## How it proves it") || !hasIssue(r, "## What it must respect") {
		t.Fatalf("el material citado no cuenta como contenido propio: %+v", r.Issues)
	}
	raw, _ = os.ReadFile(res.Spec)
	s = string(raw)
	for h, c := range map[string]string{"## What the user can do": "Finanzas descarga el margen.", "## What it must respect": "La restricción de márgenes por rol.", "## How it proves it": "Test de acceso por rol."} {
		s = strings.Replace(s, h+"\n", h+"\n\n"+c+"\n", 1)
	}
	os.WriteFile(res.Spec, []byte(s), 0o644)
	if r := mustGate(t, res.Spec, true); r.OK || !hasIssue(r, "## Open decisions") {
		t.Fatalf("decisión sin resolver: %+v", r)
	}
	raw, _ = os.ReadFile(res.Spec)
	os.WriteFile(res.Spec, []byte(strings.Replace(string(raw), "- [ ] Quién puede ver el margen (condiciona: el filtro de la consulta y las pruebas de aceptación por rol)",
		"- [x] Quién puede ver el margen (condiciona: el filtro de la consulta y las pruebas de aceptación por rol) — solo finanzas", 1)), 0o644)
	if r := mustGate(t, res.Spec, true); !r.OK {
		t.Fatalf("spec promovida completa: %+v", r.Issues)
	}
	if rep, _ := bfcore.ValidateVault(vault); !rep.OK {
		t.Fatalf("la bóveda debe seguir válida: %+v", rep.Issues)
	}
}

func TestPromoteResumesAfterInterruptionAndKeepsAllEvidence(t *testing.T) {
	vault := newVault(t)
	wi := triagedWI(t, "Margen por rol", "Añade el margen al export",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[src/export/]"})
	ftd, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "pedidos", Author: "Ana", Branch: "bf/margen-por-rol", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	replaceSection(t, ftd, "## Intent", "Exponer el margen.")
	replaceSection(t, ftd, "## Scope", "Dentro: margen.")
	replaceSection(t, ftd, "## Checklist", "- [x] Añadir margen — test del CSV")
	replaceSection(t, ftd, "## Evidence", "Se ejecutó la suite completa del export.\n\n1. go test ./export → 0\n2. revisión manual del CSV")
	replaceSection(t, ftd, "## Next", "Seguir.")
	before, _ := os.ReadFile(ftd)
	o := PromoteOptions{FTDPath: ftd, WorkItemPath: wi, Decision: "Quién ve el margen — condiciona: el filtro por rol", Contradicts: "solo finanzas ve márgenes", Now: now}
	res, err := Promote(o)
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := os.ReadFile(res.Spec)
	for _, w := range []string{"Se ejecutó la suite completa del export.", "1. go test ./export → 0", "2. revisión manual del CSV"} {
		if !strings.Contains(string(spec), w) {
			t.Fatalf("falta evidencia %q:\n%s", w, spec)
		}
	}
	// Interrupción simulada antes de marcar el FTD: el reintento reanuda.
	os.WriteFile(ftd, before, 0o644)
	res2, err := Promote(o)
	if err != nil || res2.Spec != res.Spec {
		t.Fatalf("el reintento debe reanudar con la misma spec: %+v %v", res2, err)
	}
	w, _ := intake.Load(wi)
	if len(w.OpenDecisions) != 1 {
		t.Fatalf("la decisión no se duplica al reanudar: %v", w.OpenDecisions)
	}
	if specs, _ := filepath.Glob(filepath.Join(vault, "projects", "pedidos", "specs", "*.md")); len(specs) != 1 {
		t.Fatalf("una sola spec: %v", specs)
	}
	if r := mustGate(t, ftd, false); r.OK {
		t.Fatal("el FTD debe quedar promovido")
	}
}

const (
	decRoles = "Quién ve el aviso — condiciona: el filtro por rol"
	decDatos = "Cuánto se guarda el registro — condiciona: la tarea de limpieza"
)

// pendingFTD deja un FTD redactado, listo para promover, con las decisiones
// heredadas que se indiquen en su WorkItem.
func pendingFTD(t *testing.T, inherited ...string) (vault, ftd string, o PromotePendingOptions) {
	t.Helper()
	vault = newVault(t)
	wi := triagedWI(t, "Aviso de caducidad", "Muestra un aviso antes de caducar",
		map[string]string{"authorizes_change": "yes", "scope_size": "bounded", "decisions_interdependent": "false", "affected_paths": "[src/avisos/]"}, inherited...)
	ftd, err := New(NewOptions{WorkItemPath: wi, Vault: vault, Project: "avisos", Author: "Ana", Branch: "bf/aviso-de-caducidad", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.ToSlash(ftd), "/ftd/") {
		t.Fatalf("la prueba parte de un FTD: %s", ftd)
	}
	replaceSection(t, ftd, "## Intent", "Avisar antes de caducar.")
	replaceSection(t, ftd, "## Checklist", "- [ ] Mostrar el aviso — test del aviso")
	replaceSection(t, ftd, "## Next", "Construir.")
	return vault, ftd, PromotePendingOptions{FTDPath: ftd, WorkItemPath: wi, Decisions: []string{decRoles, decDatos},
		Reason: "el pedido no dice quién lo ve ni cuánto se guarda", Now: now}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// checkPending comprueba el estado final: WorkItem en ASDD con exactamente
// want, una sola spec con todas pendientes, FTD promovido y bóveda válida.
func checkPending(t *testing.T, vault string, o PromotePendingOptions, res PromoteResult, want ...string) {
	t.Helper()
	w, err := intake.Load(o.WorkItemPath)
	if err != nil || w.Lane != intake.LaneASDD {
		t.Fatalf("el WorkItem debe quedar en ASDD: %q %v", w.Lane, err)
	}
	if got := strings.Join(w.OpenDecisions, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("decisiones del WorkItem:\n%s\nesperadas:\n%s", got, strings.Join(want, "\n"))
	}
	if issues := intake.Validate(w); len(issues) > 0 {
		t.Fatalf("WorkItem inválido: %v", issues)
	}
	specs, _ := filepath.Glob(filepath.Join(vault, "projects", "avisos", "specs", "*.md"))
	if len(specs) != 1 || specs[0] != res.Spec {
		t.Fatalf("una sola spec (%s): %v", res.Spec, specs)
	}
	spec := readFile(t, res.Spec)
	if n := strings.Count(strings.Join(sectionLines(spec, "## Open decisions"), "\n"), "- [ ] "); n != len(want) {
		t.Fatalf("%d decisiones pendientes en la spec, esperadas %d:\n%s", n, len(want), spec)
	}
	for _, d := range want {
		if what, dep, ok := intake.ParseDecision(d); ok {
			d = what + " (condiciona: " + dep + ")"
		}
		if n := strings.Count(spec, "- [ ] "+d+"\n"); n != 1 {
			t.Fatalf("%q aparece %d veces en la spec:\n%s", d, n, spec)
		}
	}
	d, err := bfcore.ParseDocument("spec.md", spec)
	if err != nil || d.Meta.Status != StatusDraft || d.Meta.Extra["decisions_seeded"] != strconv.Itoa(len(want)) {
		t.Fatalf("spec: status=%s decisions_seeded=%s %v", d.Meta.Status, d.Meta.Extra["decisions_seeded"], err)
	}
	if r := mustGate(t, o.FTDPath, false); r.OK || r.Status != StatusPromoted {
		t.Fatalf("el FTD debe quedar promovido: %+v", r)
	}
	for name, s := range map[string]string{"WorkItem": w.Raw, "spec": spec} {
		if n := strings.Count(s, "al redactar el FTD aparecieron decisiones pendientes"); n != 1 {
			t.Fatalf("%s: la nota aparece %d veces:\n%s", name, n, s)
		}
		if !strings.Contains(s, o.Reason) || strings.Contains(s, "contradi") {
			t.Fatalf("%s: debe dar el motivo y no hablar de contradicción:\n%s", name, s)
		}
	}
	if rep, err := bfcore.ValidateVault(vault); err != nil || !rep.OK {
		t.Fatalf("la bóveda debe seguir válida: %v %+v", err, rep.Issues)
	}
}

func TestPromotePendingSeveralDecisions(t *testing.T) {
	vault, _, o := pendingFTD(t, "Color del aviso")
	res, err := PromotePending(o)
	if err != nil {
		t.Fatal(err)
	}
	if res.PriorBranch != "bf/aviso-de-caducidad" || res.FTD != o.FTDPath || res.WorkItem != o.WorkItemPath {
		t.Fatalf("%+v", res)
	}
	checkPending(t, vault, o, res, "Color del aviso", decRoles, decDatos)
}

func TestPromotePendingSingleDecision(t *testing.T) {
	vault, _, o := pendingFTD(t)
	o.Decisions = o.Decisions[:1]
	res, err := PromotePending(o)
	if err != nil {
		t.Fatal(err)
	}
	checkPending(t, vault, o, res, decRoles)
}

func TestPromotePendingDoesNotDuplicateDecisions(t *testing.T) {
	// El WorkItem ya tenía la primera, sin decir qué condiciona, y el redactor
	// repite la segunda con otra redacción de espacios, mayúsculas y salto.
	vault, _, o := pendingFTD(t, "Quién ve el aviso")
	o.Decisions = append(o.Decisions, "cuánto se  guarda\nel registro — condiciona: otra cosa")
	res, err := PromotePending(o)
	if err != nil {
		t.Fatal(err)
	}
	checkPending(t, vault, o, res, decRoles, decDatos)
}

func TestPromotePendingRejectsInvalidInputWithoutChanges(t *testing.T) {
	vault, ftd, o := pendingFTD(t)
	ftdBefore, wiBefore := readFile(t, ftd), readFile(t, o.WorkItemPath)
	for name, change := range map[string]func(*PromotePendingOptions){
		"sin condiciona":           func(o *PromotePendingOptions) { o.Decisions = []string{"Quién ve el aviso"} },
		"una válida y otra no":     func(o *PromotePendingOptions) { o.Decisions = []string{decRoles, "Cuánto se guarda"} },
		"condiciona vacío":         func(o *PromotePendingOptions) { o.Decisions = []string{"Quién ve el aviso — condiciona: "} },
		"el WorkItem no la leería": func(o *PromotePendingOptions) { o.Decisions = []string{decRoles, "<b>Plazo</b> — condiciona: el aviso"} },
		"sin decisiones":           func(o *PromotePendingOptions) { o.Decisions = nil },
		"sin motivo":               func(o *PromotePendingOptions) { o.Reason = " " },
	} {
		bad := o
		change(&bad)
		if _, err := PromotePending(bad); err == nil {
			t.Fatalf("%s: debía rechazarse", name)
		}
		if readFile(t, ftd) != ftdBefore || readFile(t, o.WorkItemPath) != wiBefore {
			t.Fatalf("%s: un rechazo no debe cambiar archivos", name)
		}
		if specs, _ := filepath.Glob(filepath.Join(vault, "projects", "avisos", "specs", "*.md")); len(specs) != 0 {
			t.Fatalf("%s: un rechazo no debe crear la spec: %v", name, specs)
		}
	}
}

func TestPromotePendingResumesAfterEachCut(t *testing.T) {
	for _, cut := range []string{"tras el WorkItem", "tras la spec", "tras marcar el FTD"} {
		t.Run(cut, func(t *testing.T) {
			vault, ftd, o := pendingFTD(t, "Color del aviso")
			ftdBefore := readFile(t, ftd)
			first, err := PromotePending(o)
			if err != nil {
				t.Fatal(err)
			}
			wiAfter, specAfter := readFile(t, o.WorkItemPath), readFile(t, first.Spec)
			// Se deshacen los pasos que el corte no dejó hacer.
			if cut != "tras marcar el FTD" {
				if err := os.WriteFile(ftd, []byte(ftdBefore), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if cut == "tras el WorkItem" {
				if err := os.Remove(first.Spec); err != nil {
					t.Fatal(err)
				}
			}
			res, err := PromotePending(o)
			if err != nil || res != first {
				t.Fatalf("la reanudación debe terminar igual: %+v %v", res, err)
			}
			if readFile(t, o.WorkItemPath) != wiAfter || readFile(t, res.Spec) != specAfter {
				t.Fatal("la reanudación no debe cambiar lo ya hecho")
			}
			checkPending(t, vault, o, res, "Color del aviso", decRoles, decDatos)
		})
	}
}

func TestPromotePendingResumeAddsNewDecisionToExistingSpec(t *testing.T) {
	vault, ftd, o := pendingFTD(t)
	ftdBefore := readFile(t, ftd)
	o.Decisions = []string{decRoles}
	first, err := PromotePending(o)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(ftd, []byte(ftdBefore), 0o644)
	o.Decisions = []string{decRoles, decDatos}
	res, err := PromotePending(o)
	if err != nil || res.Spec != first.Spec {
		t.Fatalf("%+v %v", res, err)
	}
	w, _ := intake.Load(o.WorkItemPath)
	if strings.Join(w.OpenDecisions, "\n") != decRoles+"\n"+decDatos {
		t.Fatalf("WorkItem: %v", w.OpenDecisions)
	}
	spec := readFile(t, res.Spec)
	for _, want := range []string{"- [ ] Quién ve el aviso (condiciona: el filtro por rol)\n", "- [ ] Cuánto se guarda el registro (condiciona: la tarea de limpieza)\n", "decisions_seeded: 2\n"} {
		if strings.Count(spec, want) != 1 {
			t.Fatalf("%q debe aparecer una vez:\n%s", want, spec)
		}
	}
	if specs, _ := filepath.Glob(filepath.Join(vault, "projects", "avisos", "specs", "*.md")); len(specs) != 1 {
		t.Fatalf("una sola spec: %v", specs)
	}
}

func TestPromotePendingRejectsForeignSpec(t *testing.T) {
	vault, _, o := pendingFTD(t)
	wiBefore := readFile(t, o.WorkItemPath)
	foreign := filepath.Join(vault, "projects", "avisos", "specs", "aviso-de-caducidad.md")
	if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, []byte("ajena"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PromotePending(o); err == nil {
		t.Fatal("una spec de otro origen no se reutiliza")
	}
	if readFile(t, foreign) != "ajena" || readFile(t, o.WorkItemPath) != wiBefore {
		t.Fatal("no debe tocar la spec ajena ni el WorkItem")
	}
}
