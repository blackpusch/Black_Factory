package orchestrator

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// RoleConfig asigna un proveedor (y opcionalmente un modelo o binario) a un rol.
type RoleConfig struct {
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	Binary         string `json:"binary,omitempty"`
	Effort         string `json:"effort,omitempty"` // low | medium | high | xhigh (codex, agy)
	Swarm          bool   `json:"swarm,omitempty"`  // análisis coordinado en agy
	TimeoutMinutes int    `json:"timeout_minutes,omitempty"`
	// Fallback se usa si el principal agota su cuota (y no rompe la regla de familias).
	Fallback *RoleConfig `json:"fallback,omitempty"`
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

func cliAgent(rc RoleConfig) (Agent, error) {
	if rc.Swarm && rc.Provider != "agy" {
		return nil, fmt.Errorf("swarm requiere el proveedor agy")
	}
	bin := rc.Binary
	if bin == "" {
		p, err := LookPath(rc.Provider)
		if err != nil {
			return nil, err
		}
		bin = p
	}
	return CLIAgent{
		Provider: rc.Provider,
		Binary:   bin,
		Model:    rc.Model,
		Effort:   rc.Effort,
		Swarm:    rc.Swarm,
		Timeout:  time.Duration(rc.TimeoutMinutes) * time.Minute,
	}, nil
}

// BuildFallbacks crea los agentes de respaldo declarados en models.json.
func BuildFallbacks(c Config) (map[string]Agent, error) {
	fb := map[string]Agent{}
	for role, rc := range c.Roles {
		if rc.Fallback == nil || rc.Fallback.Provider == "" {
			continue
		}
		a, err := cliAgent(*rc.Fallback)
		if err != nil {
			return nil, fmt.Errorf("respaldo de %s: %w", role, err)
		}
		fb[role] = a
	}
	return fb, nil
}

// BuildAgents crea los agentes de cada rol resolviendo las CLI instaladas.
func BuildAgents(c Config) (map[string]Agent, error) {
	agents := map[string]Agent{}
	for _, role := range RequiredRoles {
		rc, ok := c.Roles[role]
		if !ok || rc.Provider == "" {
			return nil, fmt.Errorf("models.json no asigna proveedor al rol %q", role)
		}
		a, err := cliAgent(rc)
		if err != nil {
			return nil, err
		}
		agents[role] = a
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

// BuildRoleAgent crea el agente de un rol opcional (p. ej. retro); si
// models.json no lo declara, usa el de def.
func BuildRoleAgent(c Config, role, def string) (Agent, error) {
	rc, ok := c.Roles[role]
	if !ok || rc.Provider == "" {
		rc, ok = c.Roles[def]
		if !ok || rc.Provider == "" {
			return nil, fmt.Errorf("models.json no asigna proveedor a %q ni a %q", role, def)
		}
	}
	return cliAgent(rc)
}
