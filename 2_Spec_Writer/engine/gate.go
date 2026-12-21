package specwriter

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

// Issue es un incumplimiento del gate.
type Issue struct {
	Section string `json:"section,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	switch {
	case i.Line > 0:
		return fmt.Sprintf("línea %d: %s", i.Line, i.Message)
	case i.Section != "":
		return i.Section + ": " + i.Message
	}
	return i.Message
}

// Report es el resultado de Gate.
type Report struct {
	Path   string  `json:"path"`
	Type   string  `json:"type"`
	Status string  `json:"status"`
	OK     bool    `json:"ok"`
	Issues []Issue `json:"issues"`
}

var (
	reFence     = regexp.MustCompile("^(`{3,}|~{3,})")
	reTask      = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+\S`)
	reTaskCheck = regexp.MustCompile(`^\s*[-*]\s+\[[ xX]\]\s+\S.*?\s(—|--)\s+\S`)
	reReference = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?\**reference\**\s*:\s*\S`)
)

// Gate comprueba un documento FTD o spec. Con contentOnly, una spec se evalúa
// solo por contenido (lista para aprobar); sin él, además debe estar aprobada.
func Gate(path string, contentOnly bool) (Report, error) {
	return GateForRepo(path, contentOnly, "")
}

// GateForRepo exige además la firma de la spec si HEAD declara approver_keys.
// El gate de contenido, los FTD y los planes no requieren aprobación firmada.
func GateForRepo(path string, contentOnly bool, repo string) (Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	doc, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return Report{}, err
	}
	r := gateDocument(path, contentOnly, doc)
	if !r.OK || contentOnly || r.Type != TypeSpec {
		return r, nil
	}
	keys, err := ApproverKeys(repo)
	if err != nil {
		return Report{}, err
	}
	if len(keys) > 0 {
		ex := doc.Meta.Extra
		// gateDocument ya comprobó approval_hash contra este mismo cuerpo.
		msg := approvalMessage(doc.Meta.ID, strings.TrimSpace(ex["approval_hash"]))
		id, err := signingKeyID(keys, msg, ex["approval_sig"])
		if err == nil && id != ex["approval_key_id"] {
			err = fmt.Errorf("approval_key_id no coincide con la llave que firmó la spec")
		}
		if err != nil {
			r.OK = false
			r.Issues = append(r.Issues, Issue{Section: "approval_sig", Message: err.Error()})
		}
	}
	return r, nil
}

