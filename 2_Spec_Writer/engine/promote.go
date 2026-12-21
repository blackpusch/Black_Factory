package specwriter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

// StatusPromoted marca un FTD promovido a spec ASDD: ya no se construye desde él.
const StatusPromoted = "promoted"

// PromoteOptions describe la promoción de un FTD a spec ASDD durante la
// construcción (p. ej. el código contradice una decisión registrada en 0_Brain).
type PromoteOptions struct {
	FTDPath      string
	WorkItemPath string // el mismo WorkItem del FTD (campo work_item)
	Decision     string // «<decisión> — condiciona: <qué depende de ella>»: la pregunta concreta al autor
	Contradicts  string // decisión previa que el cambio contradice (p. ej. «decisions/adr-012.md: solo finanzas ve márgenes»)
	Now          time.Time
}

// PromoteResult indica los documentos afectados.
type PromoteResult struct {
	Spec        string `json:"spec"`
	FTD         string `json:"ftd"`
	WorkItem    string `json:"work_item"`
	PriorBranch string `json:"prior_branch"`
	DoneTasks   int    `json:"done_tasks"`
}

// Promote convierte un FTD en curso en una spec ASDD sin descartar trabajo:
//   - conserva el mismo WorkItem, le añade la decisión abierta y lo vuelve a
//     triar con el motor de 1_Intake (debe dar ASDD);
//   - crea la spec con ese WorkItem y lleva a ella la decisión contradicha
//     («What it must respect») y las tareas hechas con su evidencia («How it
//     proves it»), además de la rama con el trabajo previo (prior_branch);
//   - marca el FTD como promovido (status promoted, promoted_to): su gate
//     falla, así que ya no se construye desde él.
//
// La spec queda en draft: el autor aprueba la decisión con spec approve.
func Promote(o PromoteOptions) (PromoteResult, error) {
	var res PromoteResult
	ftdRaw, err := os.ReadFile(o.FTDPath)
	if err != nil {
		return res, err
	}
	ftd, err := bfcore.ParseDocument(filepath.Base(o.FTDPath), string(ftdRaw))
	if err != nil {
		return res, err
	}
	if ftd.Meta.Type != TypeFTD {
		return res, fmt.Errorf("%s no es un FTD (type=%s)", o.FTDPath, ftd.Meta.Type)
	}
	if ftd.Meta.Status != StatusInProgress {
		return res, fmt.Errorf("solo se promueve un FTD en curso (status=%s)", ftd.Meta.Status)
	}
	what, dep, ok := intake.ParseDecision(o.Decision)
	if !ok {
		return res, errors.New("la decisión debe decir qué condiciona: «<decisión> — condiciona: <implementación o criterio de aceptación>»")
	}
	if strings.TrimSpace(o.Contradicts) == "" {
		return res, errors.New("indica qué decisión previa contradice el cambio (--contradicts)")
	}
	wi, err := intake.Load(o.WorkItemPath)
	if err != nil {
		return res, err
	}
	if id := strings.TrimSpace(ftd.Meta.Extra["work_item"]); id != wi.ID {
		return res, fmt.Errorf("el FTD es del WorkItem %q, no de %q", id, wi.ID)
	}
	project := ftd.Meta.Project
	abs, err := filepath.Abs(o.FTDPath)
	if err != nil {
		return res, err
	}
	ftdDir := filepath.Dir(abs) // <vault>/projects/<p>/ftd
	if filepath.Base(ftdDir) != "ftd" || filepath.Base(filepath.Dir(ftdDir)) != project || filepath.Base(filepath.Dir(filepath.Dir(ftdDir))) != "projects" {
		return res, fmt.Errorf("el FTD debe estar en <bóveda>/projects/%s/ftd/ (está en %s)", project, ftdDir)
	}
	vault := filepath.Dir(filepath.Dir(filepath.Dir(ftdDir)))
	slug := strings.TrimSuffix(filepath.Base(abs), ".md")
	specSlug := Slugify(wi.Title)
	specPath := filepath.Join(vault, "projects", project, "specs", specSlug+".md")
	// Reanudación: una promoción interrumpida deja la spec de este mismo FTD.
	resumeSpec := false
	if raw, err := os.ReadFile(specPath); err == nil {
		d, perr := bfcore.ParseDocument(filepath.Base(specPath), string(raw))
		from := ""
		if perr == nil {
			from = strings.Trim(d.Meta.Extra["promoted_from"], `"`)
		}
		if from != filepath.ToSlash(filepath.Join("..", "ftd", filepath.Base(abs))) {
			return res, fmt.Errorf("ya existe la spec %s y no procede de este FTD", filepath.Join("projects", project, "specs", specSlug+".md"))
		}
		resumeSpec = true
	}
	// Reanudación: el WorkItem ya tiene la decisión y está en ASDD.
	resumeWI := false
	if wi.Lane == intake.LaneASDD {
		for _, d := range wi.OpenDecisions {
			if w, _, ok := intake.ParseDecision(d); ok && w == what {
				resumeWI = true
			}
		}
	}

	// 1) El mismo WorkItem, con la decisión, vuelto a triar.
	restoreWI := func() {}
	if !resumeWI {
		var err error
		if restoreWI, err = promoteWorkItem(o, wi, what, dep, project, slug); err != nil {
			return res, err
		}
	}
	prior := strings.TrimSpace(ftd.Meta.Extra["branch"])
	spec := specPath
	tasks := ListTasks(string(ftdRaw), "## Checklist")
	for _, t := range tasks {
		if t.Done {
			res.DoneTasks++
		}
	}
	if !resumeSpec {
		var err error
		if spec, err = createPromotedSpec(o, ftd, ftdRaw, vault, project, abs, prior, tasks); err != nil {
			restoreWI()
			return res, err
		}
	}

	// 3) El FTD queda promovido.
	f, err := intake.SetFrontmatter(string(ftdRaw), []string{"status", "promoted_to"}, map[string]string{
		"status": StatusPromoted, "promoted_to": intake.Quote(filepath.ToSlash(filepath.Join("..", "specs", filepath.Base(spec))))})
	if err == nil {
		err = intake.WriteAtomic(o.FTDPath, f)
	}
	if err != nil {
		// La spec y el WorkItem se conservan: un reintento reanuda desde aquí.
		return res, err
	}
	res.Spec, res.FTD, res.WorkItem, res.PriorBranch = spec, o.FTDPath, o.WorkItemPath, prior
	return res, nil
}

