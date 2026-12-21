// Package builder implementa el equipo 3_Builder de Black Factory: genera el
// plan ASDD de una spec aprobada, convierte un FTD o un plan en una tarea del
// anillo GengiSWAP (worktree + index.md + chunks) y devuelve la evidencia del
// motor al documento.
package builder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
)

// gateOK devuelve un error con el primer problema si el documento no supera su gate completo.
func gateOK(path string) (specwriter.Report, error) {
	r, err := specwriter.Gate(path, false)
	if err != nil {
		return r, err
	}
	if !r.OK {
		return r, fmt.Errorf("%s no supera su gate (%d problema(s)); primero: %s", filepath.Base(path), len(r.Issues), r.Issues[0])
	}
	return r, nil
}

func readDoc(path string) (bfcore.Document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return bfcore.Document{}, err
	}
	return bfcore.ParseDocument(filepath.Base(path), string(raw))
}

// Plan crea el plan ASDD (<proyecto>/plans/<slug>.md) de una spec aprobada.
func Plan(specPath string, now time.Time) (string, error) {
	r, err := gateOK(specPath)
	if err != nil {
		return "", err
	}
	if r.Type != specwriter.TypeSpec {
		return "", fmt.Errorf("build plan solo admite specs ASDD (type=%s)", r.Type)
	}
	spec, err := readDoc(specPath)
	if err != nil {
		return "", err
	}
	slug := strings.TrimSuffix(filepath.Base(specPath), ".md")
	dir := filepath.Join(filepath.Dir(filepath.Dir(specPath)), "plans")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, slug+".md")
	ex := spec.Meta.Extra
	fm := strings.Join([]string{
		"---",
		"id: plan-" + spec.Meta.Project + "-" + slug,
		"title: " + intake.Quote(spec.Meta.Title),
		"type: " + specwriter.TypePlan,
		"project: " + spec.Meta.Project,
		"status: " + specwriter.StatusInProgress,
		"tags: [plan]",
		"covers_paths: " + intake.InlineList(spec.Meta.CoversPaths),
		`verified_head: ""`,
		"updated_at: " + intake.Quote(now.Format("2006-01-02")),
		"author: " + intake.Quote(ex["author"]),
		"branch: " + intake.Quote(ex["branch"]),
		"work_item: " + ex["work_item"],
		"spec: " + spec.Meta.ID,
		"spec_path: " + intake.Quote(filepath.ToSlash(filepath.Join("..", "specs", slug+".md"))),
		"spec_approval_hash: " + intake.Quote(ex["approval_hash"]),
		"---", "",
	}, "\n")
	body := "# Plan: " + strings.Join(strings.Fields(spec.Meta.Title), " ") + "\n\n" +
		"## Approach\n\n<!-- Cómo se construye lo que pide la spec aprobada: componentes, orden y riesgos previstos. -->\n\n" +
		"## Tasks\n\n<!-- Una línea por tarea, en orden: «- [ ] tarea — comprobación que la demuestra». Cada tarea será un chunk de GengiSWAP. -->\n\n" +
		"## Evidence\n\n<!-- La rellena «build evidence» con la evidencia literal del motor gengis. -->\n"
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("ya existe %s", path)
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = f.WriteString(fm + body)
	return path, err
}
