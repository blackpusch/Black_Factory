package intake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TriageResult es el resultado de aplicar el triaje a un WorkItem.
type TriageResult struct {
	ID        string   `json:"id"`
	Lane      string   `json:"lane"`
	Reason    string   `json:"reason"`
	RiskZones []string `json:"risk_zones"`
	TriagedAt string   `json:"triaged_at"`
	Warning   string   `json:"-"`
}

// ErrInputInvalid acompaña a los problemas de los campos del agente.
var ErrInputInvalid = errors.New("campos del agente no válidos")

// Triage valida los campos del agente, asigna el carril, cruza affected_paths
// con las zonas de riesgo de la bóveda (si se indica) y escribe los campos del
// motor (status, lane, lane_reason, risk_zones, triaged_at). Si los campos del
// agente no son válidos devuelve ErrInputInvalid y los problemas.
func Triage(path, vault string, now time.Time) (TriageResult, []Issue, error) {
	wi, err := Load(path)
	if err != nil {
		return TriageResult{}, nil, err
	}
	if issues := ValidateInput(wi); len(issues) > 0 {
		return TriageResult{}, issues, ErrInputInvalid
	}
	dec := Classify(wi)
	res := TriageResult{ID: wi.ID, Lane: dec.Lane, Reason: dec.Reason, TriagedAt: now.Format(time.RFC3339)}
	if vault != "" {
		if info, err := os.Stat(vault); err != nil || !info.IsDir() {
			return res, nil, fmt.Errorf("la bóveda %q no existe o no es un directorio", vault)
		}
		if _, err := os.Stat(filepath.Join(vault, "wiki", "risk_zones.md")); err != nil {
			res.Warning = fmt.Sprintf("%s no tiene wiki/risk_zones.md; no se pueden marcar zonas de riesgo", vault)
		}
		zones, err := LoadRiskZones(vault)
		if err != nil {
			if res.Warning != "" {
				return res, nil, fmt.Errorf("leyendo zonas de riesgo (%s): %w", res.Warning, err)
			}
			return res, nil, fmt.Errorf("leyendo zonas de riesgo: %w", err)
		}
		res.RiskZones = MatchRiskZones(zones, wi.Project, wi.AffectedPaths)
	}
	updated, err := SetFrontmatter(wi.Raw, []string{"status", "lane", "lane_reason", "risk_zones", "triaged_at"}, map[string]string{
		"status":      StatusTriaged,
		"lane":        dec.Lane,
		"lane_reason": Quote(dec.Reason),
		"risk_zones":  InlineList(res.RiskZones),
		"triaged_at":  Quote(res.TriagedAt),
	})
	if err == nil {
		err = WriteAtomic(path, updated)
	}
	if err != nil {
		return res, nil, fmt.Errorf("escribiendo el triaje: %w", err)
	}
	return res, nil, nil
}
