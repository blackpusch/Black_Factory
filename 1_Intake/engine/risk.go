package intake

import (
	"sort"

	brain "blackfactory/brain"
)

// RiskZone es una zona del catálogo de 0_Brain (wiki/risk_zones.md). El lector
// y la regla de aplicación son los de Brain (brain.LoadRiskZones,
// brain.RiskZoneApplies): 1_Intake, 4_Revisores y Brain deciden igual para el
// mismo proyecto y la misma ruta.
type RiskZone = brain.RiskZoneEntry

// LoadRiskZones lee el catálogo de zonas de riesgo de la bóveda (vacío si no
// existe wiki/risk_zones.md; error si la tabla está malformada).
func LoadRiskZones(vaultRoot string) ([]RiskZone, error) {
	return brain.LoadRiskZones(vaultRoot)
}

// MatchRiskZones devuelve los IDs de zona (ordenados) que aplican al proyecto y
// cubren alguna ruta afectada. Un proyecto vacío (desconocido) recibe todas.
func MatchRiskZones(zones []RiskZone, project string, affected []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range brain.MatchRiskZones(zones, project, affected) {
		if !seen[h.ID] {
			seen[h.ID] = true
			out = append(out, h.ID)
		}
	}
	sort.Strings(out)
	return out
}
