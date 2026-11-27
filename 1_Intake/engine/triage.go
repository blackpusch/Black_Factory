package intake

import (
	"fmt"
	"regexp"
	"strings"
)

// Carriles posibles tras el triaje.
const (
	LaneFTD      = "FTD"      // trabajo acotado: alcance, tareas y evidencia.
	LaneASDD     = "ASDD"     // cambio grande o decisiones interdependientes: spec aprobada antes del plan.
	LaneConsulta = "CONSULTA" // solo pide evaluar o recomendar: no pasa a construcción.
	LaneAclarar  = "ACLARAR"  // no está claro que se autorice el cambio: preguntar al usuario.
)

// Decision es el resultado determinista del triaje.
type Decision struct {
	Lane   string `json:"lane"`
	Reason string `json:"reason"`
}

// Classify aplica la regla de carril de Black Factory (derivada de
// rsc-harness, skills/suggest). ASDD exige una razón concreta: una decisión
// abierta que condiciona la implementación o un criterio de aceptación
// («— condiciona: …»), o varias decisiones que se condicionan entre sí. El
// tamaño no basta: un cambio grande sin decisiones abiertas es FTD y se
// divide en tareas; la revisión humana la decide el diff final
// (6_Filtro_de_Riesgo). CONSULTA si no se autoriza cambio; ACLARAR si la
// autorización es dudosa. Presupone un WorkItem que ya superó Validate.
func Classify(wi WorkItem) Decision {
	switch wi.AuthorizesChange {
	case AuthNo:
		return Decision{LaneConsulta, "la petición solo pide evaluar opciones o recomendar un enfoque"}
	case AuthUnclear:
		return Decision{LaneAclarar, "no está claro que el usuario autorice el cambio: " + wi.ClarificationQuestion}
	}
	if wi.DecisionsInterdependent == "true" {
		return Decision{LaneASDD, fmt.Sprintf("%d decisiones abiertas se condicionan entre sí (la primera: %s)", len(wi.OpenDecisions), wi.OpenDecisions[0])}
	}
	for _, d := range wi.OpenDecisions {
		if what, dep, ok := ParseDecision(d); ok {
			return Decision{LaneASDD, fmt.Sprintf("decisión abierta «%s» que condiciona: %s", what, dep)}
		}
	}
	if wi.ScopeSize == ScopeLarge {
		return Decision{LaneFTD, "cambio grande sin decisiones abiertas que condicionen la implementación: FTD dividido en tareas pequeñas; el filtro de riesgo decidirá la revisión humana según el diff"}
	}
	return Decision{LaneFTD, "trabajo acotado sin decisiones abiertas que condicionen la implementación"}
}

var reDecision = regexp.MustCompile(`(?i)^(.+?)\s*(?:—|–|--)\s*condiciona\s*:\s*(.+)$`)

// MentionsDependency indica si una decisión intenta declarar una dependencia
// («condiciona»), bien o mal formada.
// Busca la palabra completa: «formato condicional» no es una dependencia.
func MentionsDependency(s string) bool { return reDependencyWord.MatchString(s) }

var reDependencyWord = regexp.MustCompile(`(?i)\bcondiciona\b`)

// ParseDecision separa una decisión abierta con dependencia explícita:
// «<decisión> — condiciona: <implementación o criterio de aceptación>».
func ParseDecision(s string) (what, dependsOn string, ok bool) {
	m := reDecision.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil || strings.TrimSpace(m[1]) == "" || strings.TrimSpace(m[2]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), true
}
