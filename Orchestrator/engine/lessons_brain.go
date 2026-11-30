package orchestrator

// Persistencia de las lecciones en la bóveda de 0_Brain.
//
// Las lecciones son conocimiento de la factoría: viven en un documento OKF de la
// bóveda (wiki/bf-lecciones.md), compartido por todos los proyectos y escrito
// solo con brain.ProposeUpdate + ApplyUpdate (G4, validación OKF, diario
// fail-closed y log.md). Un único documento y no uno por alcance, porque el
// alcance no es fijo: bf lo calcula a partir de la evidencia y una lección de
// proyecto pasa a global cuando la confirma un segundo proyecto.
//
// El workdir de cada repositorio guarda solo contabilidad operativa (retro.json:
// qué observaciones de ese repositorio ya se procesaron) y la telemetría en bruto
// (events.jsonl), que no es conocimiento.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	approver "blackfactory/approver"
	brain "blackfactory/brain"
	"blackfactory/pkg/bfcore"
)

const (
	// LessonsDocPath es el documento de la bóveda con las lecciones.
	LessonsDocPath   = "wiki/bf-lecciones.md"
	lessonsDocTitle  = "Lecciones aprendidas de Black Factory"
	lessonsProject   = "black-factory"
	lessonsDataFence = "```json bf-lecciones"
)

// vaultLessons es la parte compartida: lecciones y observaciones citadas.
type vaultLessons struct {
	Next    int                  `json:"next"`
	Lessons []Lesson             `json:"lessons"`
	Obs     map[string]LessonObs `json:"obs"`
}

// retroBook es la contabilidad de la retro en el workdir de un repositorio.
type retroBook struct {
	Processed []string       `json:"processed"`
	Seen      map[string]int `json:"seen,omitempty"`
}

func retroBookPath(workdir string) string     { return filepath.Join(workdir, "retro.json") }
func legacyLessonsPath(workdir string) string { return filepath.Join(workdir, "lecciones.json") }
func lessonsDocFile(vault string) string {
	return filepath.Join(vault, filepath.FromSlash(LessonsDocPath))
}

// loadVaultLessons lee el bloque de datos del documento de la bóveda (vacío si no existe).
func loadVaultLessons(vault string) (vaultLessons, error) {
	v := vaultLessons{Next: 1, Obs: map[string]LessonObs{}}
	if strings.TrimSpace(vault) == "" {
		return v, errors.New("lecciones: falta la bóveda de 0_Brain (--vault)")
	}
	raw, err := os.ReadFile(lessonsDocFile(vault))
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	i := strings.Index(s, lessonsDataFence+"\n")
	if i < 0 {
		return v, fmt.Errorf("%s: falta el bloque de datos %q", LessonsDocPath, lessonsDataFence)
	}
	body := s[i+len(lessonsDataFence)+1:]
	j := strings.Index(body, "\n```")
	if j < 0 {
		return v, fmt.Errorf("%s: el bloque de datos no está cerrado", LessonsDocPath)
	}
	if err := json.Unmarshal([]byte(body[:j]), &v); err != nil {
		return v, fmt.Errorf("%s: %w", LessonsDocPath, err)
	}
	if v.Obs == nil {
		v.Obs = map[string]LessonObs{}
	}
	if v.Next < 1 {
		v.Next = 1
	}
	return v, nil
}

func loadRetroBook(workdir string) (retroBook, error) {
	b := retroBook{Seen: map[string]int{}}
	if workdir == "" {
		return b, nil
	}
	raw, err := os.ReadFile(retroBookPath(workdir))
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return b, fmt.Errorf("%s: %w", retroBookPath(workdir), err)
	}
	if b.Seen == nil {
		b.Seen = map[string]int{}
	}
	return b, nil
}

// LoadLessons combina las lecciones de la bóveda con la contabilidad del workdir
// (workdir vacío: solo la bóveda, como al inyectar lecciones en los prompts).
func LoadLessons(vault, workdir string) (LessonStore, error) {
	v, err := loadVaultLessons(vault)
	if err != nil {
		return LessonStore{}, err
	}
	b, err := loadRetroBook(workdir)
	if err != nil {
		return LessonStore{}, err
	}
	return LessonStore{Next: v.Next, Lessons: v.Lessons, Obs: v.Obs, Processed: b.Processed, Seen: b.Seen}, nil
}

// saveLessons reparte la vista combinada: la contabilidad al workdir y las
// lecciones a la bóveda.
func saveLessons(vault, workdir string, st LessonStore) error {
	if workdir != "" {
		if err := os.MkdirAll(workdir, 0o755); err != nil {
			return err
		}
		if err := approver.WriteJSONAtomic(retroBookPath(workdir), retroBook{Processed: st.Processed, Seen: st.Seen}); err != nil {
			return err
		}
	}
	return saveVaultLessons(vault, vaultLessons{Next: st.Next, Lessons: st.Lessons, Obs: st.Obs})
}

