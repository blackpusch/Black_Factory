package reviewers

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// BCSX-R24: Bloque «Para la persona» del informe

// HumanHeading abre el bloque opcional del final de un informe con lo que la
// persona del HITL necesita para revisar rápido (idea adaptada de pr-agent,
// MIT: review_priority_files, estimated_effort, failure_modes y
// ticket_compliance_check). Es informativo: no cambia el veredicto.
const HumanHeading = "## Para la persona"

// Límites del bloque «Para la persona».
const (
	MaxPriorityFiles = 5
	MaxFailureModes  = 3
	MaxFTDItems      = 20
)

// Cumplimiento de un punto del documento aprobado.
const (
	FTDMet      = "cumple"
	FTDNotMet   = "no cumple"
	FTDNeedsHum = "persona" // no se puede juzgar leyendo el código
)

// FailureMode es una forma concreta en que el cambio podría fallar tras
// integrarse y lo que lo detectaría.
type FailureMode struct {
	What     string `json:"what"`
	Where    string `json:"where"`
	Trigger  string `json:"trigger"`
	Detected string `json:"detected_by"`
}

// FTDItem es el cumplimiento de un punto del documento aprobado.
type FTDItem struct {
	Status string `json:"status"` // cumple | no cumple | persona
	Item   string `json:"item"`
}

// Human es el bloque «Para la persona» de un informe.
type Human struct {
	Priority []string      `json:"priority,omitempty"` // archivos que mirar primero
	Effort   int           `json:"effort,omitempty"`   // esfuerzo de revisión 1-5
	Failures []FailureMode `json:"failure_modes,omitempty"`
	FTD      []FTDItem     `json:"ftd,omitempty"`
	// Dropped guarda las entradas descartadas (formato no válido, por encima
	// de un límite o, en prioridad, archivos que no están entre los cambiados)
	// en review/<rol>.json, para depurar. El gate solo muestra cuántas son.
	Dropped []string `json:"dropped,omitempty"`
}

// empty indica que el bloque no trae ninguna entrada válida.
func (h *Human) empty() bool {
	return len(h.Priority) == 0 && h.Effort == 0 && len(h.Failures) == 0 && len(h.FTD) == 0
}

var (
	reHumanLine = regexp.MustCompile(`^- (prioridad|esfuerzo|fallo|ftd): (.+)$`)
	reSep       = regexp.MustCompile(` (?:—|--) `)
)

// ParseHuman lee las líneas del bloque «Para la persona»:
//
//   - prioridad: ruta/a.go, ruta/b.go
//   - esfuerzo: 3
//   - fallo: qué — dónde — cuándo — qué lo detectaría
//   - ftd: cumple|no cumple|persona — punto del documento
//
// El bloque es informativo, así que nunca invalida el informe: cada entrada
// que no cumple el formato o supera un límite se descarta y se cuenta en
// Dropped. En «fallo», las rayas de más quedan en la última parte. Devuelve
// nil si el bloque no trae ninguna línea.
func ParseHuman(lines []string) *Human {
	if len(lines) == 0 {
		return nil
	}
	h := &Human{}
	for _, l := range lines {
		m := reHumanLine.FindStringSubmatch(strings.TrimRight(l, " "))
		if m == nil {
			h.Dropped = append(h.Dropped, strings.TrimSpace(l))
			continue
		}
		val := strings.TrimSpace(m[2])
		switch m[1] {
		case "prioridad":
			added := false
			for _, f := range strings.Split(val, ",") {
				f = strings.Trim(strings.TrimSpace(f), "`'\"")
				switch {
				case f == "" || slices.Contains(h.Priority, f):
				case len(h.Priority) == MaxPriorityFiles:
					h.Dropped = append(h.Dropped, "prioridad sobrante: "+f)
					added = true
				default:
					h.Priority = append(h.Priority, f)
					added = true
				}
			}
			if !added {
				h.Dropped = append(h.Dropped, strings.TrimSpace(l))
			}
		case "esfuerzo":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 5 || h.Effort != 0 {
				h.Dropped = append(h.Dropped, strings.TrimSpace(l))
				continue
			}
			h.Effort = n
		case "fallo":
			p := reSep.Split(val, 4)
			if len(p) != 4 || hasEmpty(p) || len(h.Failures) == MaxFailureModes {
				h.Dropped = append(h.Dropped, strings.TrimSpace(l))
				continue
			}
			h.Failures = append(h.Failures, FailureMode{What: strings.TrimSpace(p[0]), Where: strings.TrimSpace(p[1]),
				Trigger: strings.TrimSpace(p[2]), Detected: strings.TrimSpace(p[3])})
		case "ftd":
			p := reSep.Split(val, 2)
			if len(p) == 2 {
				p[0] = strings.TrimSpace(p[0])
			}
			if len(p) != 2 || (p[0] != FTDMet && p[0] != FTDNotMet && p[0] != FTDNeedsHum) || strings.TrimSpace(p[1]) == "" ||
				len(h.FTD) == MaxFTDItems {
				h.Dropped = append(h.Dropped, strings.TrimSpace(l))
				continue
			}
			h.FTD = append(h.FTD, FTDItem{Status: p[0], Item: strings.TrimSpace(p[1])})
		}
	}
	return h
}