// promoteWorkItem añade la decisión y la nota al WorkItem y lo vuelve a triar.
// Devuelve cómo restaurarlo si un paso posterior falla.
func promoteWorkItem(o PromoteOptions, wi intake.WorkItem, what, dep, project, slug string) (func(), error) {
	decLine := "- " + what + " — condiciona: " + dep
	wiRaw := wi.Raw
	i := strings.LastIndex(wiRaw, "\n"+intake.SectionDecision+"\n")
	if i < 0 {
		return nil, fmt.Errorf("el WorkItem no tiene la sección «%s»", intake.SectionDecision)
	}
	after := i + len(intake.SectionDecision) + 2
	next := strings.Index(wiRaw[after:], "\n## ")
	insertAt := len(wiRaw)
	if next >= 0 {
		insertAt = after + next + 1
	}
	head := strings.TrimRight(wiRaw[:insertAt], "\n") + "\n" + decLine + "\n\n"
	wiRaw = head + wiRaw[insertAt:]
	note := fmt.Sprintf("- Promovido de FTD a ASDD el %s desde `%s`: el cambio contradice una decisión previa (%s).",
		o.Now.Format("2006-01-02"), filepath.ToSlash(filepath.Join("projects", project, "ftd", slug+".md")), noLinks(o.Contradicts))
	wiRaw = appendToSection(wiRaw, "## Notas de triaje", note)
	w2, err := intake.Parse(o.WorkItemPath, wiRaw)
	if err != nil {
		return nil, err
	}
	if issues := intake.ValidateInput(w2); len(issues) > 0 {
		return nil, fmt.Errorf("%w: %s", intake.ErrInvalid, issues[0])
	}
	dec := intake.Classify(w2)
	if dec.Lane != intake.LaneASDD {
		return nil, fmt.Errorf("tras añadir la decisión el triaje da %s, no ASDD", dec.Lane)
	}
	wiRaw, err = intake.SetFrontmatter(wiRaw, []string{"lane", "lane_reason", "triaged_at"}, map[string]string{
		"lane": dec.Lane, "lane_reason": intake.Quote(dec.Reason), "triaged_at": intake.Quote(o.Now.Format(time.RFC3339))})
	if err != nil {
		return nil, err
	}
	origWI := wi.Raw
	if err := intake.WriteAtomic(o.WorkItemPath, wiRaw); err != nil {
		return nil, err
	}
	return func() { intake.WriteAtomic(o.WorkItemPath, origWI) }, nil
}

