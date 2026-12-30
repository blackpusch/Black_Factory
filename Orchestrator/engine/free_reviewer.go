package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

// BCSX-R29: Revisor gratuito solo con permiso y firma humana

// Revisor gratuito de respaldo.
//
// Un proveedor gratuito solo revisa como último respaldo de reviewer:security y
// reviewer:quality, y solo si el commit base de la tarea lo permite
// (FreeReviewersAllowed). No recibe las carpetas ni el prompt de los demás:
// trabaja en una carpeta temporal nueva, su único directorio, con:
//
//   - instrucciones/: el rol, _formato.md y las listas del lenguaje;
//   - review/: packet.md o, en una revisión por trozos, solo el trozo que toca;
//   - documento.md: el documento aprobado;
//   - archivos/: los archivos cambiados completos, leídos del commit revisado
//     con git (nunca del disco);
//   - archivos_de_agente/: los cambiados que una CLI podría cargar como
//     instrucciones propias (CLAUDE.md, .claude/…), con otro nombre;
//   - archivos.txt: la lista de cambiados, con los eliminados y los que no se
//     copian (enlaces simbólicos, binarios, submódulos).
//
// Ni la bóveda, ni las lecciones, ni la factoría entran en ella. Las rutas de
// este equipo se sustituyen en las copias (freeReviewRoots). Antes de llamar al
// agente, todas las copias y el prompt pasan el control de privacidad
// (freePrivacy), de fallo cerrado: si algo no se puede comprobar, no se envía
// nada. La carpeta se borra siempre al terminar.

const (
	freeReviewRulesDir  = "instrucciones"
	freeReviewPacketDir = "review"
	freeReviewDocFile   = "documento.md"
	freeReviewFilesDir  = "archivos"
	freeReviewAgentDir  = "archivos_de_agente"
	freeReviewIndexFile = "archivos.txt"

	// freeReviewHiddenPath sustituye a una ruta del equipo sin copia en la carpeta.
	freeReviewHiddenPath = "[ruta no incluida]"
	// freeAgentConfigReason es el motivo de freeIntakeSkipReason para los
	// archivos que un agente podría cargar como propios.
	freeAgentConfigReason = "configuración de agente"
	// freeTermsFile es la lista de términos privados, en la carpeta wiki de la
	// bóveda: uno por línea; las vacías y las que empiezan por # se ignoran.
	freeTermsFile = "terminos-privados.txt"
)

// freeReviewRequest es la revisión que puede recibir un candidato gratuito.
type freeReviewRequest struct {
	packet reviewers.PacketInfo
	role   string // security | quality
	chunk  int    // trozo que toca, desde 1; 0 si el paquete va entero
	// feedback es el aviso de corrección de formato, solo si el borrador que
	// contiene es de un gratuito (ver freeReviewFeedback).
	feedback string
}

// freeReviewCopy es un archivo de la carpeta del gratuito (rel, con «/»).
type freeReviewCopy struct{ rel, text string }

// freeAgentDenied devuelve por qué un candidato gratuito no puede ocupar el
// rol, o "" si puede.
func (r *run) freeAgentDenied(role string, review *freeReviewRequest) string {
	switch {
	case FreeProviderRoles[role]:
		if !r.freeProvidersAllowed() {
			return `necesita "free_providers": true en el .blackfactory.json del repositorio`
		}
	case FreeReviewerRoles[role] && review != nil:
		if !FreeReviewersAllowed(review.packet.Worktree, review.packet.Base) {
			return `como revisor necesita "free_providers": true y "free_reviewers": true en el .blackfactory.json del commit base de la tarea`
		}
	default:
		return "solo intake y retro, y como último respaldo reviewer:security y reviewer:quality"
	}
	return ""
}

func (r *run) setAnsweredBy(role string, a Agent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.answeredBy == nil {
		r.answeredBy = map[string]Agent{}
	}
	r.answeredBy[role] = a
}

// provenance es la procedencia de la última respuesta del revisor role.
func (r *run) provenance(role string) reviewers.Provenance {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.answeredBy["reviewer:"+role].(CLIAgent)
	if !ok {
		return reviewers.Provenance{}
	}
	return reviewers.Provenance{Provider: c.Provider, Free: IsFreeAgent(c)}
}