// FilterPriority conserva solo los archivos de prioridad que están entre los
// cambiados del paquete y mueve los demás a Dropped, sin invalidar el informe.
func (h *Human) FilterPriority(changed []string) {
	if h == nil || len(h.Priority) == 0 {
		return
	}
	var kept []string
	for _, f := range h.Priority {
		if slices.Contains(changed, f) {
			kept = append(kept, f)
		} else {
			h.Dropped = append(h.Dropped, "prioridad fuera del paquete: "+f)
		}
	}
	h.Priority = kept
}

func hasEmpty(p []string) bool {
	for _, s := range p {
		if strings.TrimSpace(s) == "" {
			return true
		}
	}
	return false
}

// Brief reúne los bloques «Para la persona» de los informes vigentes.
type Brief struct {
	Priority []string      `json:"priority,omitempty"`
	Effort   int           `json:"effort,omitempty"` // el mayor declarado
	Failures []FailureMode `json:"failure_modes,omitempty"`
	FTD      []FTDItem     `json:"ftd,omitempty"`
	From     []string      `json:"from,omitempty"`    // revisores que lo aportaron
	Dropped  int           `json:"dropped,omitempty"` // entradas descartadas en total (solo el número)
}

// MergeBrief une los bloques de varios informes sin repetir.
func MergeBrief(reports []Report) Brief {
	var b Brief
	for _, r := range reports {
		h := r.Human
		if h == nil || (h.empty() && len(h.Dropped) == 0) {
			continue
		}
		b.From = append(b.From, r.Reviewer)
		for _, f := range h.Priority {
			if !slices.Contains(b.Priority, f) {
				b.Priority = append(b.Priority, f)
			}
		}
		b.Effort = max(b.Effort, h.Effort)
		b.Dropped += len(h.Dropped)
		for _, f := range h.Failures {
			if !slices.Contains(b.Failures, f) {
				b.Failures = append(b.Failures, f)
			}
		}
		for _, f := range h.FTD {
			if !slices.Contains(b.FTD, f) {
				b.FTD = append(b.FTD, f)
			}
		}
	}
	return b
}

// Empty indica si no hay nada que mostrar.
func (b Brief) Empty() bool {
	return len(b.Priority) == 0 && b.Effort == 0 && len(b.Failures) == 0 && len(b.FTD) == 0 && b.Dropped == 0
}

// Render devuelve el bloque como texto para la terminal o un informe.
func (b Brief) Render() string {
	if b.Empty() {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "Para la persona (de %s; informativo)\n", strings.Join(b.From, ", "))
	if len(b.Priority) > 0 {
		fmt.Fprintf(&s, "  Mira primero: %s\n", strings.Join(b.Priority, ", "))
	}
	if b.Effort > 0 {
		fmt.Fprintf(&s, "  Esfuerzo de revisión: %d de 5\n", b.Effort)
	}
	for _, f := range b.Failures {
		fmt.Fprintf(&s, "  Puede fallar: %s — en %s — cuando %s — lo detectaría: %s\n", f.What, f.Where, f.Trigger, f.Detected)
	}
	for _, st := range []string{FTDNotMet, FTDNeedsHum, FTDMet} {
		for _, f := range b.FTD {
			if f.Status == st {
				fmt.Fprintf(&s, "  Documento [%s]: %s\n", f.Status, f.Item)
			}
		}
	}
	if b.Dropped > 0 {
		if b.Dropped == 1 {
			s.WriteString("  Aviso: 1 línea de «Para la persona» descartada por formato\n")
		} else {
			fmt.Fprintf(&s, "  Aviso: %d líneas de «Para la persona» descartadas por formato\n", b.Dropped)
		}
	}
	return s.String()
}
