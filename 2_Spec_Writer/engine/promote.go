package specwriter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	ftdRaw, ftd, err := loadFTD(o.FTDPath)
	if err != nil {
		return PromoteResult{}, err
	}
	if ftd.Meta.Status != StatusInProgress {
		return PromoteResult{}, errNotInProgress(ftd)
	}
	what, dep, ok := intake.ParseDecision(o.Decision)
	if !ok {
		return PromoteResult{}, errDecisionFormat
	}
	if strings.TrimSpace(o.Contradicts) == "" {
		return PromoteResult{}, errors.New("indica qué decisión previa contradice el cambio (--contradicts)")
	}
	return promotion{
		ftdPath: o.FTDPath, workItemPath: o.WorkItemPath, now: o.Now,
		decisions: []decision{{what, dep}},
		note:      "el cambio contradice una decisión previa (" + noLinks(o.Contradicts) + ")",
		respect:   "Decisión previa que el FTD contradecía (motivo de la promoción): " + noLinks(o.Contradicts),
	}.run(ftdRaw, ftd)
}

// PromotePendingOptions describe la promoción de un FTD en cuya redacción
// aparecieron decisiones que le corresponden a la persona.
type PromotePendingOptions struct {
	FTDPath      string
	WorkItemPath string   // el mismo WorkItem del FTD (campo work_item)
	Decisions    []string // una o varias «<decisión> — condiciona: <qué depende de ella>»
	Reason       string   // por qué se promueve; queda en el WorkItem y en la spec
	Now          time.Time
}

// PromotePending promueve un FTD a spec ASDD con las decisiones pendientes que
// aparecieron al redactarlo. Deja lo mismo que Promote (WorkItem en ASDD, spec
// en draft y FTD promovido) con estas diferencias:
//   - admite varias decisiones y no repite las que el WorkItem ya tenga; si
//     tenía una sin «condiciona», le añade la dependencia en su misma línea;
//   - la nota del WorkItem y la spec dicen que las decisiones aparecieron al
//     redactar, no que contradigan una decisión previa;
//   - repetir la llamada tras un corte termina la promoción, y con el FTD ya
//     promovido devuelve el mismo resultado sin escribir nada.
//
// Si una decisión no es válida se rechaza todo y no se toca ningún archivo.
func PromotePending(o PromotePendingOptions) (PromoteResult, error) {
	ftdRaw, ftd, err := loadFTD(o.FTDPath)
	if err != nil {
		return PromoteResult{}, err
	}
	if ftd.Meta.Status != StatusInProgress && ftd.Meta.Status != StatusPromoted {
		return PromoteResult{}, errNotInProgress(ftd)
	}
	if len(o.Decisions) == 0 {
		return PromoteResult{}, errors.New("indica al menos una decisión pendiente")
	}
	var decisions []decision
	seen := map[string]bool{}
	for _, raw := range o.Decisions {
		what, dep, ok := intake.ParseDecision(oneLine(raw))
		if !ok {
			return PromoteResult{}, fmt.Errorf("%w (recibida: %q)", errDecisionFormat, raw)
		}
		if k := decisionKey(what); !seen[k] {
			seen[k] = true
			decisions = append(decisions, decision{what, dep})
		}
	}
	reason := noLinks(oneLine(o.Reason))
	if reason == "" {
		return PromoteResult{}, errors.New("indica el motivo de la promoción")
	}
	why := "al redactar el FTD aparecieron decisiones pendientes que debe tomar la persona (" + reason + ")"
	return promotion{
		ftdPath: o.FTDPath, workItemPath: o.WorkItemPath, now: o.Now,
		decisions: decisions, note: why, respect: "Motivo de la promoción: " + why, merge: true,
	}.run(ftdRaw, ftd)
}

var errDecisionFormat = errors.New("la decisión debe decir qué condiciona: «<decisión> — condiciona: <implementación o criterio de aceptación>»")

func errNotInProgress(ftd bfcore.Document) error {
	return fmt.Errorf("solo se promueve un FTD en curso (status=%s)", ftd.Meta.Status)
}

// loadFTD lee un documento y comprueba que es un FTD.
func loadFTD(path string) ([]byte, bfcore.Document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, bfcore.Document{}, err
	}
	d, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return nil, bfcore.Document{}, err
	}
	if d.Meta.Type != TypeFTD {
		return nil, bfcore.Document{}, fmt.Errorf("%s no es un FTD (type=%s)", path, d.Meta.Type)
	}
	return raw, d, nil
}

// decision es una decisión abierta con su dependencia, ya separadas.
type decision struct{ what, dep string }

func (d decision) String() string { return d.what + " — condiciona: " + d.dep }

// oneLine junta un texto en una sola línea con espacios simples.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// decisionKey identifica una decisión sin depender de mayúsculas, espacios ni
// punto final.
func decisionKey(s string) string { return strings.TrimRight(strings.ToLower(oneLine(s)), " .") }