func gateDocument(path string, contentOnly bool, doc bfcore.Document) Report {
	r := Report{Path: path, Type: doc.Meta.Type, Status: doc.Meta.Status}
	add := func(sec, msg string) { r.Issues = append(r.Issues, Issue{Section: sec, Message: msg}) }

	for _, v := range bfcore.ValidateDocumentMeta(doc) {
		r.Issues = append(r.Issues, Issue{Line: v.Line, Message: v.Message})
	}
	for _, g := range bfcore.ScanG4(filepath.Base(path), doc.Raw) {
		r.Issues = append(r.Issues, Issue{Line: g.Line, Message: g.Message})
	}
	for _, l := range doc.Links {
		if l.Path == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.FromSlash(l.Path))); err != nil {
			r.Issues = append(r.Issues, Issue{Line: l.Line, Message: "enlace relativo roto: " + l.Target + " (brain verify fallaría)"})
		}
	}
	secs := parseSections(doc.Body)

	switch doc.Meta.Type {
	case TypeFTD:
		requireSections(secs, FTDSections, add)
		if doc.Meta.Status == StatusPromoted {
			add("status", "FTD promovido a spec ASDD ("+strings.Trim(doc.Meta.Extra["promoted_to"], `"`)+"): se construye desde la spec y su plan")
		} else if doc.Meta.Status != StatusInProgress && doc.Meta.Status != StatusDone {
			add("status", "valor no permitido (in-progress | done): "+doc.Meta.Status)
		}
		for _, h := range []string{"## Intent", "## Scope", "## Next"} {
			if s, ok := secs[h]; ok && !s.hasOwnContent() {
				add(h, "sin contenido propio")
			}
		}
		open, done, bad := s(secs, "## Checklist").tasks()
		if open+done == 0 {
			add("## Checklist", "sin tareas («- [ ] tarea — comprobación»)")
		}
		if dOpen, _, dBad := s(secs, "## Scope").tasks(); dOpen > 0 || dBad > 0 {
			add("## Scope", fmt.Sprintf("%d decisión(es) heredadas sin resolver («- [x] Decisión: … — resolución»)", dOpen+dBad))
		}
		if bad > 0 {
			add("## Checklist", fmt.Sprintf("%d tarea(s) sin «— comprobación que la demuestra»", bad))
		}
		if done > 0 && !s(secs, "## Evidence").hasOwnContent() {
			add("## Evidence", fmt.Sprintf("%d tarea(s) marcadas como hechas sin evidencia registrada", done))
		}
		if doc.Meta.Status == StatusDone && open > 0 {
			add("## Checklist", fmt.Sprintf("status done con %d tarea(s) sin completar", open))
		}
	case TypeSpec:
		requireSections(secs, SpecSections, add)
		for _, h := range SpecSections[:5] {
			if sec, ok := secs[h]; ok && !sec.hasOwnContent() {
				add(h, "sin contenido propio")
			}
		}
		if sec, ok := secs["## Expected result"]; ok && !sec.hasReference() {
			add("## Expected result", "falta la línea «Reference: …» con la referencia aprobada por el humano")
		}
		open, resolved, bad := s(secs, "## Open decisions").tasks()
		if n := s(secs, "## Open decisions").unresolvedDependencies(); n > 0 {
			bad += n
			resolved -= n
		}
		if open > 0 {
			add("## Open decisions", fmt.Sprintf("%d decisión(es) sin resolver", open))
		}
		if bad > 0 {
			add("## Open decisions", fmt.Sprintf("%d decisión(es) sin «— resolución»", bad))
		}
		if seeded, err := strconv.Atoi(strings.TrimSpace(doc.Meta.Extra["decisions_seeded"])); err != nil {
			add("decisions_seeded", "falta o no es un número (lo escribe spec new)")
		} else if resolved < seeded {
			add("## Open decisions", fmt.Sprintf("el WorkItem dejó %d decisión(es) y solo hay %d resuelta(s): no se pueden borrar", seeded, resolved))
		}
		switch doc.Meta.Status {
		case StatusDraft, StatusApproved:
		default:
			add("status", "valor no permitido (draft | approved): "+doc.Meta.Status)
		}
		if !contentOnly {
			ex := doc.Meta.Extra
			if doc.Meta.Status != StatusApproved || strings.TrimSpace(ex["approved_by"]) == "" || strings.TrimSpace(ex["approved_at"]) == "" {
				add("status", "la spec no está aprobada por una persona (spec approve)")
			} else if strings.TrimSpace(ex["approval_hash"]) != BodyHash(doc.Body) {
				add("status", "el contenido cambió después de la aprobación (o approval_hash no coincide): vuelve a aprobar con spec approve")
			}
		}
	case TypePlan:
		requireSections(secs, PlanSections, add)
		if doc.Meta.Status != StatusInProgress && doc.Meta.Status != StatusDone {
			add("status", "valor no permitido (in-progress | done): "+doc.Meta.Status)
		}
		if strings.TrimSpace(doc.Meta.Extra["spec"]) == "" {
			add("spec", "falta el id de la spec aprobada de la que sale el plan")
		}
		if sec, ok := secs["## Approach"]; ok && !sec.hasOwnContent() {
			add("## Approach", "sin contenido propio")
		}
		open, done, bad := s(secs, "## Tasks").tasks()
		if open+done == 0 {
			add("## Tasks", "sin tareas («- [ ] tarea — comprobación»)")
		}
		if bad > 0 {
			add("## Tasks", fmt.Sprintf("%d tarea(s) sin «— comprobación que la demuestra»", bad))
		}
		if done > 0 && !s(secs, "## Evidence").hasOwnContent() {
			add("## Evidence", fmt.Sprintf("%d tarea(s) marcadas como hechas sin evidencia registrada", done))
		}
		if doc.Meta.Status == StatusDone && open > 0 {
			add("## Tasks", fmt.Sprintf("status done con %d tarea(s) sin completar", open))
		}
	default:
		add("type", fmt.Sprintf("type=%q; se esperaba %s, %s o %s", doc.Meta.Type, TypeFTD, TypeSpec, TypePlan))
	}
	r.OK = len(r.Issues) == 0
	return r
}

