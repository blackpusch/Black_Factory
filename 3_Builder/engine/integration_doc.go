package builder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
)

// RecordIntegration cierra el documento de la tarea cuando 6_Filtro_de_Riesgo
// la integra: añade a «## Evidence» la rama destino, el commit de integración y
// el resultado de cada prueba del proyecto. En un FTD, además, pasa el estado a
// done, fija verified_head al commit integrado (la base de la detección de
// drift de 0_Brain) y reescribe «## Next». Un plan ASDD solo recibe la
// evidencia: su estado lo gobierna la spec aprobada. Es idempotente.
func RecordIntegration(taskDir, target, mergeCommit string, projectTests []CheckResult, now time.Time) error {
	var man Manifest
	raw, err := os.ReadFile(filepath.Join(taskDir, "build.json"))
	if err != nil {
		return fmt.Errorf("leyendo build.json: %w", err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		return err
	}
	docRaw, err := os.ReadFile(man.Doc)
	if err != nil {
		return err
	}
	short := mergeCommit
	if len(short) > 10 {
		short = short[:10]
	}
	marker := fmt.Sprintf("(integración %s)", short)
	doc := string(docRaw)
	if strings.Contains(doc, marker) {
		return nil // ya registrada
	}
	var tests []string
	for _, t := range projectTests {
		tests = append(tests, fmt.Sprintf("`%s` → %d", strings.ReplaceAll(oneLine(t.Command), "`", "'"), t.ExitCode))
	}
	line := fmt.Sprintf("- Integrada en %s con el commit %s; pruebas del proyecto sobre el resultado: %s %s",
		target, short, strings.Join(tests, ", "), marker)
	if len(tests) == 0 {
		line = fmt.Sprintf("- Integrada en %s con el commit %s %s", target, short, marker)
	}
	if g4 := bfcore.ScanG4("evidencia", line); len(g4) > 0 {
		return fmt.Errorf("la evidencia de integración contiene datos sensibles (G4: %s)", g4[0].Message)
	}
	lines := insertIntoSection(strings.Split(doc, "\n"), "## Evidence", []string{line})
	out := strings.Join(lines, "\n")
	if man.DocType == specwriter.TypeFTD {
		out = replaceSectionBody(out, "## Next", fmt.Sprintf("Integrado en %s (commit %s). No queda trabajo pendiente de este documento.", target, short))
		if out, err = intake.SetFrontmatter(out, []string{"status", "verified_head", "updated_at"}, map[string]string{
			"status":        specwriter.StatusDone,
			"verified_head": intake.Quote(mergeCommit),
			"updated_at":    intake.Quote(now.Format("2006-01-02")),
		}); err != nil {
			return err
		}
	}
	return intake.WriteAtomic(man.Doc, out)
}

// replaceSectionBody sustituye el contenido de la sección `heading` (hasta el
// siguiente «## » o el final) por body.
func replaceSectionBody(doc, heading, body string) string {
	lines := strings.Split(doc, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == heading {
			start = i
			break
		}
	}
	if start < 0 {
		return strings.TrimRight(doc, "\n") + "\n\n" + heading + "\n\n" + body + "\n"
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
			end = i
			break
		}
	}
	out := append([]string{}, lines[:start+1]...)
	out = append(out, "", body, "")
	return strings.Join(append(out, lines[end:]...), "\n")
}
