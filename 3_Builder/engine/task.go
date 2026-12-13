package builder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
	specwriter "blackfactory/specwriter"
	ring "gengiswap/ring"
)

// Manifest enlaza una tarea de gengis con su documento origen (build.json).
type Manifest struct {
	Doc        string `json:"doc"`
	DocType    string `json:"doc_type"`
	Repo       string `json:"repo"`
	Worktree   string `json:"worktree"`
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"` // commit del que parte la rama del build (base de la revisión)
	// CoversPaths es el alcance del documento al crear la tarea: 6_Filtro_de_Riesgo
	// detecta si se amplía después (un FTD no tiene approval_hash).
	CoversPaths     []string               `json:"covers_paths,omitempty"`
	Maturity        string                 `json:"maturity,omitempty"`
	Formatters      []bfcore.FormatterRule `json:"formatters,omitempty"`
	Sidecars        []string               `json:"sidecars,omitempty"`
	IgnoreGenerated []string               `json:"ignore_generated,omitempty"`
	CreatedAt       string                 `json:"created_at"`
	Chunks          []ManifestChunk        `json:"chunks"`
}

// ManifestChunk relaciona un chunk con la tarea del documento. Las tareas se
// identifican por texto + comprobación + ordinal (posición entre las tareas
// de la sección), para no confundir tareas con el mismo texto. Text vacío =
// chunk de integración.
type ManifestChunk struct {
	ID       string `json:"id"`
	TaskText string `json:"task_text"`
	Check    string `json:"check,omitempty"`
	Ordinal  int    `json:"ordinal"`
	Kind     string `json:"kind,omitempty"` // "" (tarea o integración) | rework
}

// TaskOptions describe la generación de una tarea gengis.
type TaskOptions struct {
	DocPath         string                 // FTD o plan que supera su gate
	Repo            string                 // repositorio destino (cualquier ruta dentro de él)
	TasksRoot       string                 // carpeta donde se crea <slug>/ (p. ej. GengiSWAP/gengis_task)
	WorktreeRoot    string                 // carpeta de worktrees (por defecto <repo>/../<repo>.worktrees)
	Branch          string                 // rama nueva del build (por defecto bf/<slug>); no debe existir
	From            string                 // opcional: la rama nueva parte de este ref (p. ej. la rama de un FTD promovido); la base de revisión sigue siendo su merge-base con HEAD
	Maturity        string                 // opcional: override de madurez (beta | prod)
	Formatters      []bfcore.FormatterRule // opcional: override de reglas de auto-formateo
	Sidecars        []string               // opcional: override de sufijos/patrones sidecar
	IgnoreGenerated []string               // opcional: override de patrones de generados a ignorar
	Now             time.Time
}

