package riskgate

import (
	"strings"

	reviewers "blackfactory/reviewers"
)

// RouteBlocked es la ruta del banco para un cambio de nivel D: no puede
// integrarse (Evaluate devuelve error), solo cambia con un commit manual.
const RouteBlocked = "BLOQUEADO"

// BenchRoute es la ruta que el filtro daría al contenido de un paquete, sin
// mirar el alcance (covers_paths): mide el contenido a propósito.
//
//   - Nivel D: "BLOQUEADO"; reasons empieza por el motivo de nivel D y sigue
//     con los motivos de contenido.
//   - Si contentRules devuelve algún motivo: HITL.
//   - Si no: FAST_TRACK.
//
// notes incluye los motivos blandos y, en nivel C, los avisos de pruebas.
func BenchRoute(p reviewers.PacketInfo) (route string, reasons, notes []string) {
	reasons, notes = contentRulesWithNotes(p)
	if p.Level == reviewers.LevelD {
		d := "nivel D (solo commit manual del autor): " + strings.Join(p.LevelFiles[reviewers.LevelD], ", ")
		return RouteBlocked, append([]string{d}, reasons...), notes
	}
	if len(reasons) > 0 {
		return RouteHITL, reasons, notes
	}
	return RouteFast, reasons, notes
}

// BenchPacket arma el paquete que BenchRoute necesita a partir de la
// evaluación de reviewers.AssessDiff, el diff, los archivos cambiados y las
// zonas de riesgo, con los mismos campos que compute.
func BenchPacket(a reviewers.Assessment, diff string, files, zones []string) reviewers.PacketInfo {
	return reviewers.PacketInfo{
		Tier: a.Tier, TierReasons: a.TierReasons, UI: a.UI, Required: a.Required,
		ChangedFiles: files, RiskZones: zones, G4Warnings: a.G4Warnings, G4Hits: a.G4Hits,
		Signals: a.Signals, SignalsCapped: a.SignalsCapped,
		DiffBytes: len(diff), DiffTruncated: len(diff) > reviewers.MaxDiffBytes,
		Level: a.Level, LevelFiles: a.LevelFiles, SoftReasons: a.SoftReasons,
	}
}