// promotion es lo común a Promote y PromotePending.
type promotion struct {
	ftdPath, workItemPath string
	decisions             []decision
	note                  string // motivo en la nota del WorkItem
	respect               string // motivo en «What it must respect» de la spec
	merge                 bool   // PromotePending: no repite decisiones y completa la spec al reanudar
	now                   time.Time
}

// missing devuelve las decisiones que el WorkItem no tiene todavía con su
// dependencia.
func (p promotion) missing(wi intake.WorkItem) []decision {
	if !p.merge && wi.Lane != intake.LaneASDD {
		return p.decisions
	}
	key := func(s string) string { return s }
	if p.merge {
		key = decisionKey
	}
	have := map[string]bool{}
	for _, d := range wi.OpenDecisions {
		if what, _, ok := intake.ParseDecision(d); ok {
			have[key(what)] = true
		}
	}
	var out []decision
	for _, d := range p.decisions {
		if !have[key(d.what)] {
			out = append(out, d)
		}
	}
	return out
}

func (p promotion) run(ftdRaw []byte, ftd bfcore.Document) (PromoteResult, error) {
	var res PromoteResult
	wi, err := intake.Load(p.workItemPath)
	if err != nil {
		return res, err
	}
	if id := strings.TrimSpace(ftd.Meta.Extra["work_item"]); id != wi.ID {
		return res, fmt.Errorf("el FTD es del WorkItem %q, no de %q", id, wi.ID)
	}
	project := ftd.Meta.Project
	abs, err := filepath.Abs(p.ftdPath)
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
	// Reanudación: el WorkItem ya tiene las decisiones y está en ASDD.
	missing := p.missing(wi)
	resumeWI := wi.Lane == intake.LaneASDD && len(missing) == 0

	prior := strings.TrimSpace(ftd.Meta.Extra["branch"])
	tasks := ListTasks(string(ftdRaw), "## Checklist")
	done := 0
	for _, t := range tasks {
		if t.Done {
			done++
		}
	}
	ok := PromoteResult{Spec: specPath, FTD: p.ftdPath, WorkItem: p.workItemPath, PriorBranch: prior, DoneTasks: done}
	if ftd.Meta.Status == StatusPromoted {
		// Corte después del último paso: solo queda devolver el resultado.
		if !resumeSpec || !resumeWI {
			return res, errNotInProgress(ftd)
		}
		return ok, nil
	}

	// 1) El mismo WorkItem, con las decisiones, vuelto a triar.
	restoreWI := func() {}
	if !resumeWI {
		if restoreWI, err = p.promoteWorkItem(wi, missing, project, slug); err != nil {
			return res, err
		}
	}

	// 2) La spec, con el material del FTD.
	if !resumeSpec {
		err = p.createSpec(specPath, ftd, ftdRaw, project, abs, prior, tasks)
	} else if p.merge {
		err = p.completeSpec(specPath)
	}
	if err != nil {
		restoreWI()
		return res, err
	}

	// 3) El FTD queda promovido.
	f, err := intake.SetFrontmatter(string(ftdRaw), []string{"status", "promoted_to"}, map[string]string{
		"status": StatusPromoted, "promoted_to": intake.Quote(filepath.ToSlash(filepath.Join("..", "specs", filepath.Base(specPath))))})
	if err == nil {
		err = intake.WriteAtomic(p.ftdPath, f)
	}
	if err != nil {
		// La spec y el WorkItem se conservan: un reintento reanuda desde aquí.
		return res, err
	}
	return ok, nil
}

var reBullet = regexp.MustCompile(`^\s*[-*]\s+(.+?)\s*$`)

