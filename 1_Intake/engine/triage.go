package intake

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
// rsc-harness, skills/suggest): FTD por defecto si el trabajo es acotado;
// ASDD si el cambio es grande o varias decisiones se condicionan entre sí;
// CONSULTA si no se autoriza cambio; ACLARAR si la autorización es dudosa.
// Presupone un WorkItem que ya superó Validate.
func Classify(wi WorkItem) Decision {
	switch wi.AuthorizesChange {
	case AuthNo:
		return Decision{LaneConsulta, "la petición solo pide evaluar opciones o recomendar un enfoque"}
	case AuthUnclear:
		return Decision{LaneAclarar, "no está claro que el usuario autorice el cambio: " + wi.ClarificationQuestion}
	}
	large := wi.ScopeSize == ScopeLarge
	inter := wi.DecisionsInterdependent == "true"
	switch {
	case large && inter:
		return Decision{LaneASDD, "cambio grande con decisiones abiertas que se condicionan entre sí"}
	case large:
		return Decision{LaneASDD, "cambio grande"}
	case inter:
		return Decision{LaneASDD, "varias decisiones abiertas se condicionan entre sí"}
	}
	return Decision{LaneFTD, "trabajo acotado sin decisiones interdependientes"}
}
