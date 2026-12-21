package bfcore

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOKFEnginesWithoutSQLite(t *testing.T) {
	for _, module := range []string{
		"pkg/bfcore", "1_Intake/engine", "2_Spec_Writer/engine", "3_Builder/engine",
		"4_Revisores/engine", "5_Cycle_Approver/engine", "6_Filtro_de_Riesgo/engine",
	} {
		t.Run(module, func(t *testing.T) {
			dir := filepath.Join("..", "..", module)
			for _, name := range []string{"go.mod", "go.sum"} {
				path := filepath.Join(dir, name)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				for _, dep := range []string{"blackfactory/brain", "modernc.org/sqlite", "modernc.org/libc"} {
					if strings.Contains(string(data), dep) {
						t.Errorf("%s conserva la dependencia %s", path, dep)
					}
				}
			}

			// go.work puede resolver imports ausentes del go.mod, incluso en los tests.
			cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps", "-test", "./...")
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, out)
			}
			for _, dep := range strings.Fields(string(out)) {
				if dep == "blackfactory/brain" || strings.HasPrefix(dep, "blackfactory/brain/") || strings.HasPrefix(dep, "modernc.org/") {
					t.Errorf("dependencia inesperada: %s", dep)
				}
			}
		})
	}
}

func TestOKFParseDocument(t *testing.T) {
	const raw = `---
id: guia
title: "Guía #1" # comentario
type: wiki
status: active
tags: [uno, dos]
covers_paths:
  - src/
decisions: ["a, b", c]
---
[Inicio](../index.md)
`
	doc, err := ParseDocument(`.\wiki\guia.md`, "\ufeff"+strings.ReplaceAll(raw, "\n", "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !doc.HasFrontmatter || doc.RelPath != "wiki/guia.md" || doc.Raw != raw ||
		doc.BodyStartLine != 11 || doc.Body != "[Inicio](../index.md)\n" ||
		len(doc.Links) != 1 || doc.Links[0].Line != 11 {
		t.Fatalf("documento inesperado: %+v", doc)
	}
	m := doc.Meta
	if m.ID != "guia" || m.Title != "Guía #1" || !slices.Equal(m.Tags, []string{"uno", "dos"}) ||
		!slices.Equal(m.CoversPaths, []string{"src/"}) || !slices.Equal(m.ExtraLists["decisions"], []string{"a, b", "c"}) {
		t.Fatalf("metadatos inesperados: %+v", m)
	}
	if issues := ValidateDocumentMeta(doc); len(issues) != 0 {
		t.Fatalf("metadatos válidos rechazados: %+v", issues)
	}
}

func TestOKFMalformedFrontmatter(t *testing.T) {
	for _, raw := range []string{"---\nid: sin-cierre", "---\ntags: [uno\n---", "---\n- sin clave\n---"} {
		if _, err := ParseDocument("doc.md", raw); !errors.Is(err, ErrMalformedFrontmatter) {
			t.Errorf("ParseDocument(%q) devolvió %v, se esperaba ErrMalformedFrontmatter", raw, err)
		}
	}
}

func TestOKFRelativeLinks(t *testing.T) {
	body := "[web](https://example.org) ![img](img.png) [local](#a) `[inline](a.md)`\n" +
		"~~~\n[código](b.md)\n~~~\n[Guía](../guia.md?v=2#uso)"
	want := Link{Text: "Guía", Target: "../guia.md?v=2#uso", Path: "../guia.md", Anchor: "uso", Line: 12}
	if got := ExtractRelativeLinks(body, 8); !slices.Equal(got, []Link{want}) {
		t.Fatalf("enlaces = %+v, se esperaba solo %+v", got, want)
	}
}

const okfCatalogHeader = `## Catálogo de Zonas de Riesgo
| ID | Proyecto | covers_paths | Nivel | Compuerta | Evidencia |
| --- | --- | --- | --- | --- | --- |
`

func TestOKFInitAndValidateVault(t *testing.T) {
	schemas := t.TempDir()
	root := filepath.Join(t.TempDir(), "vault")
	for _, name := range []string{"AGENTS", "index", "constitution", "risk_zones"} {
		content := "---\nid: " + name + "\ntitle: Prueba\ntype: wiki\nstatus: active\nupdated_at: \"YYYY-MM-DD\"\n---\n"
		switch name {
		case "index":
			content += "[Zonas](wiki/risk_zones.md)\n"
		case "risk_zones":
			content += okfCatalogHeader
		}
		if err := os.WriteFile(filepath.Join(schemas, name+".template.md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := InitVault(root, schemas); err != nil {
		t.Fatal(err)
	}
	report, err := ValidateVault(root)
	if err != nil || !report.OK || report.FilesChecked != 5 || report.DocsParsed != 5 {
		t.Fatalf("ValidateVault inicial = %+v, %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".index", "brain.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("la inicialización y validación deben dejar brain.db ausente, stat = %v", err)
	}
	docs, err := LoadVaultDocs(root)
	if err != nil || len(docs) != 5 || docs[4].RelPath != "wiki/risk_zones.md" {
		t.Fatalf("LoadVaultDocs = %+v, %v", docs, err)
	}
	if _, err := time.Parse(time.DateOnly, docs[4].Meta.UpdatedAt); err != nil {
		t.Fatalf("fecha de plantilla sin sustituir: %v", err)
	}
	if zones, err := LoadRiskZones(root); err != nil || len(zones) != 0 {
		t.Fatalf("catálogo vacío = %+v, %v", zones, err)
	}

	// La reinicialización debe conservar los cambios locales, incluso un enlace roto.
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# Guía\n[rota](falta.md)"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InitVault(root, schemas); err != nil {
		t.Fatal(err)
	}
	report, err = ValidateVault(root)
	if err != nil || report.OK || len(report.Issues) != 1 || report.Issues[0].Code != IssueBrokenLink ||
		report.Issues[0].File != "AGENTS.md" || report.Issues[0].Line != 2 {
		t.Fatalf("ValidateVault tras reinicializar = %+v, %v", report, err)
	}
}

func TestOKFScanG4(t *testing.T) {
	const personal = "/home/" + "persona"
	issues := ScanG4(`wiki\guia.md`, "inicio\r"+personal+"/archivo")
	if len(issues) != 1 || issues[0].Code != IssueG4Violation || issues[0].File != "wiki/guia.md" ||
		issues[0].Line != 2 || issues[0].Message == "" || strings.Contains(issues[0].Message, personal) {
		t.Fatalf("hallazgos G4 inesperados: %+v", issues)
	}
}

func TestOKFParseRiskZonesCatalog(t *testing.T) {
	if _, err := ParseRiskZonesCatalog(okfCatalogHeader); !errors.Is(err, ErrRiskZonesNoEntries) {
		t.Fatalf("catálogo vacío: se esperaba ErrRiskZonesNoEntries, se obtuvo %v", err)
	}
	for _, bad := range []string{"# Sin tabla", okfCatalogHeader + "| RZ-1 | demo | src/ |"} {
		if _, err := ParseRiskZonesCatalog(bad); err == nil || errors.Is(err, ErrRiskZonesNoEntries) {
			t.Errorf("catálogo inválido %q: error inesperado %v", bad, err)
		}
	}
	zones, err := ParseRiskZonesCatalog(okfCatalogHeader + "| RZ-1 | demo | `src/`; docs/**, SRC/ | CRÍTICO | PR | guia.md |")
	if err != nil || len(zones) != 1 || zones[0].ID != "RZ-1" || zones[0].Level != "CRITICO" ||
		zones[0].EvidenceG5 != "guia.md" || !slices.Equal(zones[0].CoversPaths, []string{"src/", "docs/**"}) {
		t.Fatalf("catálogo = %+v, %v", zones, err)
	}
}

func TestOKFLoadRiskZones(t *testing.T) {
	root := t.TempDir()
	if zones, err := LoadRiskZones(root); err != nil || len(zones) != 0 {
		t.Fatalf("archivo ausente = %+v, %v", zones, err)
	}
	path := filepath.Join(root, "wiki", "risk_zones.md")
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(okfCatalogHeader+"| RZ-1 | demo |"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRiskZones(root); err == nil || errors.Is(err, ErrRiskZonesNoEntries) {
		t.Fatalf("una fila truncada debe invalidar el catálogo, error = %v", err)
	}
}

func TestOKFMatchRiskZones(t *testing.T) {
	zones := []RiskZoneEntry{
		{ID: "local", Project: "uno; demo", CoversPaths: []string{"src/**"}, Level: "ALTO", MandatoryGate: "PR"},
		{ID: "otra", Project: "otro", CoversPaths: []string{"src/"}},
		{ID: "global", Project: "*", CoversPaths: []string{"*.md"}},
	}
	files := []string{`src\z.go`, "./src/z.go", "src/a.go", "README.md", "otro.txt"}
	hits := MatchRiskZones(zones, "DEMO", files)
	if len(hits) != 2 || hits[0].ID != "local" || hits[0].Level != "ALTO" || hits[0].MandatoryGate != "PR" ||
		!slices.Equal(hits[0].MatchedPaths, []string{"src/a.go", "src/z.go"}) ||
		hits[1].ID != "global" || !slices.Equal(hits[1].MatchedPaths, []string{"README.md"}) {
		t.Fatalf("coincidencias inesperadas: %+v", hits)
	}
	if all := MatchRiskZones(zones, "", files); len(all) != 3 {
		t.Fatalf("con proyecto desconocido deben aplicar las tres zonas: %+v", all)
	}
}