// createPromotedSpec crea la spec con el WorkItem ya promovido y le añade,
// citado, el material del FTD.
func createPromotedSpec(o PromoteOptions, ftd bfcore.Document, ftdRaw []byte, vault, project, abs, prior string, tasks []Task) (string, error) {
	spec, err := New(NewOptions{WorkItemPath: o.WorkItemPath, Vault: vault, Project: project,
		Author: ftd.Meta.Extra["author"], Branch: ftd.Meta.Extra["branch"], Now: o.Now})
	if err != nil {
		return "", err
	}
	var done []string
	for _, t := range tasks {
		if t.Done {
			done = append(done, "- "+noLinks(t.Text)+" — "+noLinks(t.Check))
		}
	}
	// Toda la sección de evidencia (párrafos, listas numeradas, viñetas de
	// varias líneas), sin los comentarios de la plantilla.
	var evidence []string
	for _, l := range sectionLines(string(ftdRaw), "## Evidence") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "<!--") && strings.HasSuffix(t, "-->") {
			continue
		}
		evidence = append(evidence, noLinks(strings.TrimRight(l, " \t")))
	}
	for len(evidence) > 0 && strings.TrimSpace(evidence[0]) == "" {
		evidence = evidence[1:]
	}
	for len(evidence) > 0 && strings.TrimSpace(evidence[len(evidence)-1]) == "" {
		evidence = evidence[:len(evidence)-1]
	}
	// El material del FTD va citado (fenced): es contexto, no cuenta como
	// contenido propio de la spec; el autor sigue teniendo que escribirla.
	respect := quoted("Decisión previa que el FTD contradecía (motivo de la promoción): " + noLinks(o.Contradicts))
	proves := "Trabajo ya hecho en el FTD promovido (se conserva"
	if prior != "" {
		proves += "; rama " + prior + ", que el plan usa con build task --from"
	}
	proves += "):\n\n"
	if len(done) == 0 {
		proves += "- (ninguna tarea completada todavía)\n"
	} else {
		proves += strings.Join(done, "\n") + "\n"
	}
	if len(evidence) > 0 {
		proves += "\nEvidencia registrada:\n\n" + strings.Join(evidence, "\n") + "\n"
	}
	proves = quoted(proves)
	specRaw, _ := os.ReadFile(spec)
	s := string(specRaw)
	if intent := ownText(sectionLines(string(ftdRaw), "## Intent")); intent != "" {
		s = insertAfterHeading(s, "## What the user can do", quoted("Del FTD promovido (Intent):\n\n"+noLinks(intent)))
	}
	s = insertAfterHeading(s, "## What it must respect", respect)
	s = insertAfterHeading(s, "## How it proves it", proves)
	s, err = intake.SetFrontmatter(s, []string{"promoted_from", "prior_branch"}, map[string]string{
		"promoted_from": intake.Quote(filepath.ToSlash(filepath.Join("..", "ftd", filepath.Base(abs)))), "prior_branch": intake.Quote(prior)})
	if err == nil {
		err = intake.WriteAtomic(spec, s)
	}
	if err != nil {
		os.Remove(spec)
		return "", err
	}
	return spec, nil
}

// sectionLines devuelve las líneas de una sección «## …» (hasta la
// siguiente), sin confundir encabezados dentro de bloques fenced.
func sectionLines(content, heading string) []string {
	var out []string
	in := false
	fence := ""
	for _, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if fence == "" && strings.HasPrefix(l, "## ") {
			in = t == heading
			continue
		}
		if f := fenceOf(t); f != "" {
			switch {
			case fence == "":
				fence = f
			case strings.HasPrefix(f, fence) && strings.TrimLeft(t, f[:1]) == "":
				fence = ""
			}
		}
		if in {
			out = append(out, l)
		}
	}
	return out
}

// fenceOf devuelve la marca de fence («~~~», «````»…) con que empieza t, o "".
func fenceOf(t string) string {
	for _, c := range []string{"~", "`"} {
		n := len(t) - len(strings.TrimLeft(t, c))
		if n >= 3 {
			return strings.Repeat(c, n)
		}
	}
	return ""
}

// quoted cita un texto en un bloque fenced que no choque con su contenido.
func quoted(text string) string {
	f := "~~~"
	for strings.Contains(text, f) {
		f += "~"
	}
	return f + "text\n" + strings.TrimRight(text, "\n") + "\n" + f + "\n"
}

// appendToSection añade una línea al final de una sección (o crea la sección).
func appendToSection(content, heading, line string) string {
	i := strings.LastIndex(content, "\n"+heading+"\n")
	if i < 0 {
		return strings.TrimRight(content, "\n") + "\n\n" + heading + "\n\n" + line + "\n"
	}
	after := i + len(heading) + 2
	end := len(content)
	if j := strings.Index(content[after:], "\n## "); j >= 0 {
		end = after + j + 1
	}
	return strings.TrimRight(content[:end], "\n") + "\n" + line + "\n" + content[end:]
}

// ownText devuelve las líneas propias de una sección: sin bloques fenced
// (la petición citada), comentarios ni la línea «Petición original».
func ownText(lines []string) string {
	var out []string
	fence := ""
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "~~~") || strings.HasPrefix(t, "```") {
			fence = t[:3]
			for _, c := range t[3:] {
				if string(c) != fence[:1] {
					break
				}
				fence += fence[:1]
			}
			continue
		}
		if t == "" || strings.HasPrefix(t, "<!--") || strings.HasPrefix(t, "Petición original") {
			continue
		}
		out = append(out, t)
	}
	return strings.Join(out, "\n")
}

// insertAfterHeading añade texto justo después de la línea de un encabezado
// (antes del comentario guía de la plantilla).
func insertAfterHeading(content, heading, text string) string {
	i := strings.Index(content, "\n"+heading+"\n")
	if i < 0 {
		return content
	}
	at := i + len(heading) + 2
	return content[:at] + "\n" + text + content[at:]
}
