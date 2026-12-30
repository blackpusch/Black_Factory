package reviewers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	bfcore "blackfactory/pkg/bfcore"
)

// Finding es un hallazgo de un revisor.
type Finding struct {
	Severity string `json:"severity"` // P0 | P1 | P2 | P3
	File     string `json:"file"`
	Line     int    `json:"line"`
	Summary  string `json:"summary"`
	Scenario string `json:"scenario"`
	// Confianza del revisor (1-10) en que el defecto es real e introducido
	// por el diff; 0 si no la declaró («- [P1|8] …»).
	Confidence int `json:"confidence,omitempty"`
}

// Report es el informe validado de un revisor (review/<rol>.json).
type Report struct {
	Reviewer    string    `json:"reviewer"`
	Verdict     string    `json:"verdict"` // LGTM | FINDINGS
	Findings    []Finding `json:"findings"`
	Human       *Human    `json:"human,omitempty"` // bloque «Para la persona» (opcional)
	PacketID    string    `json:"packet_id"`
	PacketHead  string    `json:"packet_head"`
	PacketDirty string    `json:"packet_dirty"`
	SubmittedAt string    `json:"submitted_at"`
	// Procedencia: la fija quien entrega el informe (SubmitFrom), nunca el texto
	// del modelo. Un informe sin estos campos es de un revisor normal.
	Provider string `json:"provider,omitempty"`
	Free     bool   `json:"free,omitempty"` // revisor gratuito: el filtro exige una persona
}

// Provenance indica qué proveedor hizo la revisión y si es gratuito.
type Provenance struct {
	Provider string
	Free     bool
}

const (
	VerdictLGTM     = "LGTM"
	VerdictFindings = "FINDINGS"
	lgtmLine        = "[✅ LGTM]"
)

var reFinding = regexp.MustCompile(`^- \[(P[0-3])(?:\|(10|[1-9]))?\] (\S+?):(\d+) (?:—|--) (.+?) (?:—|--) (.+)$`)

// ParseReport valida el formato de un informe (contrato binario de EGM):
// exactamente «[✅ LGTM]», o solo hallazgos «- [Pn] archivo:línea — resumen —
// escenario de fallo» (con líneas de detalle sangradas opcionales). La
// severidad puede llevar la confianza del revisor: «[P1|8]».
func ParseReport(content string) (verdict string, findings []Finding, err error) {
	verdict, findings, _, err = ParseReportFull(content)
	return verdict, findings, err
}

// ParseReportFull es ParseReport más el bloque opcional «## Para la persona»
// del final del informe (ver ParseHuman).
func ParseReportFull(content string) (verdict string, findings []Finding, human *Human, err error) {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	for i, l := range lines {
		if strings.TrimSpace(l) == HumanHeading {
			human = ParseHuman(lines[i+1:])
			lines = lines[:i]
			break
		}
	}
	verdict, findings, err = parseVerdict(lines)
	if err != nil {
		return "", nil, nil, err
	}
	return verdict, findings, human, nil
}

func parseVerdict(lines []string) (verdict string, findings []Finding, err error) {
	if len(lines) == 0 {
		return "", nil, fmt.Errorf("informe vacío")
	}
	if len(lines) == 1 && strings.TrimSpace(lines[0]) == lgtmLine {
		return VerdictLGTM, nil, nil
	}
	for i, l := range lines {
		if strings.Contains(l, "LGTM") {
			return "", nil, fmt.Errorf("un informe con hallazgos no puede incluir LGTM (línea %d)", i+1)
		}
		if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			if len(findings) == 0 {
				return "", nil, fmt.Errorf("línea de detalle sin hallazgo previo: %q", strings.TrimSpace(l))
			}
			continue
		}
		m := reFinding.FindStringSubmatch(strings.TrimRight(l, " "))
		if m == nil {
			return "", nil, fmt.Errorf("línea con formato no válido (se espera «- [Pn] archivo:línea — resumen — escenario de fallo»): %q", l)
		}
		n, _ := strconv.Atoi(m[4])
		if n < 1 {
			return "", nil, fmt.Errorf("número de línea no válido en %q", l)
		}
		conf, _ := strconv.Atoi(m[2])
		findings = append(findings, Finding{Severity: m[1], File: m[3], Line: n, Summary: m[5], Scenario: m[6], Confidence: conf})
	}
	return VerdictFindings, findings, nil
}

func readPacket(taskDir string) (PacketInfo, error) {
	var p PacketInfo
	raw, err := os.ReadFile(filepath.Join(taskDir, "review", "packet.json"))
	if err != nil {
		return p, fmt.Errorf("no hay paquete de revisión (ejecuta review packet): %w", err)
	}
	return p, json.Unmarshal(raw, &p)
}

// current comprueba que el worktree no cambió desde que se generó el paquete.
func current(taskDir string, p PacketInfo) error {
	man, err := readManifest(taskDir)
	if err != nil {
		return err
	}
	sn, err := snapshot(man)
	if err != nil {
		return err
	}
	if sn.base != p.Base || sn.head != p.Head || sn.dirty != p.DirtyHash {
		return fmt.Errorf("el worktree cambió desde que se generó el paquete: regenera con review packet y vuelve a revisar")
	}
	return nil
}

func validRole(r string) bool {
	for _, x := range Roles {
		if x == r {
			return true
		}
	}
	return false
}