// promoteWorkItem añade las decisiones y la nota al WorkItem y lo vuelve a
// triar. Devuelve cómo restaurarlo si un paso posterior falla.
func (p promotion) promoteWorkItem(wi intake.WorkItem, decisions []decision, project, slug string) (func(), error) {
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
	section := strings.Split(wiRaw[after:insertAt], "\n")
	var added []string
	for _, d := range decisions {
		line, replaced := "- "+d.String(), false
		if p.merge {
			// Ya estaba, pero sin decir qué condiciona: se completa su línea.
			for j, l := range section {
				if m := reBullet.FindStringSubmatch(l); m != nil && decisionKey(m[1]) == decisionKey(d.what) {
					section[j], replaced = line, true
					break
				}
			}
		}
		if !replaced {
			added = append(added, line)
		}
	}
	head := strings.TrimRight(wiRaw[:after]+strings.Join(section, "\n"), "\n") + "\n"
	if len(added) > 0 {
		head += strings.Join(added, "\n") + "\n"
	}
	wiRaw = head + "\n" + wiRaw[insertAt:]
	note := fmt.Sprintf("- Promovido de FTD a ASDD el %s desde `%s`: %s.",
		p.now.Format("2006-01-02"), filepath.ToSlash(filepath.Join("projects", project, "ftd", slug+".md")), p.note)
	wiRaw = appendToSection(wiRaw, "## Notas de triaje", note)
	w2, err := intake.Parse(p.workItemPath, wiRaw)
	if err != nil {
		return nil, err
	}
	if issues := intake.ValidateInput(w2); len(issues) > 0 {
		return nil, fmt.Errorf("%w: %s", intake.ErrInvalid, issues[0])
	}
	if p.merge {
		// Una viñeta que el WorkItem no lee como decisión (p. ej. empieza por
		// «<») se perdería sin aviso.
		if lost := p.missing(w2); len(lost) > 0 {
			return nil, fmt.Errorf("el WorkItem no reconoce la decisión %q: reformúlala", lost[0].String())
		}
	}
	dec := intake.Classify(w2)
	if dec.Lane != intake.LaneASDD {
		return nil, fmt.Errorf("tras añadir la decisión el triaje da %s, no ASDD", dec.Lane)
	}
	wiRaw, err = intake.SetFrontmatter(wiRaw, []string{"lane", "lane_reason", "triaged_at"}, map[string]string{
		"lane": dec.Lane, "lane_reason": intake.Quote(dec.Reason), "triaged_at": intake.Quote(p.now.Format(time.RFC3339))})
	if err != nil {
		return nil, err
	}
	origWI := wi.Raw
	if err := intake.WriteAtomic(p.workItemPath, wiRaw); err != nil {
		return nil, err
	}
	return func() { intake.WriteAtomic(p.workItemPath, origWI) }, nil
}

// completeSpec añade a una spec ya creada las decisiones del WorkItem que le
// falten: un reintento puede traer decisiones que el intento cortado no tenía.
func (p promotion) completeSpec(path string) error {
	wi, err := intake.Load(p.workItemPath)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	s := string(raw)
	var present []string
	for _, l := range sectionLines(s, "## Open decisions") {
		if reTask.MatchString(l) {
			present = append(present, decisionKey(l[strings.Index(l, "]")+1:]))
		}
	}
	changed := false
	for _, d := range wi.OpenDecisions {
		// Mismo formato con que specBody siembra las decisiones.
		if what, dep, ok := intake.ParseDecision(d); ok {
			d = what + " (condiciona: " + dep + ")"
		}
		d = noLinks(d)
		found := false
		for _, have := range present {
			rest, ok := strings.CutPrefix(have, decisionKey(d))
			rest = strings.TrimLeft(rest, " .")
			if ok && (rest == "" || strings.HasPrefix(rest, "—") || strings.HasPrefix(rest, "--")) {
				found = true
				break
			}
		}
		if !found {
			s, changed = appendToSection(s, "## Open decisions", "- [ ] "+d), true
		}
	}
	if !changed {
		return nil
	}
	s, err = intake.SetFrontmatter(s, []string{"decisions_seeded"}, map[string]string{"decisions_seeded": fmt.Sprint(len(wi.OpenDecisions))})
	if err != nil {
		return err
	}
	return intake.WriteAtomic(path, s)
}

// createSpec crea la spec con el WorkItem ya promovido y le añade, citado, el
// material del FTD. New la genera en una bóveda temporal y a la real llega
// completa y de una vez: un corte nunca deja una spec a medias sin
// promoted_from, que la reanudación tomaría por ajena.
func (p promotion) createSpec(specPath string, ftd bfcore.Document, ftdRaw []byte, project, abs, prior string, tasks []Task) error {
	tmp, err := os.MkdirTemp("", "bf-promote-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	draft, err := New(NewOptions{WorkItemPath: p.workItemPath, Vault: tmp, Project: project,
		Author: ftd.Meta.Extra["author"], Branch: ftd.Meta.Extra["branch"], Now: p.now})
	if err != nil {
		return err
	}
	specRaw, err := os.ReadFile(draft)
	if err != nil {
		return err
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
	respect := quoted(p.respect)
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
	s := string(specRaw)
	if intent := ownText(sectionLines(string(ftdRaw), "## Intent")); intent != "" {
		s = insertAfterHeading(s, "## What the user can do", quoted("Del FTD promovido (Intent):\n\n"+noLinks(intent)))
	}
	s = insertAfterHeading(s, "## What it must respect", respect)
	s = insertAfterHeading(s, "## How it proves it", proves)
	s, err = intake.SetFrontmatter(s, []string{"promoted_from", "prior_branch"}, map[string]string{
		"promoted_from": intake.Quote(filepath.ToSlash(filepath.Join("..", "ftd", filepath.Base(abs)))), "prior_branch": intake.Quote(prior)})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(specPath), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(specPath); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("ya existe %s (otro WorkItem con el mismo título)", specPath)
	}
	return intake.WriteAtomic(specPath, s)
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