// Signer devuelve la firma ECDSA P-256 del mensaje (SHA-256, DER en base64).
type Signer func(msg []byte) (string, error)

// ApproverKeys lee las llaves de HEAD. Sin repositorio se conserva la aprobación clásica.
func ApproverKeys(repo string) ([]string, error) {
	if repo == "" {
		return nil, nil
	}
	cfg, err := bfcore.LoadProjectConfigFromGit(repo, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("llaves de aprobación de .blackfactory.json en HEAD: %w", err)
	}
	return cfg.ApproverKeys, nil
}

// El orden y los nombres de estos campos forman parte del mensaje de bf-llave.
func approvalMessage(id, hash string) []byte {
	msg, _ := json.Marshal(struct {
		Formato string `json:"formato"`
		ID      string `json:"id"`
		Hash    string `json:"approval_hash"`
	}{"bf-spec-approval-v1", id, hash})
	return msg
}

func signingKeyID(keys []string, msg []byte, signature string) (string, error) {
	if signature == "" {
		return "", fmt.Errorf("falta approval_sig (el repositorio declara approver_keys)")
	}
	// DecodeString tolera saltos de línea que no se conservan en el frontmatter.
	if strings.ContainsAny(signature, "\r\n") {
		return "", fmt.Errorf("approval_sig debe estar en una sola línea")
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return "", fmt.Errorf("firma ilegible: %w", err)
	}
	hash := sha256.Sum256(msg)
	for _, key := range keys {
		pub, err := bfcore.ParseApproverKey(key)
		if err != nil {
			return "", err
		}
		if ecdsa.VerifyASN1(pub, hash[:], sig) {
			return bfcore.ApproverKeyID(key), nil
		}
	}
	return "", fmt.Errorf("la firma de la spec no es válida con ninguna llave de approver_keys")
}

// Approve registra la aprobación humana de una spec que supera el gate de contenido.
func Approve(path, by string, now time.Time) error {
	return ApproveSigned(path, by, now, "", nil)
}

// ApproveSigned verifica la firma antes de guardar la aprobación si HEAD
// declara approver_keys. Sin llaves no se invoca al firmante.
func ApproveSigned(path, by string, now time.Time, repo string, sign Signer) error {
	return ApproveWithConfirmation(path, by, repo, func() time.Time { return now }, sign, nil)
}