// redactLessons quita del texto lo que G4 no admite en la bóveda (rutas de
// perfil de usuario, correos): las observaciones citan comandos y rutas reales.
func redactLessons(v *vaultLessons) {
	for i := range v.Lessons {
		v.Lessons[i].Trigger = bfcore.RedactAllG4(v.Lessons[i].Trigger)
		v.Lessons[i].Action = bfcore.RedactAllG4(v.Lessons[i].Action)
	}
	for k, o := range v.Obs {
		o.Text = bfcore.RedactAllG4(o.Text)
		v.Obs[k] = o
	}
}

// saveVaultLessons escribe el documento con brain.ProposeUpdate + ApplyUpdate.
// No hace nada si los datos no cambian (ni crea un documento vacío).
func saveVaultLessons(vault string, v vaultLessons) error {
	if v.Obs == nil {
		v.Obs = map[string]LessonObs{}
	}
	redactLessons(&v)
	cur, err := loadVaultLessons(vault)
	if err != nil {
		return err
	}
	_, statErr := os.Stat(lessonsDocFile(vault))
	exists := statErr == nil
	if !exists && len(v.Lessons) == 0 {
		return nil
	}
	if exists && reflect.DeepEqual(normVault(cur), normVault(v)) {
		return nil
	}
	body, err := renderLessonsDoc(v)
	if err != nil {
		return err
	}
	prop, err := brain.ProposeUpdate(vault, brain.ProposeRequest{
		TargetPath: LessonsDocPath,
		Title:      lessonsDocTitle,
		Project:    lessonsProject,
		DocType:    "wiki",
		Tags:       []string{"bf", "lecciones"},
		AuthorRole: "Orchestrator",
		Reason:     "bf retro",
		Content:    body,
	})
	if err != nil {
		return fmt.Errorf("lecciones: proponiendo %s: %w", LessonsDocPath, err)
	}
	if _, err := brain.ApplyUpdate(vault, brain.ApplyOptions{ProposalPath: prop.ProposalPath}); err != nil && !errors.Is(err, brain.ErrNoOpUpdate) {
		return fmt.Errorf("lecciones: aplicando %s: %w", LessonsDocPath, err)
	}
	return nil
}

// normVault deja comparables dos estados (nil y vacío son lo mismo).
func normVault(v vaultLessons) vaultLessons {
	out := vaultLessons{Next: v.Next, Lessons: v.Lessons, Obs: v.Obs}
	if len(out.Lessons) == 0 {
		out.Lessons = nil
	}
	if len(out.Obs) == 0 {
		out.Obs = nil
	}
	return out
}

func renderLessonsDoc(v vaultLessons) (string, error) {
	js, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# " + lessonsDocTitle + "\n\n")
	b.WriteString("Mantenido por `bf retro` a partir de los resultados verificados de las tareas (no editar a mano: usa `bf retro --pin|--discard|--activate L-NNN`).\n")
	fmt.Fprintf(&b, "Se inyectan en los prompts las de confianza ≥ %.1f (máximo %d por rol). Las de alcance «proyecto» solo llegan a tareas de sus proyectos; una lección pasa a «global» cuando la confirman dos proyectos.\n\n", LessonMinConfidence, LessonMaxInjected)
	b.WriteString("| ID | Rol | Confianza | Estado | Alcance | Proyectos | Cuando… | Acción | Evidencia |\n|---|---|---|---|---|---|---|---|---|\n")
	ls := append([]Lesson{}, v.Lessons...)
	sort.SliceStable(ls, func(i, j int) bool { return ls[i].Confidence > ls[j].Confidence })
	esc := func(s string) string { return strings.ReplaceAll(s, "|", "\\|") }
	for _, l := range ls {
		fmt.Fprintf(&b, "| %s | %s | %.1f | %s | %s | %s | %s | %s | %s |\n", l.ID, l.Role, l.Confidence, l.Status, l.Scope,
			esc(strings.Join(l.Projects, ", ")), esc(l.Trigger), esc(l.Action), esc(strings.Join(l.Evidence, ", ")))
	}
	if len(ls) == 0 {
		b.WriteString("| — | | | | | | | | |\n")
	}
	b.WriteString("\n## Datos\n\nFuente de verdad para bf (lecciones y observaciones citadas):\n\n")
	b.WriteString(lessonsDataFence + "\n" + string(js) + "\n```\n")
	return b.String(), nil
}