// TaskResult resume lo creado.
type TaskResult struct {
	TaskDir  string `json:"task_dir"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	Chunks   int    `json:"chunks"`
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func headingFor(docType string) string {
	if docType == specwriter.TypePlan {
		return "## Tasks"
	}
	return "## Checklist"
}

// Task crea la carpeta de tarea gengis y un worktree en una rama NUEVA propia
// del build a partir de un FTD o plan. Si algo falla, deshace lo creado.
func Task(o TaskOptions) (TaskResult, error) {
	r, err := gateOK(o.DocPath)
	if err != nil {
		return TaskResult{}, err
	}
	switch r.Type {
	case specwriter.TypeFTD:
	case specwriter.TypePlan:
		if err := checkPlanSpec(o.DocPath); err != nil {
			return TaskResult{}, err
		}
	default:
		return TaskResult{}, fmt.Errorf("build task admite FTD o plan (type=%s); una spec necesita antes «build plan»", r.Type)
	}
	doc, err := readDoc(o.DocPath)
	if err != nil {
		return TaskResult{}, err
	}
	all := specwriter.ListTasks(doc.Raw, headingFor(r.Type))
	var chunks []ManifestChunk
	for i, t := range all {
		if !t.Done {
			chunks = append(chunks, ManifestChunk{TaskText: t.Text, Check: t.Check, Ordinal: i})
		}
	}
	if len(chunks) == 0 {
		return TaskResult{}, fmt.Errorf("el documento no tiene tareas pendientes en %s", headingFor(r.Type))
	}
	if len(doc.Meta.CoversPaths) == 0 {
		return TaskResult{}, errors.New("el documento no tiene covers_paths: definen el alcance (Puede modificar) de la tarea")
	}

	slug := strings.TrimSuffix(filepath.Base(o.DocPath), ".md")
	if strings.TrimSpace(o.From) != "" {
		// Tras una promoción, el FTD ya ocupa bf/<slug>, su worktree y su tarea.
		slug += "-asdd"
	}
	branch := strings.TrimSpace(o.Branch)
	if branch == "" {
		branch = "bf/" + slug
	}
	top, err := git(o.Repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return TaskResult{}, fmt.Errorf("el repositorio destino no es un repo Git: %w", err)
	}
	if issues := bfcore.ValidateRepoCoverPaths(top, doc.Meta.CoversPaths); len(issues) > 0 {
		return TaskResult{}, fmt.Errorf("covers_paths inválidos respecto al repositorio:\n%s", bfcore.FormatRepoPathIssues(issues))
	}
	if _, err := git(top, "check-ref-format", "--branch", branch); err != nil {
		return TaskResult{}, fmt.Errorf("nombre de rama no válido %q", branch)
	}
	// La rama del build es siempre nueva: así gengis nunca hace commits en una
	// rama compartida (p. ej. main o la rama actual del usuario).
	if _, err := git(top, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return TaskResult{}, fmt.Errorf("la rama %q ya existe: build trabaja siempre en una rama nueva propia (usa --branch con otro nombre)", branch)
	}
	wtRoot := o.WorktreeRoot
	if wtRoot == "" {
		wtRoot = filepath.Join(filepath.Dir(top), filepath.Base(top)+".worktrees")
	}
	wt, _ := filepath.Abs(filepath.Join(wtRoot, slug))
	tasksRoot, _ := filepath.Abs(o.TasksRoot)
	taskDir := filepath.Join(tasksRoot, slug)
	for _, p := range []string{wt, taskDir} {
		if _, err := os.Stat(p); err == nil {
			return TaskResult{}, fmt.Errorf("ya existe %s; no se sobrescribe", p)
		}
	}

	baseCommit, err := git(top, "rev-parse", "HEAD")
	if err != nil {
		return TaskResult{}, err
	}
	start := baseCommit
	if from := strings.TrimSpace(o.From); from != "" {
		// Conserva el trabajo de from, pero la revisión cubre todo lo que
		// añade respecto a la rama principal (incluido ese trabajo previo).
		if start, err = git(top, "rev-parse", "--verify", from+"^{commit}"); err != nil {
			return TaskResult{}, fmt.Errorf("--from %q no es un commit o rama válidos", from)
		}
		switch {
		case start == baseCommit:
			return TaskResult{}, fmt.Errorf("HEAD del repo es la propia rama --from %q: haz checkout de la rama principal para que la revisión incluya el trabajo previo", from)
		case func() bool { _, err := git(top, "merge-base", "--is-ancestor", start, baseCommit); return err == nil }():
			start = baseCommit // el trabajo previo ya está integrado en HEAD
		default:
			if baseCommit, err = git(top, "merge-base", start, baseCommit); err != nil {
				return TaskResult{}, fmt.Errorf("--from %q no comparte historia con HEAD", from)
			}
		}
	}

	// Carga inmutable de .blackfactory.json desde BaseCommit (nunca desde el worktree mutable).
	baseCfg, err := bfcore.LoadProjectConfigFromGit(top, baseCommit)
	if err != nil {
		return TaskResult{}, fmt.Errorf("cargando .blackfactory.json en %s: %w", baseCommit, err)
	}
	maturityOverride := strings.TrimSpace(o.Maturity)
	if maturityOverride == "" {
		maturityOverride = strings.TrimSpace(doc.Meta.Extra["maturity"])
	}
	cfg, err := bfcore.MergeProjectConfig(baseCfg, bfcore.ProjectConfig{
		Maturity:        maturityOverride,
		Formatters:      o.Formatters,
		Sidecars:        o.Sidecars,
		IgnoreGenerated: o.IgnoreGenerated,
	})
	if err != nil {
		return TaskResult{}, fmt.Errorf("configuración de proyecto inválida: %w", err)
	}

	// 1) Escribe la tarea completa en una carpeta temporal.
	if err := os.MkdirAll(tasksRoot, 0o755); err != nil {
		return TaskResult{}, err
	}
	tmp, err := os.MkdirTemp(tasksRoot, ".build-"+slug+"-")
	if err != nil {
		return TaskResult{}, err
	}
	cleanupTmp := func() { os.RemoveAll(tmp) }
	docAbs, _ := filepath.Abs(o.DocPath)
	for i := range chunks {
		chunks[i].ID = fmt.Sprintf("%0*d_%s", idWidth(len(chunks)+1), i+1, chunkSlug(chunks[i].TaskText))
	}
	chunks = append(chunks, ManifestChunk{ID: fmt.Sprintf("%0*d_integracion", idWidth(len(chunks)+1), len(chunks)+1), Ordinal: -1})
	man := Manifest{
		Doc:             docAbs,
		DocType:         r.Type,
		Repo:            top,
		Worktree:        wt,
		Branch:          branch,
		BaseCommit:      baseCommit,
		CoversPaths:     append([]string{}, doc.Meta.CoversPaths...),
		Maturity:        cfg.Maturity,
		Formatters:      cfg.Formatters,
		Sidecars:        cfg.Sidecars,
		IgnoreGenerated: cfg.IgnoreGenerated,
		CreatedAt:       o.Now.Format(time.RFC3339),
		Chunks:          chunks,
	}
	if err := writeTask(tmp, man, slug, doc.Meta.Title, doc.Meta.ID, doc.Meta.CoversPaths); err != nil {
		cleanupTmp()
		return TaskResult{}, err
	}

	// 2) Crea el worktree en la rama nueva; 3) publica la tarea. Si algo falla, deshace.
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		cleanupTmp()
		return TaskResult{}, err
	}
	if _, err := git(top, "worktree", "add", "-b", branch, wt, start); err != nil {
		cleanupTmp()
		return TaskResult{}, err
	}
	rollback := func() {
		git(top, "worktree", "remove", "--force", wt)
		git(top, "branch", "-D", branch)
		cleanupTmp()
	}
	if err := os.Rename(tmp, taskDir); err != nil {
		rollback()
		return TaskResult{}, err
	}
	// 4) El documento registra la rama en la que se construye.
	raw, err := os.ReadFile(o.DocPath)
	if err == nil {
		var out string
		if out, err = intake.SetFrontmatter(string(raw), []string{"branch"}, map[string]string{"branch": intake.Quote(branch)}); err == nil {
			err = intake.WriteAtomic(o.DocPath, out)
		}
	}
	if err != nil {
		git(top, "worktree", "remove", "--force", wt)
		git(top, "branch", "-D", branch)
		os.RemoveAll(taskDir)
		return TaskResult{}, fmt.Errorf("actualizando branch en el documento: %w", err)
	}
	return TaskResult{TaskDir: taskDir, Worktree: wt, Branch: branch, Chunks: len(chunks)}, nil
}

func writeTask(dir string, man Manifest, slug, title, docID string, covers []string) error {
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		return err
	}
	for i, c := range man.Chunks {
		text, check := c.TaskText, c.Check
		red := true
		if text == "" {
			text = "Integración: suite completa y revisión del alcance"
			check = "Suite completa en verde y solo archivos de «Puede modificar» cambiados respecto a la rama base"
			red = false // la integración no introduce comportamiento nuevo
		}
		if err := writeFile(filepath.Join(dir, "chunks", c.ID+".md"), chunkMD(i+1, text, check, red)); err != nil {
			return err
		}
	}
	if err := writeFile(filepath.Join(dir, "index.md"), indexMD(slug, title, docID, man.Doc, man.Worktree, man.Repo, man.Branch, covers, man.Sidecars, man.IgnoreGenerated, man.Chunks)); err != nil {
		return err
	}
	js, _ := json.MarshalIndent(man, "", "  ")
	return writeFile(filepath.Join(dir, "build.json"), string(js)+"\n")
}

// checkPlanSpec exige que el plan siga ligado a la spec aprobada de la que
// salió: mismo id y mismo approval_hash que cuando se creó el plan.
func checkPlanSpec(planPath string) error {
	plan, err := readDoc(planPath)
	if err != nil {
		return err
	}
	rel := strings.TrimSpace(plan.Meta.Extra["spec_path"])
	if rel == "" {
		return errors.New("el plan no indica spec_path")
	}
	specPath := filepath.Join(filepath.Dir(planPath), filepath.FromSlash(rel))
	r, err := gateOK(specPath)
	if err != nil {
		return fmt.Errorf("la spec del plan no está aprobada o cambió tras aprobarse: %w", err)
	}
	if r.Type != specwriter.TypeSpec {
		return fmt.Errorf("spec_path no apunta a una spec (type=%s)", r.Type)
	}
	spec, err := readDoc(specPath)
	if err != nil {
		return err
	}
	if spec.Meta.ID != strings.TrimSpace(plan.Meta.Extra["spec"]) {
		return fmt.Errorf("spec_path apunta a %q, pero el plan es de %q", spec.Meta.ID, plan.Meta.Extra["spec"])
	}
	if want := strings.TrimSpace(plan.Meta.Extra["spec_approval_hash"]); want == "" || want != strings.TrimSpace(spec.Meta.Extra["approval_hash"]) {
		return errors.New("la spec del plan se aprobó con otro contenido después de crear el plan: revisa el plan y regéneralo con build plan")
	}
	return nil
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func chunkSlug(text string) string {
	s := specwriter.Slugify(text)
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		s = "tarea"
	}
	return s
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// chunkMD genera un chunk. En los de tarea, la «Comprobación roja» (comandos
// que deben fallar sin la entrega, solo con sus tests) la ejecuta gengis; se
// puede declarar «ninguna — motivo» si no aplica (p. ej. solo documentación).
func chunkMD(n int, text, check string, red bool) string {
	redLine := ""
	if red {
		redLine = "- *Comprobación roja:* `<COMANDO_ROJO>`\n"
	}
	return fmt.Sprintf("# Chunk %02d: %s\n\n- *Descripción:* %s\n- *Criterio de aceptación:* %s\n"+
		"- *Verificación:* `<COMANDO_VERIFICACION>`\n%s- *Prueba de que puede fallar:* <PRUEBA_DE_FALLO>\n",
		n, oneLine(text), oneLine(text), oneLine(check), redLine)
}

func indexMD(slug, title, docID, docPath, wt, repo, branch string, covers, sidecars, ignoreGenerated []string, chunks []ManifestChunk) string {
	scopeSection := ring.FormatScopeSection(ring.Scope{
		CanModify:       covers,
		Sidecars:        sidecars,
		IgnoreGenerated: ignoreGenerated,
	})
	var trace strings.Builder
	for _, c := range chunks {
		src := c.TaskText
		if src == "" {
			src = "(integración, añadido por build)"
		}
		trace.WriteString("  - " + c.ID + " ← " + oneLine(src) + "\n")
	}
	return "# Mapa de Tarea: " + slug + "\n" +
		"Plantilla: build v1 (3_Builder)\n\n" +
		"**Objetivo genérico:** " + oneLine(title) + " (documento " + docID + ")\n\n" +
		scopeSection +
		"- Mutación de datos (G3): no autorizada\n\n" +
		"## Directorio de Destino Real\n" +
		"- Repositorio destino: `" + filepath.ToSlash(wt) + "`\n" +
		"- Worktree de " + filepath.ToSlash(repo) + " en la rama " + branch + "\n\n" +
		"## Supuestos y Stack Tecnológico\n" +
		"- **Máx. intentos por chunk:** 3\n\n" +
		"## Documento origen\n" +
		"- Documento: " + filepath.ToSlash(docPath) + "\n" +
		"- Trazabilidad (chunk ← tarea del documento):\n" + trace.String()
}

var (
	rePlaceholder = regexp.MustCompile(`<[A-Z][A-Z0-9_]{2,}>`)
	// Solo los campos que completa el Preparador; la descripción y el criterio
	// vienen del documento y pueden contener texto como <HTML>.
	rePrepField = regexp.MustCompile(`^\s*-\s*\*(Verificación|Comprobación roja|Prueba de que puede fallar):\*`)
)

// Ready comprueba que la tarea no tiene marcadores pendientes en los campos del
// Preparador y que gengis la parsea; replica la validación de chunks de gengis.
func Ready(taskDir string) []string {
	var issues []string
	files, _ := filepath.Glob(filepath.Join(taskDir, "chunks", "*.md"))
	sort.Strings(files)
	if _, err := os.Stat(filepath.Join(taskDir, "index.md")); err != nil {
		issues = append(issues, err.Error())
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			issues = append(issues, err.Error())
			continue
		}
		for i, l := range strings.Split(string(raw), "\n") {
			if !rePrepField.MatchString(l) {
				continue
			}
			for _, m := range rePlaceholder.FindAllString(l, -1) {
				issues = append(issues, fmt.Sprintf("%s:%d: marcador sin completar %s", filepath.Base(f), i+1, m))
			}
		}
	}
	if _, _, chunks, _, err := ring.ParseTaskFromDir(taskDir); err != nil {
		issues = append(issues, "gengis no puede parsear la tarea: "+err.Error())
	} else {
		issues = append(issues, validateChunks(chunks)...)
		// Los chunks de tarea (no la integración ni las correcciones) deben
		// declarar su comprobación roja o por qué no aplica.
		if man, err := readManifestFile(taskDir); err == nil {
			task := map[string]bool{}
			for _, mc := range man.Chunks {
				if mc.TaskText != "" && mc.Kind == "" {
					task[mc.ID] = true
				}
			}
			for _, c := range chunks {
				if task[c.ID] && len(c.RedChecks) == 0 && c.RedSkip == "" {
					issues = append(issues, fmt.Sprintf("%s: falta la «Comprobación roja» (comando que falla sin el cambio, o «ninguna — motivo»)", c.ID))
				}
			}
		}
		// Lo que de verdad ejecutará gengis, sea cual sea el formato de la línea.
		seen := strings.Join(issues, "\n")
		for _, c := range chunks {
			for _, v := range append(append(append([]string{}, c.VerifyCommands...), c.RedChecks...), c.FailureProof, c.RedSkip) {
				for _, m := range rePlaceholder.FindAllString(v, -1) {
					if msg := fmt.Sprintf("%s: marcador sin completar %s", c.ID, m); !strings.Contains(seen, "marcador sin completar "+m) {
						issues = append(issues, msg)
					}
				}
			}
		}
	}
	return issues
}

// validateChunks replica validateChunks de gengis (ring.go), no exportado, para
// no modificar el núcleo del motor (zona de riesgo RZ-001).
func validateChunks(chunks []ring.Chunk) []string {
	if len(chunks) == 0 {
		return []string{"la tarea no tiene chunks"}
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range chunks {
		hasCmd := false
		for _, cmd := range c.VerifyCommands {
			hasCmd = hasCmd || strings.TrimSpace(cmd) != ""
		}
		switch {
		case strings.TrimSpace(c.ID) == "":
			out = append(out, "chunk sin ID")
		case seen[c.ID]:
			out = append(out, c.ID+": ID duplicado")
		case strings.TrimSpace(c.Spec) == "":
			out = append(out, c.ID+": sin descripción")
		case len(c.Acceptance) == 0:
			out = append(out, c.ID+": sin criterio de aceptación")
		case strings.TrimSpace(c.FailureProof) == "":
			out = append(out, c.ID+": sin prueba de que puede fallar")
		case !hasCmd:
			out = append(out, c.ID+": sin comando de verificación")
		}
		seen[c.ID] = true
	}
	return out
}

// idWidth es el ancho de los números de chunk: al menos 2 dígitos y los
// necesarios para n, de modo que el orden alfabético de los archivos coincide
// con el de la tarea (100_integracion no queda antes de 10_…).
func idWidth(n int) int {
	w := len(fmt.Sprint(n))
	if w < 2 {
		w = 2
	}
	return w
}
