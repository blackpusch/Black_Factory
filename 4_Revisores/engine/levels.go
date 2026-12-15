package reviewers

import (
	"fmt"
	"sort"
	"strconv"

	bfcore "blackfactory/pkg/bfcore"
)

// Niveles de riesgo por ruta (.blackfactory.json, clave "levels"). B es el
// nivel por defecto: el de cualquier archivo que no cubre ningún patrón.
const (
	LevelA = bfcore.LevelA
	LevelB = bfcore.LevelB
	LevelC = bfcore.LevelC
	LevelD = bfcore.LevelD
)

// levelRank ordena los niveles por severidad: D > C > B > A.
var levelRank = map[string]int{LevelA: 0, LevelB: 1, LevelC: 2, LevelD: 3}

// BCSX-R01: Niveles A–D desde la base

// ResolveLevel devuelve el nivel de un archivo: el más severo (D > C > B > A)
// entre los niveles cuyos patrones (semántica de covers_paths) lo cubren; sin
// coincidencia, B.
func ResolveLevel(levels map[string][]string, file string) string {
	best := ""
	for lvl, pats := range levels {
		if _, ok := levelRank[lvl]; !ok {
			continue
		}
		for _, p := range pats {
			if bfcore.MatchCoverPath(p, file) {
				if best == "" || levelRank[lvl] > levelRank[best] {
					best = lvl
				}
				break
			}
		}
	}
	if best == "" {
		return LevelB
	}
	return best
}

// resolveLevels calcula el nivel máximo de los archivos cambiados ("B" si no
// hay archivos) y los archivos de cada nivel A, C y D (B no se lista).
func resolveLevels(levels map[string][]string, files []string) (string, map[string][]string) {
	top := LevelB
	var byLevel map[string][]string
	for i, f := range files {
		lvl := ResolveLevel(levels, f)
		if i == 0 || levelRank[lvl] > levelRank[top] {
			top = lvl
		}
		if lvl == LevelB {
			continue
		}
		if byLevel == nil {
			byLevel = map[string][]string{}
		}
		byLevel[lvl] = append(byLevel[lvl], f)
	}
	for _, fs := range byLevel {
		sort.Strings(fs)
	}
	return top, byLevel
}

// isLenientLevel indica si el nivel admite señales blandas (A o B).
func isLenientLevel(lvl string) bool {
	return lvl == LevelA || lvl == LevelB
}

// kindDedup es el tipo de señal que es blando en archivos de nivel A o B
// aunque el archivo no sea una prueba.
const kindDedup = "idempotencia o deduplicación"

// BCSX-R05: Motivos blandos en A y B

// softReasons devuelve el subconjunto de motivos (reasons, los TierReasons de
// classify) que son blandos y no deben bloquear la ruta del gate:
//
//   - un motivo de señal (uno por tipo, archivo y Removed, como signalReasons)
//     es blando si y solo si no es Removed, el archivo es de nivel A o B, y el
//     archivo es de prueba (IsTestPath) o el tipo es «idempotencia o
//     deduplicación»;
//   - el motivo de recuento G4 es blando si y solo si todos los G4Hits tienen
//     InTest y están en archivos de nivel A o B.
//
// Cualquier otro motivo es duro. classify no cambia: esto solo anota.
func softReasons(levels map[string][]string, reasons []string, g4Hits []G4Hit, signals []Signal) []string {
	inReasons := map[string]bool{}
	for _, r := range reasons {
		inReasons[r] = true
	}
	soft := map[string]bool{}
	if len(g4Hits) > 0 {
		allSoft := true
		for _, h := range g4Hits {
			if !h.InTest || !isLenientLevel(ResolveLevel(levels, h.File)) {
				allSoft = false
				break
			}
		}
		if allSoft {
			soft[fmt.Sprintf("posibles datos sensibles en el diff (G4): %d", len(g4Hits))] = true
		}
	}
	seen := map[string]bool{}
	for _, s := range signals {
		k := s.Kind + "\x00" + s.File + "\x00" + strconv.FormatBool(s.Removed)
		if seen[k] {
			continue
		}
		seen[k] = true
		if s.Removed || !isLenientLevel(ResolveLevel(levels, s.File)) {
			continue
		}
		if !IsTestPath(s.File) && s.Kind != kindDedup {
			continue
		}
		for _, r := range signalReasons([]Signal{s}) {
			soft[r] = true
		}
	}
	var out []string
	for _, r := range reasons {
		if soft[r] && inReasons[r] {
			out = append(out, r)
			delete(soft, r) // cada motivo una sola vez
		}
	}
	return out
}

// BCSX-R03: Nivel C con HITL fijo y seguridad obligatoria

// requireSecurity añade el revisor de seguridad al principio de required si no
// está ya.
func requireSecurity(required []string) []string {
	for _, r := range required {
		if r == RoleSecurity {
			return required
		}
	}
	return append([]string{RoleSecurity}, required...)
}