// Submit valida el informe de un revisor y lo registra. packetID es el ID del
// paquete que se entregó al revisor: si el paquete vigente es otro (se
// regeneró mientras revisaba), el informe se rechaza. El informe queda sin
// procedencia, es decir, como el de un revisor normal.
func Submit(taskDir, packetID, reviewer, reportPath string, now time.Time) (Report, error) {
	return SubmitFrom(taskDir, packetID, reviewer, reportPath, Provenance{}, now)
}

// BCSX-R29: Revisor gratuito solo con permiso y firma humana

// SubmitFrom es Submit con la procedencia del informe. Provider y Free salen
// solo de from: lo que el texto del informe diga sobre ellos no cuenta.
func SubmitFrom(taskDir, packetID, reviewer, reportPath string, from Provenance, now time.Time) (Report, error) {
	if !validRole(reviewer) {
		return Report{}, fmt.Errorf("revisor desconocido %q (%s)", reviewer, strings.Join(Roles, " | "))
	}
	from.Provider = strings.TrimSpace(from.Provider)
	if from.Free && from.Provider == "" {
		return Report{}, fmt.Errorf("el informe de un revisor gratuito debe indicar su proveedor")
	}
	p, err := readPacket(taskDir)
	if err != nil {
		return Report{}, err
	}
	if strings.TrimSpace(packetID) == "" {
		return Report{}, fmt.Errorf("falta el ID del paquete que recibió el revisor (--packet)")
	}
	if packetID != p.ID {
		return Report{}, fmt.Errorf("el informe es del paquete %s, pero el vigente es %s: el paquete cambió mientras se revisaba; repite la revisión con el paquete actual", packetID, p.ID)
	}
	if err := current(taskDir, p); err != nil {
		return Report{}, err
	}
	raw, err := os.ReadFile(reportPath)
	if err != nil {
		return Report{}, err
	}
	if g4 := bfcore.ScanG4(filepath.Base(reportPath), string(raw)); len(g4) > 0 {
		return Report{}, fmt.Errorf("el informe contiene datos sensibles (G4, línea %d): %s", g4[0].Line, g4[0].Message)
	}
	verdict, findings, human, err := ValidateReport(p, string(raw))
	if err != nil {
		return Report{}, err
	}
	rep := Report{Reviewer: reviewer, Verdict: verdict, Findings: findings, Human: human, PacketID: p.ID, PacketHead: p.Head, PacketDirty: p.DirtyHash, SubmittedAt: now.Format(time.RFC3339),
		Provider: from.Provider, Free: from.Free}
	dir := filepath.Join(taskDir, "review")
	js, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, reviewer+".json"), append(js, '\n'), 0o644); err != nil {
		return rep, err
	}
	return rep, os.WriteFile(filepath.Join(dir, reviewer+".md"), raw, 0o644)
}

// ValidateReport aplica a un informe el contrato de formato y exige que sus
// archivos de los hallazgos estén entre los cambiados del paquete (los de
// prioridad que no lo estén se descartan, ver Human.FilterPriority). No
// incluye G4 ni la vigencia del paquete, que comprueba Submit.
func ValidateReport(p PacketInfo, content string) (verdict string, findings []Finding, human *Human, err error) {
	verdict, findings, human, err = ParseReportFull(content)
	if err != nil {
		return "", nil, nil, err
	}
	for _, f := range findings {
		if !slices.Contains(p.ChangedFiles, f.File) {
			return "", nil, nil, fmt.Errorf("el hallazgo cita %s, que no está entre los archivos cambiados del paquete", f.File)
		}
	}
	if human != nil {
		human.FilterPriority(p.ChangedFiles)
	}
	return verdict, findings, human, nil
}

// Status resume el estado del panel de revisión.
type Status struct {
	Tier      int            `json:"tier"`
	Required  []string       `json:"required"`
	Submitted []string       `json:"submitted"`
	Missing   []string       `json:"missing"`
	Stale     []string       `json:"stale"` // informes de un paquete anterior
	Counts    map[string]int `json:"counts"`
	Complete  bool           `json:"complete"`
	Current   bool           `json:"current"` // el worktree no cambió desde el paquete
}

// GetStatus indica qué revisores obligatorios faltan y si los informes son del paquete vigente.
func GetStatus(taskDir string) (Status, error) {
	p, err := readPacket(taskDir)
	if err != nil {
		return Status{}, err
	}
	st := Status{Tier: p.Tier, Required: p.Required, Counts: map[string]int{"P0": 0, "P1": 0, "P2": 0, "P3": 0}}
	st.Current = current(taskDir, p) == nil
	for _, r := range Roles {
		raw, err := os.ReadFile(filepath.Join(taskDir, "review", r+".json"))
		if err != nil {
			continue
		}
		var rep Report
		if json.Unmarshal(raw, &rep) != nil {
			continue
		}
		if rep.PacketID != p.ID || rep.PacketHead != p.Head || rep.PacketDirty != p.DirtyHash {
			st.Stale = append(st.Stale, r)
			continue
		}
		st.Submitted = append(st.Submitted, r)
		for _, f := range rep.Findings {
			st.Counts[f.Severity]++
		}
	}
	sub := map[string]bool{}
	for _, r := range st.Submitted {
		sub[r] = true
	}
	for _, r := range p.Required {
		if !sub[r] {
			st.Missing = append(st.Missing, r)
		}
	}
	sort.Strings(st.Stale)
	st.Complete = st.Current && len(st.Missing) == 0
	return st, nil
}