// freeReviewFeedback es el aviso de corrección que puede recibir un gratuito.
// El borrador de un revisor normal no se le pasa: ese revisor lee la bóveda y
// las lecciones.
func freeReviewFeedback(from reviewers.Provenance, feedback string) string {
	if !from.Free {
		return ""
	}
	return feedback
}

// withFreeReviewerDir prepara la carpeta del revisor gratuito, pasa el control
// de privacidad, llama a fn con la carpeta y el prompt, y la borra siempre al
// volver. Si algo falla antes, fn no se llama; un rechazo de privacidad es un
// *freePrivacyError.
func (r *run) withFreeReviewerDir(ctx context.Context, q freeReviewRequest, fn func(dir, prompt string) error) error {
	project := q.packet.Project
	if project == "" {
		project = r.o.Project
	}
	privacy, err := loadFreePrivacy(r.o.Vault, project)
	if err != nil {
		return err
	}
	roots := freeReviewRoots(r.o.FactoryRoot, r.o.Repo, q.packet, r.o.Vault, r.o.WorkDir)
	return withFreeReviewDir(ctx, r.o.FactoryRoot, q, roots, privacy.check, fn)
}

// withFreeReviewDir es la parte común de la corrida y de bf banco: reúne el
// material, pasa check a cada copia y al prompt y, si todo lo supera, lo escribe
// en una carpeta temporal y llama a fn. factoryRoot es de donde salen las
// instrucciones del revisor.
func withFreeReviewDir(ctx context.Context, factoryRoot string, q freeReviewRequest, roots []freeLocalRoot, check func(freeReviewCopy) error, fn func(dir, prompt string) error) (err error) {
	copies, prompt, err := freeReviewMaterial(ctx, factoryRoot, q, roots)
	if err != nil {
		return err
	}
	// La lista de archivos va la primera: si lo privado está en el nombre de un
	// archivo, el aviso cita archivos.txt y no ese nombre.
	for _, c := range append(slices.Clone(copies), freeReviewCopy{rel: "el prompt", text: prompt}) {
		if err := check(c); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp(freeIntakeTempParent, "bf-revisor-gratuito-*")
	if err != nil {
		return fmt.Errorf("no se pudo crear la carpeta del gratuito: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("no se pudo borrar la carpeta del gratuito: %w", rmErr))
		}
	}()
	for _, c := range copies {
		if err := freeIntakeWriteFile(dir, c.rel, strings.NewReader(c.text), int64(len(c.text))); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(dir, prompt)
}

// ---------------------------------------------------------------- material

// freeReviewMaterial reúne las copias de la carpeta (archivos.txt la primera) y
// el prompt, con las rutas del equipo ya sustituidas. No escribe nada.
func freeReviewMaterial(ctx context.Context, factoryRoot string, q freeReviewRequest, roots []freeLocalRoot) ([]freeReviewCopy, string, error) {
	files, err := freeReviewChangedFiles(ctx, q.packet)
	if err != nil {
		return nil, "", err
	}
	packetName := "packet.md"
	if q.chunk > 0 {
		if q.chunk > len(q.packet.Chunks) {
			return nil, "", fmt.Errorf("el paquete no tiene el trozo %d", q.chunk)
		}
		packetName = q.packet.Chunks[q.chunk-1]
	}
	rules := filepath.Join(factoryRoot, "4_Revisores", "reviewers")
	sources := []struct{ rel, src string }{
		{path.Join(freeReviewPacketDir, packetName), filepath.Join(q.packet.TaskDir, "review", packetName)},
		{freeReviewDocFile, q.packet.Doc},
		{path.Join(freeReviewRulesDir, q.role+".md"), filepath.Join(rules, q.role+".md")},
		{path.Join(freeReviewRulesDir, "_formato.md"), filepath.Join(rules, "_formato.md")},
	}
	var langs []string
	for _, l := range langPacks(factoryRoot, q.packet.ChangedFiles) {
		rel := path.Join(freeReviewRulesDir, "lang", filepath.Base(l))
		langs = append(langs, rel)
		sources = append(sources, struct{ rel, src string }{rel, l})
	}
	copies := files[:1:1]
	for _, s := range sources {
		raw, err := os.ReadFile(s.src)
		if err != nil {
			return nil, "", fmt.Errorf("no se pudo leer %s: %w", s.rel, err)
		}
		copies = append(copies, freeReviewCopy{rel: s.rel, text: string(raw)})
	}
	copies = append(copies, files[1:]...)
	for i := range copies {
		copies[i].text = hideLocalPaths(copies[i].text, roots)
	}
	return copies, hideLocalPaths(freeReviewPrompt(q, packetName, langs), roots), nil
}

// freeReviewPrompt es el encargo del revisor gratuito: el de reviewerPrompt con
// rutas relativas a su carpeta, sin bóveda ni lecciones.
func freeReviewPrompt(q freeReviewRequest, packetName string, langs []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `Lee y sigue exactamente estas instrucciones de revisor. Todo lo que necesitas está en tu directorio de trabajo y las rutas son relativas a él; no busques nada fuera.
1. Tu rol: %[1]s/%[2]s.md
2. Formato obligatorio de tu respuesta: %[1]s/_formato.md
3. Paquete de revisión (ID %[3]s): %[4]s/%[5]s
4. Documento aprobado: %[6]s
5. Archivos cambiados completos, tal como están en el commit revisado: carpeta %[7]s/. %[8]s los lista todos, con los eliminados y los que no se copiaron.`,
		freeReviewRulesDir, q.role, q.packet.ID, freeReviewPacketDir, packetName, freeReviewDocFile, freeReviewFilesDir, freeReviewIndexFile)
	for i, l := range langs {
		fmt.Fprintf(&b, "\n%d. Checklist del lenguaje del diff (aplica la sección de tu rol): %s", 6+i, l)
	}
	fmt.Fprintf(&b, `
En el informe cita cada archivo con su ruta en el repositorio, como aparece en %[1]s y sin el prefijo %[2]s/ (%[2]s/src/a.go se escribe src/a.go).
No modifiques nada.
Tu respuesta final debe ser ÚNICAMENTE el informe, en el formato de _formato.md, sin texto antes ni después.`, freeReviewIndexFile, freeReviewFilesDir)
	if q.chunk > 0 {
		b.WriteString(reviewerChunkPrompt(q.chunk, len(q.packet.Chunks), path.Join(freeReviewPacketDir, packetName)))
		b.WriteString(" El archivo packet.md que cita el trozo no se incluye.")
	}
	return b.String() + q.feedback + dataNote
}

// freeReviewChangedFiles lee del commit revisado los archivos cambiados del
// paquete. La primera copia es archivos.txt.
func freeReviewChangedFiles(ctx context.Context, p reviewers.PacketInfo) ([]freeReviewCopy, error) {
	entries, err := freeIntakeListTree(ctx, p.Worktree, p.Head)
	if err != nil {
		return nil, err
	}
	tree := make(map[string]freeIntakeTreeEntry, len(entries))
	for _, e := range entries {
		tree[e.Path] = e
	}
	base := p.Base
	if p.EffectiveBase != "" {
		base = p.EffectiveBase
	}
	var index strings.Builder
	index.WriteString("Archivos cambiados. Salvo que se indique otra cosa, su contenido completo está en " + freeReviewFilesDir + "/ con la misma ruta; los que no han cambiado no se incluyen.\n")
	copies := []freeReviewCopy{{rel: freeReviewIndexFile}}
	seen := map[string]bool{}
	for _, f := range p.ChangedFiles {
		note, text := "", ""
		rel := path.Join(freeReviewFilesDir, f)
		e, ok := tree[f]
		if !ok {
			note = "sin versionar en el commit revisado: no se copia"
			if _, err := gitOutput(p.Worktree, "cat-file", "-e", base+":"+f); err == nil {
				note = "eliminado"
			}
		} else if reason := freeIntakeSkipReason(e); reason != "" && reason != freeAgentConfigReason {
			note = reason + ": no se copia"
		} else {
			if reason != "" {
				rel = path.Join(freeReviewAgentDir, strings.ReplaceAll(f, "/", "__")+".txt")
				note = reason + ": copiado como " + rel
			}
			raw, err := exec.CommandContext(ctx, "git", "-C", p.Worktree, "cat-file", "blob", e.Hash).Output()
			if err != nil {
				return nil, fmt.Errorf("git cat-file: no se pudo leer un archivo del commit revisado: %w", err)
			}
			text = string(raw)
			key := strings.ToLower(rel)
			switch {
			case strings.ContainsRune(text, 0) || !utf8.ValidString(text):
				note = "binario o sin codificación UTF-8: no se copia"
			case seen[key]: // difieren solo en mayúsculas: no todos los discos las distinguen
				note = "su nombre choca con el de otro archivo: no se copia"
			default:
				seen[key] = true
				copies = append(copies, freeReviewCopy{rel: rel, text: text})
			}
		}
		if !utf8.ValidString(f) || strings.ContainsFunc(f, unicode.IsControl) {
			f = strconv.Quote(f)
		}
		if note != "" {
			note = " (" + note + ")"
		}
		index.WriteString("- " + f + note + "\n")
	}
	copies[0].text = index.String()
	return copies, nil
}

// ---------------------------------------------------------------- rutas del equipo

// freeLocalRoot es una carpeta o un archivo de este equipo cuya ruta absoluta
// no debe salir. to es su equivalente en la carpeta del gratuito, o "" si no lo
// tiene (entonces se oculta la ruta entera).
type freeLocalRoot struct{ path, to string }

// freeReviewRoots son las rutas que BF conoce de este equipo, de la más larga a
// la más corta (una puede contener a otra), también con sus enlaces resueltos.
// Las demás rutas personales no se tocan: las rechaza G4.
func freeReviewRoots(factoryRoot, repo string, p reviewers.PacketInfo, others ...string) []freeLocalRoot {
	known := []freeLocalRoot{
		{p.Doc, freeReviewDocFile},
		{filepath.Join(p.TaskDir, "review"), freeReviewPacketDir},
		{p.Worktree, freeReviewFilesDir},
		{repo, freeReviewFilesDir},
		{filepath.Join(factoryRoot, "4_Revisores", "reviewers"), freeReviewRulesDir},
		{p.TaskDir, ""},
		{p.Vault, ""},
		{factoryRoot, ""},
	}
	for _, o := range others {
		known = append(known, freeLocalRoot{o, ""})
	}
	var out []freeLocalRoot
	seen := map[string]bool{}
	for _, k := range known {
		if !filepath.IsAbs(k.path) {
			continue
		}
		variants := []string{filepath.Clean(k.path)}
		if real, err := filepath.EvalSymlinks(k.path); err == nil {
			variants = append(variants, real)
		}
		for _, v := range variants {
			for _, s := range []string{v, filepath.ToSlash(v)} {
				if filepath.Dir(v) != v && !seen[s] {
					seen[s] = true
					out = append(out, freeLocalRoot{s, k.to})
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b freeLocalRoot) int { return len(b.path) - len(a.path) })
	return out
}

// hideLocalPaths sustituye en text las rutas de roots.
func hideLocalPaths(text string, roots []freeLocalRoot) string {
	for _, root := range roots {
		text = hideLocalRoot(text, root)
	}
	return text
}

func hideLocalRoot(text string, root freeLocalRoot) string {
	// Una ruta de un solo nivel («/app») puede ser parte de otro texto
	// («/api/app», «/apple»): solo cuenta suelta.
	short := strings.Count(filepath.ToSlash(root.path), "/") < 2
	var b strings.Builder
	last := 0
	for from := 0; ; {
		i := strings.Index(text[from:], root.path)
		if i < 0 {
			break
		}
		i += from
		end := i + len(root.path)
		whole := localPathEnds(text[end:])
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		if short && (!whole || freeWordRune(before) || strings.ContainsRune("._-", before)) {
			from = i + 1
			continue
		}
		b.WriteString(text[last:i])
		if whole && root.to != "" {
			b.WriteString(root.to)
		} else {
			// Sin copia, o una carpeta vecina con el mismo comienzo
			// («…/app.blackfactory»): se oculta la ruta entera.
			if n := strings.IndexFunc(text[end:], endsLocalPath); n >= 0 {
				end += n
			} else {
				end = len(text)
			}
			b.WriteString(freeReviewHiddenPath)
		}
		last, from = end, end
	}
	b.WriteString(text[last:])
	return b.String()
}

// localPathEnds indica si el nombre de la carpeta termina justo antes de rest.
func localPathEnds(rest string) bool {
	r, n := utf8.DecodeRuneInString(rest)
	if r == '.' {
		r, _ = utf8.DecodeRuneInString(rest[n:])
	}
	return !freeWordRune(r) && r != '_' && r != '-'
}

func endsLocalPath(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("\"'`<>|()[]{},;:*", r)
}

// ---------------------------------------------------------------- privacidad

// freePrivacyError dice qué regla impidió enviar el material y en qué archivo,
// sin copiar el término ni el texto.
type freePrivacyError struct{ rule, file string }

func (e *freePrivacyError) Error() string {
	return "control de privacidad: " + e.rule + " (en " + e.file + ")"
}

// freePrivacy es lo que no puede aparecer en el material, normalizado con
// freePlainText.
type freePrivacy struct {
	current  string   // proyecto de la tarea en curso: no cuenta como otro
	projects []string // los demás proyectos de la bóveda
	terms    []string // terminos-privados.txt
}

// loadFreePrivacy lee los proyectos (una carpeta de projects/ cada uno) y los
// términos privados de la bóveda. Si algo no se puede leer, no hay control y
// no se envía nada.
func loadFreePrivacy(vault, project string) (freePrivacy, error) {
	p := freePrivacy{current: freePlainText(project)}
	raw, err := os.ReadFile(filepath.Join(vault, "wiki", freeTermsFile))
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	if err != nil || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return p, &freePrivacyError{"falta la lista de términos privados o no se puede leer", "wiki/" + freeTermsFile + " de la bóveda"}
	}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		if l = freePlainText(l); l != "" && !strings.HasPrefix(l, "#") {
			p.terms = append(p.terms, l)
		}
	}
	entries, err := os.ReadDir(filepath.Join(vault, "projects"))
	if err != nil {
		return p, &freePrivacyError{"no se puede leer la lista de proyectos", "projects/ de la bóveda"}
	}
	for _, e := range entries {
		// Lo que no es un archivo normal (también un enlace) cuenta como carpeta.
		if name := freePlainText(e.Name()); !e.Type().IsRegular() && name != "" && name != p.current {
			p.projects = append(p.projects, name)
		}
	}
	return p, nil
}

// freeReviewG4 rechaza una copia con posibles datos sensibles. Es el único
// control de bf banco, cuyos casos son inventados y públicos.
func freeReviewG4(c freeReviewCopy) error {
	if len(bfcore.ScanG4(c.rel, c.text)) > 0 {
		return &freePrivacyError{"posibles datos sensibles (G4)", c.rel}
	}
	return nil
}

func (p freePrivacy) check(c freeReviewCopy) error {
	if err := freeReviewG4(c); err != nil {
		return err
	}
	text := freePlainText(c.text)
	for _, name := range p.projects {
		t := text
		if containsWord(p.current, name) {
			// «app» dentro de «app-web», el proyecto en curso, no es el otro.
			t = strings.ReplaceAll(text, p.current, " ")
		}
		if containsWord(t, name) {
			return &freePrivacyError{"nombre de otro proyecto de la bóveda", c.rel}
		}
	}
	for _, term := range p.terms {
		if containsWord(text, term) {
			return &freePrivacyError{"término de " + freeTermsFile, c.rel}
		}
	}
	return nil
}

// freePlainText pasa a minúsculas y deja un solo espacio entre palabras: un
// término de varias palabras se reconoce aunque el texto lo parta en líneas.
func freePlainText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// containsWord indica si text contiene term como palabra completa: sin letras
// ni cifras pegadas. El guion bajo separa palabras («acme_id» contiene «acme»).
func containsWord(text, term string) bool {
	if term == "" {
		return false
	}
	first, size := utf8.DecodeRuneInString(term)
	last, _ := utf8.DecodeLastRuneInString(term)
	for from := 0; ; {
		i := strings.Index(text[from:], term)
		if i < 0 {
			return false
		}
		i += from
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[i+len(term):])
		if !(freeWordRune(first) && freeWordRune(before)) && !(freeWordRune(last) && freeWordRune(after)) {
			return true
		}
		from = i + size
	}
}

func freeWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}