// SetLessonStatus fija, descarta o reactiva una lección de la bóveda (decisión humana).
func SetLessonStatus(vault, id, status string) error {
	if status != LessonActive && status != LessonPinned && status != LessonDiscarded {
		return fmt.Errorf("estado %q no válido (activa | fijada | descartada)", status)
	}
	st, err := LoadLessons(vault, "")
	if err != nil {
		return err
	}
	for i := range st.Lessons {
		if st.Lessons[i].ID == id {
			st.Lessons[i].Status = status
			scoreLessons(&st)
			return saveLessons(vault, "", st)
		}
	}
	return fmt.Errorf("no existe la lección %s", id)
}

// taskProjects lee el proyecto de cada tarea del workdir (de su build.json).
func taskProjects(workdir string) map[string]string {
	out := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(workdir, "gengis", "gengis_task", "*", "build.json"))
	for _, f := range files {
		var man struct {
			Doc string `json:"doc"`
		}
		if raw, err := os.ReadFile(f); err == nil && json.Unmarshal(raw, &man) == nil {
			out[filepath.Base(filepath.Dir(f))] = projectOf(man.Doc)
		}
	}
	return out
}

// MigrateLegacyLessons pasa un <workdir>/lecciones.json de versiones anteriores
// a la bóveda: las lecciones y sus observaciones van al documento compartido
// (con referencias <proyecto>/<tarea>/…, renumerando si el ID ya existe allí) y la
// contabilidad a retro.json. El archivo antiguo queda como lecciones.json.migrado.
// Devuelve cuántas lecciones migró.
func MigrateLegacyLessons(vault, workdir string) (int, error) {
	if workdir == "" {
		return 0, nil
	}
	raw, err := os.ReadFile(legacyLessonsPath(workdir))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var old LessonStore
	if err := json.Unmarshal(raw, &old); err != nil {
		return 0, fmt.Errorf("%s: %w", legacyLessonsPath(workdir), err)
	}
	projects := taskProjects(workdir)
	ns := func(ref string) string {
		if o, ok := old.Obs[ref]; ok && o.Project != "" && !strings.HasPrefix(ref, o.Project+"/") {
			return o.Project + "/" + ref
		}
		task, _, _ := strings.Cut(ref, "/")
		if p := projects[task]; p != "" && !strings.HasPrefix(ref, p+"/") {
			return p + "/" + ref
		}
		return ref
	}
	nsAll := func(refs []string) []string {
		var out []string
		for _, r := range refs {
			out = append(out, ns(r))
		}
		return out
	}

	st, err := LoadLessons(vault, workdir)
	if err != nil {
		return 0, err
	}
	for ref, o := range old.Obs {
		o.Ref = ns(ref)
		st.Obs[o.Ref] = o
	}
	idx, norm := map[string]int{}, map[string]int{}
	for i, l := range st.Lessons {
		idx[l.ID] = i
		norm[normLesson(l.Role, l.Trigger, l.Action)] = i
	}
	migrated := 0
	for _, l := range old.Lessons {
		l.Evidence, l.Contradicts = nsAll(l.Evidence), nsAll(l.Contradicts)
		if i, ok := norm[normLesson(l.Role, l.Trigger, l.Action)]; ok {
			cur := &st.Lessons[i]
			cur.Evidence, cur.Contradicts = union(cur.Evidence, l.Evidence), union(cur.Contradicts, l.Contradicts)
			if l.Status != LessonActive {
				cur.Status = l.Status // una decisión humana se conserva
			}
			migrated++
			continue
		}
		if _, taken := idx[l.ID]; taken || l.ID == "" {
			l.ID = fmt.Sprintf("L-%03d", st.Next)
		}
		var n int
		if _, err := fmt.Sscanf(l.ID, "L-%d", &n); err == nil && n >= st.Next {
			st.Next = n + 1
		}
		idx[l.ID] = len(st.Lessons)
		norm[normLesson(l.Role, l.Trigger, l.Action)] = len(st.Lessons)
		st.Lessons = append(st.Lessons, l)
		migrated++
	}
	for _, r := range nsAll(old.Processed) {
		if !contains(st.Processed, r) {
			st.Processed = append(st.Processed, r)
		}
	}
	sort.Strings(st.Processed)
	for r, n := range old.Seen {
		if k := ns(r); n > st.Seen[k] {
			st.Seen[k] = n
		}
	}
	scoreLessons(&st)
	if err := saveLessons(vault, workdir, st); err != nil {
		return 0, err
	}
	if err := os.Rename(legacyLessonsPath(workdir), legacyLessonsPath(workdir)+".migrado"); err != nil {
		return migrated, err
	}
	_ = os.Remove(filepath.Join(workdir, "lecciones.md"))
	return migrated, nil
}