// ApproveWithConfirmation usa una sola lectura de HEAD para elegir la confirmación
// y verificar la firma. Sin llaves, confirm permite a la CLI pedir la aprobación escrita.
func ApproveWithConfirmation(path, by, repo string, clock func() time.Time, sign Signer, confirm func() error) error {
	if strings.TrimSpace(by) == "" {
		return fmt.Errorf("--by es obligatorio (nombre de la persona que aprueba)")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	doc, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return err
	}
	r := gateDocument(path, true, doc)
	if r.Type != TypeSpec {
		return fmt.Errorf("solo se aprueban specs ASDD (type=%s)", r.Type)
	}
	if !r.OK {
		return fmt.Errorf("la spec no supera el gate de contenido: %s", r.Issues[0])
	}
	keys, err := ApproverKeys(repo)
	if err != nil {
		return err
	}
	if len(keys) == 0 && confirm != nil {
		if err := confirm(); err != nil {
			return err
		}
	}
	now := clock()
	hash := BodyHash(doc.Body)
	fields := []string{"status", "approved_by", "approved_at", "approval_hash", "updated_at"}
	values := map[string]string{
		"status":        StatusApproved,
		"approval_hash": intake.Quote(hash),
		"approved_by":   intake.Quote(by),
		"approved_at":   intake.Quote(now.Format(time.RFC3339)),
		"updated_at":    intake.Quote(now.Format("2006-01-02")),
	}
	if len(keys) > 0 {
		if sign == nil {
			return fmt.Errorf("el repositorio declara approver_keys y falta el firmante")
		}
		msg := approvalMessage(doc.Meta.ID, hash)
		sig, err := sign(bytes.Clone(msg))
		if err != nil {
			return fmt.Errorf("firma de la spec: %w", err)
		}
		sig = strings.TrimSpace(sig)
		id, err := signingKeyID(keys, msg, sig)
		if err != nil {
			return err
		}
		fields = append(fields, "approval_sig", "approval_key_id")
		values["approval_sig"] = intake.Quote(sig)
		values["approval_key_id"] = intake.Quote(id)
	}
	if len(keys) > 0 || confirm != nil {
		// No sobrescribir cambios hechos mientras se esperaba la confirmación.
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, raw) {
			return fmt.Errorf("la spec cambió durante la aprobación: vuelve a aprobarla")
		}
	}
	out, err := intake.SetFrontmatter(string(raw), fields, values)
	if err != nil {
		return err
	}
	return intake.WriteAtomic(path, out)
}

// fenceOpener devuelve el delimitador si la línea abre un bloque fenced según
// CommonMark: tres o más ` o ~; en un fence de backticks, la info string no
// puede contener backticks (```json``` en una línea es código inline).
func fenceOpener(t string) string {
	m := reFence.FindString(t)
	if m == "" || (m[0] == '`' && strings.Contains(t[len(m):], "`")) {
		return ""
	}
	return m
}

// BodyHash es el hash SHA-256 del cuerpo (sin frontmatter) con finales de
// línea normalizados: liga una aprobación al contenido aprobado.
func BodyHash(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.Join(lines, "\n"))))
	return hex.EncodeToString(sum[:])
}

// section guarda las líneas de una sección y si cada una está en un bloque fenced.
type section struct {
	lines  []string
	fenced []bool
}

func s(m map[string]section, h string) section { return m[h] }

func requireSections(secs map[string]section, want []string, add func(string, string)) {
	for _, h := range want {
		if _, ok := secs[h]; !ok {
			add(h, "falta la sección")
		}
	}
}

// parseSections divide el cuerpo por encabezados «## » (los de bloques fenced no cuentan).
func parseSections(body string) map[string]section {
	out := map[string]section{}
	cur := ""
	open := ""
	inComment := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		// Los comentarios HTML (también multilínea) fuera de fences se descartan
		// antes que nada: un «## » o un fence dentro de un comentario no cuentan
		// (mismas reglas que ListTasks).
		if open == "" {
			if inComment {
				inComment = !strings.Contains(t, "-->")
				continue
			}
			if strings.HasPrefix(t, "<!--") {
				inComment = !strings.Contains(t, "-->")
				continue
			}
		}
		m := reFence.FindString(t)
		isFenced := open != ""
		if open == "" && fenceOpener(t) != "" {
			open, isFenced = fenceOpener(t), true
		} else if open != "" && m != "" && m[0] == open[0] && len(m) >= len(open) && strings.TrimSpace(t[len(m):]) == "" {
			open = ""
		}
		if !isFenced && strings.HasPrefix(t, "## ") {
			cur = t
			// Un encabezado repetido acumula: reiniciar ocultaría al gate las
			// tareas de la primera copia (ListTasks las ve todas).
			if _, ok := out[cur]; !ok {
				out[cur] = section{}
			}
			continue
		}
		if cur == "" {
			continue
		}
		sec := out[cur]
		sec.lines = append(sec.lines, l)
		sec.fenced = append(sec.fenced, isFenced)
		out[cur] = sec
	}
	return out
}

