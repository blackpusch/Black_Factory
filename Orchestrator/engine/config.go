package orchestrator

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// RoleConfig asigna un proveedor (y opcionalmente un modelo o binario) a un rol.
type RoleConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Binary   string `json:"binary,omitempty"`
}

// Config es workflows/models.json.
type Config struct {
	Roles                         map[string]RoleConfig `json:"roles"`
	EnforceDistinctReviewerFamily bool                  `json:"enforce_distinct_reviewer_family"`
}

// Roles obligatorios del pipeline.
var RequiredRoles = []string{"intake", "spec", "prep", "chef", "reviewer:security", "reviewer:quality", "reviewer:ux", "reviewer:ui"}

// LoadConfig lee la configuración de modelos.
func LoadConfig(path string) (Config, error) {
	var c Config
	raw, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// BuildAgents crea los agentes de cada rol resolviendo las CLI instaladas.
func BuildAgents(c Config) (map[string]Agent, error) {
	agents := map[string]Agent{}
	for _, role := range RequiredRoles {
		rc, ok := c.Roles[role]
		if !ok || rc.Provider == "" {
			return nil, fmt.Errorf("models.json no asigna proveedor al rol %q", role)
		}
		bin := rc.Binary
		if bin == "" {
			p, err := LookPath(rc.Provider)
			if err != nil {
				return nil, err
			}
			bin = p
		}
		agents[role] = CLIAgent{Provider: rc.Provider, Binary: bin, Model: rc.Model}
	}
	if c.EnforceDistinctReviewerFamily {
		if err := CheckDistinctFamilies(agents); err != nil {
			return nil, err
		}
	}
	return agents, nil
}

// CheckDistinctFamilies exige que ningún revisor sea de la familia del
// constructor (chef): un revisor del mismo modelo comparte sus puntos ciegos.
func CheckDistinctFamilies(agents map[string]Agent) error {
	chef, ok := agents["chef"]
	if !ok {
		return fmt.Errorf("falta el agente del rol chef")
	}
	var bad []string
	for role, a := range agents {
		if strings.HasPrefix(role, "reviewer:") && a.Family() == chef.Family() && a.Family() != FamilyMock {
			bad = append(bad, role)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		return fmt.Errorf("los revisores %s son de la misma familia que el constructor (%s): cambia su proveedor en models.json", strings.Join(bad, ", "), chef.Family())
	}
	return nil
}
