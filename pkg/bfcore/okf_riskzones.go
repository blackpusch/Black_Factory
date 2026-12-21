package bfcore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RiskZoneEntry representa una fila parseada de la tabla "## Catálogo de Zonas de Riesgo" en wiki/risk_zones.md.
type RiskZoneEntry struct {
	ID            string   `json:"id"`
	Project       string   `json:"project"`
	CoversPaths   []string `json:"covers_paths"`
	Level         string   `json:"level"`
	MandatoryGate string   `json:"mandatory_gate"`
	EvidenceG5    string   `json:"evidence_g5,omitempty"`
}

// RiskZoneHit representa una coincidencia estructurada de una zona de riesgo contra los archivos consultados.
type RiskZoneHit struct {
	ID            string   `json:"id"`
	Project       string   `json:"project"`
	Level         string   `json:"level"`
	MatchedPaths  []string `json:"matched_paths"`
	MandatoryGate string   `json:"mandatory_gate"`
}

// ErrRiskZonesNoEntries: la tabla del catálogo existe y está bien formada, pero
// no tiene zonas (un proyecto puede no tener ninguna todavía).
var ErrRiskZonesNoEntries = errors.New("tabla '## Catálogo de Zonas de Riesgo' sin entradas en risk_zones.md")

// ParseRiskZonesCatalog parsea la tabla de 6 columnas bajo "## Catálogo de Zonas de Riesgo"
// en wiki/risk_zones.md, tolerando backticks en los encabezados y en cada celda,
// separando multiples patrones por ',' y ';', normalizando CRÍTICO -> CRITICO,
// y retornando error explicito si una fila dentro de la tabla esta truncada o malformada.
func ParseRiskZonesCatalog(markdown string) ([]RiskZoneEntry, error) {
	lines := strings.Split(NormalizeMarkdownContent(markdown), "\n")
	inSection := false
	headerFound := false
	var entries []RiskZoneEntry

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "## ") {
			if inSection && headerFound {
				break
			}
			headingLower := strings.ToLower(trimmed)
			if strings.Contains(headingLower, "zonas de riesgo") ||
				strings.Contains(headingLower, "catalogo de zonas") ||
				strings.Contains(headingLower, "catálogo de zonas") {
				inSection = true
				continue
			}
			inSection = false
			continue
		}

		if !inSection {
			continue
		}

		if !strings.HasPrefix(trimmed, "|") {
			if headerFound && len(entries) > 0 && trimmed != "" {
				break
			}
			continue
		}

		if !strings.HasSuffix(trimmed, "|") {
			if headerFound {
				return nil, fmt.Errorf("fila de tabla de zonas de riesgo truncada (sin '|' final): %q", trimmed)
			}
			continue
		}

		cells := splitMarkdownTableRow(trimmed)
		if len(cells) < 5 {
			if headerFound {
				return nil, fmt.Errorf("fila de tabla de zonas de riesgo con %d columnas (minimo 5): %q", len(cells), trimmed)
			}
			continue
		}

		if isMarkdownSeparatorRow(cells) {
			continue
		}

		c0 := strings.ToLower(stripCellBackticks(cells[0]))
		c1 := strings.ToLower(stripCellBackticks(cells[1]))
		if !headerFound {
			if c0 == "id" && strings.Contains(c1, "proyecto") {
				headerFound = true
			}
			continue
		}

		id := stripCellBackticks(cells[0])
		proj := stripCellBackticks(cells[1])
		rawPaths := cells[2]
		rawLevel := stripCellBackticks(cells[3])
		gate := strings.TrimSpace(cells[4])
		evidence := ""
		if len(cells) >= 6 {
			evidence = stripCellBackticks(cells[5])
		}

		if id == "" || proj == "" {
			return nil, fmt.Errorf("fila de zona de riesgo con ID o Proyecto vacio: %q", trimmed)
		}

		normLevel, err := normalizeRiskLevel(rawLevel)
		if err != nil {
			return nil, fmt.Errorf("fila %s: %w", id, err)
		}

		covers := parseRiskCoversCell(rawPaths)
		if len(covers) == 0 {
			return nil, fmt.Errorf("fila %s carece de rutas cubiertas (covers_paths)", id)
		}

		entries = append(entries, RiskZoneEntry{
			ID:            id,
			Project:       proj,
			CoversPaths:   covers,
			Level:         normLevel,
			MandatoryGate: gate,
			EvidenceG5:    evidence,
		})
	}

	if headerFound && len(entries) == 0 {
		return nil, ErrRiskZonesNoEntries
	}
	if !headerFound {
		return nil, errors.New("tabla '## Catálogo de Zonas de Riesgo' ausente o sin entradas validas en risk_zones.md")
	}
	return entries, nil
}

