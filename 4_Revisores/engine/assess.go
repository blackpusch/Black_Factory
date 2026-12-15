package reviewers

// Assessment es la evaluación de riesgo de un diff: lo que compute calcula con
// el diff, los archivos cambiados, las zonas de riesgo y los niveles por ruta.
// Sus campos tienen el mismo significado que los homónimos de PacketInfo.
type Assessment struct {
	Tier          int
	TierReasons   []string
	UI            bool
	Required      []string
	Signals       []Signal
	SignalsCapped bool
	G4Hits        []G4Hit
	G4Warnings    []string
	Level         string
	LevelFiles    map[string][]string
	SoftReasons   []string
}

// BCSX-R16: Banco de trampas y señuelos

// AssessDiff es la única fuente de verdad del cálculo de riesgo de
// 4_Revisores. Es pura: no lee git, la bóveda ni el disco. Los pasos y su
// orden son los de compute: ScanG4Diff (G4Warnings se construye desde
// G4Hits), ScanSignals, classify, resolveLevels, softReasons y, en nivel C o
// D, requireSecurity.
//
// diff es el diff unificado; files, los archivos cambiados (ordenados, como
// los da snapshot); zones, las zonas de riesgo de 0_Brain que tocan esos
// archivos; levels, la clave "levels" de .blackfactory.json (nil: todo B).
func AssessDiff(diff string, files, zones []string, levels map[string][]string) Assessment {
	g4Hits := ScanG4Diff(diff)
	var g4 []string
	for _, h := range g4Hits {
		g4 = append(g4, h.String())
	}
	signals, capped := ScanSignals(diff)
	tier, reasons, ui, required := classify(files, zones, g4, signals)
	level, levelFiles := resolveLevels(levels, files)
	soft := softReasons(levels, reasons, g4Hits, signals)
	if levelRank[level] >= levelRank[LevelC] {
		// Nivel C (o D): seguridad es obligatoria aunque el tier sea menor.
		required = requireSecurity(required)
	}
	return Assessment{
		Tier: tier, TierReasons: reasons, UI: ui, Required: required,
		Signals: signals, SignalsCapped: capped, G4Hits: g4Hits, G4Warnings: g4,
		Level: level, LevelFiles: levelFiles, SoftReasons: soft,
	}
}
