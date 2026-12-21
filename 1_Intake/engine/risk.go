package intake

import (
	"sort"

	bfcore "blackfactory/pkg/bfcore"
)

// RiskZone es una zona del catálogo de 0_Brain (wiki/risk_zones.md).
// Intake, Revisores y Brain comparten el lector y las reglas de bfcore
// para decidir igual ante el mismo proyecto y la misma ruta.
type RiskZone = bfcore.RiskZoneEntry

// LoadRiskZones lee el catálogo de zonas de riesgo de la bóveda (vacío si no
// existe wiki/risk_zones.md; error si la tabla está malformada).
func LoadRiskZones(vaultRoot string) ([]RiskZone, error) {
	return bfcore.LoadRiskZones(vaultRoot)
}

// MatchRiskZones devuelve los IDs de zona (ordenados) que aplican al proyecto y
// cubren alguna ruta afectada. Un proyecto vacío (desconocido) recibe todas.
func MatchRiskZones(zones []RiskZone, project string, affected []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range bfcore.MatchRiskZones(zones, project, affected) {
		if !seen[h.ID] {
			seen[h.ID] = true
			out = append(out, h.ID)
		}
	}
	sort.Strings(out)
	return out
}