// hasOwnContent: alguna línea no vacía fuera de bloques fenced y distinta del
// rótulo «Petición original (…):» que genera New.
func (sec section) hasOwnContent() bool {
	for i, l := range sec.lines {
		t := strings.TrimSpace(l)
		if t == "" || sec.fenced[i] || strings.HasPrefix(t, "Petición original (") {
			continue
		}
		return true
	}
	return false
}

func (sec section) hasReference() bool {
	for i, l := range sec.lines {
		if !sec.fenced[i] && reReference.MatchString(l) {
			return true
		}
	}
	return false
}

// tasks cuenta tareas abiertas («- [ ]») y hechas («- [x]») fuera de fences,
// y las que no siguen el formato «- [ ] texto — comprobación/resolución».
func (sec section) tasks() (open, done, malformed int) {
	for i, l := range sec.lines {
		if sec.fenced[i] {
			continue
		}
		if m := reTask.FindStringSubmatch(l); m != nil {
			if m[1] == " " {
				open++
			} else {
				done++
			}
			if !reTaskCheck.MatchString(l) {
				malformed++
			}
		}
	}
	return open, done, malformed
}

var reDependency = regexp.MustCompile(`(?i)(—|–|--)\s*condiciona\s*:`)
var reResolution = regexp.MustCompile(`\s(—|--)\s+\S`)

// unresolvedDependencies cuenta decisiones marcadas [x] cuyo único «— …» es
// la dependencia («— condiciona: …»): falta la resolución.
func (sec section) unresolvedDependencies() int {
	n := 0
	for i, l := range sec.lines {
		if sec.fenced[i] {
			continue
		}
		if m := reTask.FindStringSubmatch(l); m == nil || m[1] == " " {
			continue
		}
		loc := reDependency.FindStringIndex(l)
		if loc == nil {
			continue
		}
		if !reResolution.MatchString(l[loc[1]:]) {
			n++
		}
	}
	return n
}

// Task es una línea de tarea («- [ ] texto — comprobación») de un documento.
type Task struct {
	Line  int    `json:"line"` // índice (0-based) de la línea en el archivo completo
	Done  bool   `json:"done"`
	Text  string `json:"text"`
	Check string `json:"check"`
}

var reTaskParts = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+(\S.*?)\s+(?:—|--)\s+(\S.*?)\s*$`)

// ListTasks devuelve las tareas bien formadas de la sección `heading` (p. ej.
// «## Checklist» o «## Tasks»), ignorando bloques fenced y comentarios.
func ListTasks(content, heading string) []Task {
	lines := strings.Split(content, "\n")
	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
				start = i + 1
				break
			}
		}
	}
	var out []Task
	in, open, inComment := false, "", false
	for i := start; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		// Comentarios HTML fuera de fences: mismas reglas que parseSections, para
		// que el Builder no vea tareas que el gate no cuenta.
		if open == "" {
			if inComment {
				inComment = !strings.Contains(t, "-->")
				continue
			}
			if strings.HasPrefix(t, "<!--") {
				inComment = !strings.Contains(t, "-->")
				continue
			}
		}
		if open == "" {
			if m := fenceOpener(t); m != "" {
				open = m
				continue
			}
		} else {
			if m := reFence.FindString(t); m != "" && m[0] == open[0] && len(m) >= len(open) && strings.TrimSpace(t[len(m):]) == "" {
				open = ""
			}
			continue
		}
		if strings.HasPrefix(t, "## ") {
			in = t == heading
			continue
		}
		if !in {
			continue
		}
		if m := reTaskParts.FindStringSubmatch(lines[i]); m != nil {
			out = append(out, Task{Line: i, Done: m[1] != " ", Text: m[2], Check: m[3]})
		}
	}
	return out
}
