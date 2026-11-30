package intake

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	brain "blackfactory/brain"
)

// RiskZone es una fila del catálogo de wiki/risk_zones.md de la bóveda de 0_Brain.
type RiskZone struct {
	ID    string   `json:"id"`
	Level string   `json:"level"`
	Paths []string `json:"paths"`
}

var (
	reZoneRow  = regexp.MustCompile("^\\|\\s*`?(RZ-[A-Za-z0-9_-]+)`?\\s*\\|")
	reBacktick = regexp.MustCompile("`([^`]+)`")
)

// LoadRiskZones lee el catálogo de zonas de riesgo de la bóveda. Si la bóveda
// no tiene wiki/risk_zones.md devuelve una lista vacía sin error.
func LoadRiskZones(vaultRoot string) ([]RiskZone, error) {
	raw, err := os.ReadFile(filepath.Join(vaultRoot, "wiki", "risk_zones.md"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var zones []RiskZone
	for _, line := range strings.Split(string(raw), "\n") {
		m := reZoneRow.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		cols := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cols) < 4 {
			continue
		}
		z := RiskZone{ID: m[1], Level: strings.Trim(strings.TrimSpace(cols[3]), "`")}
		for _, p := range reBacktick.FindAllStringSubmatch(cols[2], -1) {
			z.Paths = append(z.Paths, p[1])
		}
		if len(z.Paths) > 0 {
			zones = append(zones, z)
		}
	}
	return zones, nil
}

// MatchRiskZones devuelve los IDs de zona (ordenados) cuyas rutas cubren alguna ruta afectada.
func MatchRiskZones(zones []RiskZone, affected []string) []string {
	seen := map[string]bool{}
	for _, z := range zones {
		for _, pat := range z.Paths {
			for _, f := range affected {
				if brain.MatchCoverPath(pat, f) {
					seen[z.ID] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
