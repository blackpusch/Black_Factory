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
	// Fallback y Fallbacks se usan en orden si el principal agota cuota o supera timeout.
	Fallback  *RoleConfig  `json:"fallback,omitempty"`
	Fallbacks []RoleConfig `json:"fallbacks,omitempty"`
}

// AllFallbacks devuelve la cadena ordenada de respaldos declarados en fallback y fallbacks.
func (rc RoleConfig) AllFallbacks() []RoleConfig {
	var out []RoleConfig
	if rc.Fallback != nil && rc.Fallback.Provider != "" {
		out = append(out, *rc.Fallback)
	}
	for _, fb := range rc.Fallbacks {
		if fb.Provider != "" {
			out = append(out, fb)
		}
	}
	return out
}

// ModelPricing expresa las tarifas en USD por millón de tokens de cada tipo.
type ModelPricing struct {
	InputPerM      float64 `json:"input_per_m,omitempty"`
	CacheReadPerM  float64 `json:"cache_read_per_m,omitempty"`
	CacheWritePerM float64 `json:"cache_write_per_m,omitempty"`
	OutputPerM     float64 `json:"output_per_m,omitempty"`
	ReasoningPerM  float64 `json:"reasoning_per_m,omitempty"`
}

// Config es workflows/models.json.
type Config struct {
	Roles                         map[string]RoleConfig `json:"roles"`
	EnforceDistinctReviewerFamily bool                  `json:"enforce_distinct_reviewer_family"`
	// StaleAfterDays: días sin actividad tras los que una corrida detenida en una
	// etapa intermedia pasa a abandoned (0 = DefaultStaleAfterDays; <0 = nunca).
	StaleAfterDays int                     `json:"stale_after_days,omitempty"`
	Pricing        map[string]ModelPricing `json:"pricing,omitempty"`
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

// EstimateCostUSD usa la tarifa exacta del modelo en minúsculas o el prefijo
// más largo con comodín final. Sin tarifa o sin tokens devuelve (0, false).
func EstimateCostUSD(pricing map[string]ModelPricing, model string, u Usage) (float64, bool) {
	if len(pricing) == 0 || (u.Input == 0 && u.CacheRead == 0 && u.CacheWrite == 0 && u.Output == 0 && u.Reasoning == 0) {
		return 0, false
	}
	model = strings.ToLower(model)
	rate, ok := pricing[model]
	if !ok {
		longest := -1 // "*" también es válido, con prefijo de longitud cero.
		for key, candidate := range pricing {
			prefix, wildcard := strings.CutSuffix(key, "*")
			if wildcard && len(prefix) > longest && strings.HasPrefix(model, prefix) {
				rate = candidate
				longest = len(prefix)
			}
		}
		if longest < 0 {
			return 0, false
		}
	}
	return (float64(u.Input)*rate.InputPerM +
		float64(u.CacheRead)*rate.CacheReadPerM +
		float64(u.CacheWrite)*rate.CacheWritePerM +
		float64(u.Output)*rate.OutputPerM +
		float64(u.Reasoning)*rate.ReasoningPerM) / 1e6, true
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

// checkFreePrimary rechaza un proveedor gratuito como principal de un rol que
// no sea de FreeProviderRoles.
func checkFreePrimary(role string, rc RoleConfig) error {
	return checkFreeRole(role, []RoleConfig{rc}, 0)
}

// BCSX-R29: Revisor gratuito solo con permiso y firma humana

// checkFreeRole comprueba si chain[i] puede ocupar esa posición en la cadena
// completa del rol (chain[0] es el principal). Un proveedor gratuito se admite
// en cualquier posición de FreeProviderRoles; en FreeReviewerRoles, solo como
// respaldo y si detrás no hay ninguno que no sea gratuito.
func checkFreeRole(role string, chain []RoleConfig, i int) error {
	provider := chain[i].Provider
	if !FreeProviders[provider] || FreeProviderRoles[role] {
		return nil
	}
	if !FreeReviewerRoles[role] {
		return fmt.Errorf("el proveedor gratuito %s solo se admite en los roles intake y retro, y como último respaldo de reviewer:security y reviewer:quality, no en %q", provider, role)
	}
	if i == 0 {
		return fmt.Errorf("el proveedor gratuito %s no puede ser el principal de %q: solo se admite como último respaldo", provider, role)
	}
	for _, next := range chain[i+1:] {
		if !FreeProviders[next.Provider] {
			return fmt.Errorf("el proveedor gratuito %s de %q va delante de %s: solo se admite como último respaldo", provider, role, next.Provider)
		}
	}
	return nil
}

// BuildFallbackChains crea la cadena ordenada de agentes de respaldo por rol declarada en models.json.
func BuildFallbackChains(c Config) (map[string][]Agent, error) {
	chains := map[string][]Agent{}
	for role, rc := range c.Roles {
		if err := checkFreePrimary(role, rc); err != nil {
			return nil, err
		}
		fbs := rc.AllFallbacks()
		if len(fbs) == 0 {
			continue
		}
		full := append([]RoleConfig{rc}, fbs...)
		var list []Agent
		for i, f := range fbs {
			if err := checkFreeRole(role, full, i+1); err != nil {
				return nil, fmt.Errorf("respaldo #%d de %s: %w", i+1, role, err)
			}
			a, err := cliAgent(f)
			if err != nil {
				return nil, fmt.Errorf("respaldo #%d de %s: %w", i+1, role, err)
			}
			list = append(list, a)
		}
		chains[role] = list
	}
	return chains, nil
}

// BuildFallbacks crea el primer agente de respaldo de cada rol (compatibilidad con Options.Fallbacks).
func BuildFallbacks(c Config) (map[string]Agent, error) {
	chains, err := BuildFallbackChains(c)
	if err != nil {
		return nil, err
	}
	fb := map[string]Agent{}
	for role, list := range chains {
		if len(list) > 0 {
			fb[role] = list[0]
		}
	}
	return fb, nil
}

// CheckFallbackViability comprueba que cada respaldo del chef deje al menos un
// candidato de otra familia en cada rol revisor cuando enforce_distinct_reviewer_family está activo.
// Los gratuitos no cuentan: una configuración que solo es viable gracias a ellos es inválida.
func CheckFallbackViability(agents map[string]Agent, chains map[string][]Agent) error {
	for _, chefCand := range chains["chef"] {
		cf := chefCand.Family()
		if cf == "" || cf == FamilyMock {
			continue
		}
		var blocked []string
		for _, role := range RequiredRoles {
			if !strings.HasPrefix(role, "reviewer:") {
				continue
			}
			cands := append([]Agent{agents[role]}, chains[role]...)
			ok := false
			for _, rc := range cands {
				if rc != nil && !IsFreeAgent(rc) && (rc.Family() == FamilyMock || rc.Family() != cf) {
					ok = true
					break
				}
			}
			if !ok {
				blocked = append(blocked, role)
			}
		}
		if len(blocked) > 0 {
			sort.Strings(blocked)
			return fmt.Errorf("el respaldo del chef %s (%s) dejaría sin revisor independiente a %s", chefCand.Name(), cf, strings.Join(blocked, ", "))
		}
	}
	return nil
}

// BuildAgents crea los agentes de cada rol resolviendo las CLI instaladas.
func BuildAgents(c Config) (map[string]Agent, error) {
	agents := map[string]Agent{}
	for _, role := range RequiredRoles {
		rc, ok := c.Roles[role]
		if !ok || rc.Provider == "" {
			return nil, fmt.Errorf("models.json no asigna proveedor al rol %q", role)
		}
		if err := checkFreePrimary(role, rc); err != nil {
			return nil, err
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

// BCSX-R15: Familias distintas para constructor y revisores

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
	if err := checkFreePrimary(role, rc); err != nil {
		return nil, err
	}
	return cliAgent(rc)
}

// BuildRoleChain crea el agente principal y los respaldos de un rol opcional
// (p. ej. retro); si models.json no lo declara, usa los de def.
func BuildRoleChain(c Config, role, def string) ([]Agent, error) {
	rc, ok := c.Roles[role]
	if !ok || rc.Provider == "" {
		rc, ok = c.Roles[def]
		if !ok || rc.Provider == "" {
			return nil, fmt.Errorf("models.json no asigna proveedor a %q ni a %q", role, def)
		}
	}
	full := append([]RoleConfig{rc}, rc.AllFallbacks()...)
	var list []Agent
	for i, r := range full {
		if err := checkFreeRole(role, full, i); err != nil {
			return nil, err
		}
		a, err := cliAgent(r)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			return nil, fmt.Errorf("respaldo #%d de %s: %w", i, role, err)
		}
		list = append(list, a)
	}
	return list, nil
}