func splitMarkdownTableRow(trimmed string) []string {
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|")
	parts := strings.Split(inner, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

func isMarkdownSeparatorRow(cells []string) bool {
	for _, c := range cells {
		clean := strings.Trim(c, " :-")
		if clean != "" {
			return false
		}
	}
	return true
}

func stripCellBackticks(s string) string {
	t := strings.TrimSpace(s)
	t = strings.Trim(t, "`")
	return strings.TrimSpace(t)
}

func parseRiskCoversCell(raw string) []string {
	replaced := strings.ReplaceAll(raw, ";", ",")
	parts := strings.Split(replaced, ",")
	var covers []string
	seen := make(map[string]bool)
	for _, p := range parts {
		c := stripCellBackticks(p)
		norm := NormalizeCoverPath(c)
		if norm == "" {
			continue
		}
		key := strings.ToLower(norm)
		if !seen[key] {
			seen[key] = true
			covers = append(covers, c)
		}
	}
	return covers
}

func normalizeRiskLevel(raw string) (string, error) {
	up := strings.ToUpper(strings.TrimSpace(raw))
	up = strings.ReplaceAll(up, "Í", "I")
	switch up {
	case "CRITICO", "ALTO", "MEDIO", "BAJO":
		return up, nil
	default:
		return "", fmt.Errorf("nivel de riesgo desconocido %q (permitidos: CRITICO, ALTO, MEDIO, BAJO)", raw)
	}
}

// RiskZoneApplies decide si una zona del catálogo aplica a un proyecto. Es la
// única regla de la factoría (Brain, 1_Intake y 4_Revisores la comparten):
//   - "*" declara una zona global;
//   - un proyecto vacío también es global (conservador: ante la duda, más riesgo);
//   - un nombre concreto aplica solo a ese proyecto (black-factory incluido); una
//     lista separada por comas o punto y coma («black-factory, gengiswap») aplica
//     a cada uno de los nombrados;
//   - si no se conoce el proyecto destino, aplican todas (conservador).
func RiskZoneApplies(zoneProject, targetProject string) bool {
	zp, tp := strings.TrimSpace(zoneProject), strings.TrimSpace(targetProject)
	if zp == "" || tp == "" {
		return true
	}
	for _, p := range strings.FieldsFunc(zp, func(r rune) bool { return r == ',' || r == ';' }) {
		p = strings.Trim(strings.TrimSpace(p), "`")
		if p == "*" || strings.EqualFold(p, tp) {
			return true
		}
	}
	return false
}

// LoadRiskZones lee el catálogo de wiki/risk_zones.md de la bóveda (vacío si el
// archivo no existe; error si la tabla está malformada: el riesgo no se adivina).
func LoadRiskZones(vaultRoot string) ([]RiskZoneEntry, error) {
	path := filepath.Join(vaultRoot, "wiki", "risk_zones.md")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := ParseDocument("wiki/risk_zones.md", string(raw))
	if err != nil {
		return nil, err
	}
	zones, err := ParseRiskZonesCatalog(doc.Body)
	if errors.Is(err, ErrRiskZonesNoEntries) {
		return nil, nil // catálogo bien formado, sin zonas
	}
	return zones, err
}

// MatchRiskZones devuelve las zonas que aplican al proyecto y cubren alguno de
// los archivos (rutas relativas al repositorio del proyecto).
func MatchRiskZones(zones []RiskZoneEntry, project string, files []string) []RiskZoneHit {
	if len(zones) == 0 || len(files) == 0 {
		return nil
	}
	normFiles := make([]string, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		norm := NormalizeCoverPath(file)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		normFiles = append(normFiles, norm)
	}
	var hits []RiskZoneHit
	for _, entry := range zones {
		if !RiskZoneApplies(entry.Project, project) {
			continue
		}
		matched := MatchFilesAgainstCovers(entry.CoversPaths, normFiles)
		if len(matched) == 0 {
			continue
		}
		hits = append(hits, RiskZoneHit{
			ID:            entry.ID,
			Project:       entry.Project,
			Level:         entry.Level,
			MatchedPaths:  matched,
			MandatoryGate: entry.MandatoryGate,
		})
	}
	return hits
}

// MatchFilesAgainstCovers devuelve las rutas de normFiles cubiertas por los patrones,
// sin duplicados y ordenadas. La comparación ignora mayúsculas y minúsculas.
func MatchFilesAgainstCovers(covers, normFiles []string) []string {
	if len(covers) == 0 || len(normFiles) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var matched []string
	for _, f := range normFiles {
		for _, pat := range covers {
			if MatchCoverPathFold(pat, f) {
				if !seen[f] {
					seen[f] = true
					matched = append(matched, f)
				}
				break
			}
		}
	}
	sort.Strings(matched)
	return matched
}
