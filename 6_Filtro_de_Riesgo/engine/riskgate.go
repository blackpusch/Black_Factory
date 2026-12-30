// Package riskgate implementa el equipo 6_Filtro_de_Riesgo de Black Factory:
// la compuerta final entre la vía rápida y la revisión humana (HITL).
//
// Las reglas deterministas solo pueden exigir HITL; la evaluación asistida
// del agente (Forced) solo puede subir a HITL, nunca bajarlo. Una ruta HITL
// necesita la aprobación de una persona, ligada al estado exacto del código.
package riskgate

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	approver "blackfactory/approver"
	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
	ring "gengiswap/ring"
)

// Rutas.
const (
	RouteFast = "FAST_TRACK" // integración directa permitida
	RouteHITL = "HITL"       // PR + aprobación de una persona
)

// Límites de la vía rápida: el tamaño del cambio lo mide el diff final, no
// el carril del triaje (FTD o ASDD).
const (
	MaxFastDiffBytes  = 100 * 1024
	MaxFastFiles      = 20
	MaxFastDiffBytesA = 200 * 1024
	MaxFastFilesA     = 40
)

// Motivos de revisión humana por las pantallas maestras de IRIS.
const (
	reasonIrisNoMaster       = "IRIS: no hay pantalla maestra aprobada; una persona debe mirar la captura"
	reasonIrisMastersChanged = "IRIS: la tarea cambia la carpeta iris_maestras; una persona debe aprobar la referencia"
)

// reDB detecta archivos de base de datos o esquemas (G3).
var reDB = regexp.MustCompile(`(?i)(\.(sql|sqlite3?|db|mdb|accdb|ddl)$|(^|/)(migrations?|schemas?|seeds?|db|database|prisma|alembic)(/|\.|$))`)

// Result es la decisión de la compuerta (gate/gate.json).
type Result struct {
	Route      string   `json:"route"`
	Reasons    []string `json:"reasons"` // motivos de HITL (vacío en vía rápida)
	SoftNotes  []string `json:"soft_notes,omitempty"`
	Forced     []string `json:"forced,omitempty"`
	Tier       int      `json:"tier"`
	Level      string   `json:"level"` // nivel máximo por ruta del paquete verificado
	DocType    string   `json:"doc_type"`
	Doc        string   `json:"doc"`
	Branch     string   `json:"branch"`
	Base       string   `json:"base"`
	Head       string   `json:"head"`
	Dirty      string   `json:"dirty"`
	Cycle      int      `json:"cycle"`
	OutOfScope []string `json:"out_of_scope,omitempty"`
	Notes      int      `json:"notes"` // notas P2/P3 del panel (informativas)
	CheckedAt  string   `json:"checked_at"`
}

// Approval es la aprobación humana de una ruta HITL (gate/approval.json).
type Approval struct {
	By         string `json:"by"`
	ApprovedAt string `json:"approved_at"`
	Head       string `json:"head"`
	Dirty      string `json:"dirty"`
	Cycle      int    `json:"cycle"`
	Reasons    string `json:"reasons_hash"` // huella de los motivos que vio la persona
	// Firma de la llave de la Mac (bf-llave, Touch ID) sobre ApprovalMessage;
	// obligatoria si el .blackfactory.json del commit base declara approver_keys.
	Signature string `json:"signature,omitempty"`
	KeyID     string `json:"key_id,omitempty"`
}

// ApprovalFormat identifica el mensaje firmado de una aprobación.
const ApprovalFormat = "bf-gate-approval-v1"

// ApprovalMessage es lo que firma la llave: quién aprueba, cuándo y el estado
// exacto que vio (rama, base, commit, árbol, ciclo y motivos).
func ApprovalMessage(a Approval, r Result) []byte {
	js, _ := json.Marshal(struct {
		Formato    string `json:"formato"`
		By         string `json:"by"`
		ApprovedAt string `json:"approved_at"`
		Branch     string `json:"branch"`
		Base       string `json:"base"`
		Head       string `json:"head"`
		Dirty      string `json:"dirty"`
		Cycle      int    `json:"cycle"`
		Reasons    string `json:"reasons_hash"`
	}{ApprovalFormat, a.By, a.ApprovedAt, r.Branch, r.Base, a.Head, a.Dirty, a.Cycle, a.Reasons})
	return js
}

// Signer firma un mensaje de aprobación y devuelve la firma ECDSA DER en base64.
type Signer func(msg []byte) (string, error)

// ApproverKeys devuelve las claves que deben firmar las aprobaciones de la
// tarea: approver_keys del .blackfactory.json de su commit base. Un error
// impide aprobar e integrar (fallo cerrado).
func ApproverKeys(taskDir string, r Result) ([]string, error) {
	var man builder.Manifest
	if err := readJSON(filepath.Join(taskDir, "build.json"), &man); err != nil {
		return nil, fmt.Errorf("build.json ilegible: %w", err)
	}
	cfg, err := bfcore.LoadProjectConfigFromGit(man.Worktree, r.Base)
	if err != nil {
		return nil, fmt.Errorf("llaves de aprobación: .blackfactory.json de %s: %w", r.Base, err)
	}
	return cfg.ApproverKeys, nil
}

// verifySignature comprueba que la aprobación está firmada por una de keys.
func verifySignature(a Approval, r Result, keys []string) error {
	if a.Signature == "" {
		return errors.New("la aprobación no está firmada con la llave de la Mac (el repositorio declara approver_keys)")
	}
	sig, err := base64.StdEncoding.DecodeString(a.Signature)
	if err != nil {
		return fmt.Errorf("firma ilegible: %w", err)
	}
	h := sha256.Sum256(ApprovalMessage(a, r))
	for _, k := range keys {
		if bfcore.ApproverKeyID(k) != a.KeyID {
			continue
		}
		pub, err := bfcore.ParseApproverKey(k)
		if err != nil {
			return err
		}
		if ecdsa.VerifyASN1(pub, h[:], sig) {
			return nil
		}
		return errors.New("la firma de la aprobación no es válida para el estado actual")
	}
	return fmt.Errorf("la llave %q no está en approver_keys del commit base", a.KeyID)
}

// reasonsHash resume la ruta y los motivos: si cambian, la aprobación no vale.
func reasonsHash(r Result) string {
	js, _ := json.Marshal(struct {
		Route   string
		Reasons []string
	}{r.Route, r.Reasons})
	h := sha256.Sum256(js)
	return hex.EncodeToString(h[:])
}

// unboundedCover indica si un patrón de covers_paths abarca todo el repo
// (todos sus segmentos son comodines: «*», «**», «**/*», «*/**»…).
func unboundedCover(c string) bool {
	n := bfcore.NormalizeCoverPath(c)
	if n == "" {
		return false
	}
	for _, seg := range strings.Split(n, "/") {
		if strings.Trim(seg, "*") != "" {
			return false
		}
	}
	return true
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func writeJSON(path string, v any) error { return approver.WriteJSONAtomic(path, v) }

func appendUnique(s []string, x string) []string {
	for _, v := range s {
		if v == x {
			return s
		}
	}
	return append(s, x)
}

// Evaluate calcula la ruta sin escribir nada. Exige que 5_Cycle_Approver haya
// aprobado (approver.Verify) el estado actual del worktree.
func Evaluate(taskDir string, forced []string) (Result, error) {
	d, err := approver.Verify(taskDir)
	if err != nil {
		return Result{}, fmt.Errorf("5_Cycle_Approver: %w", err)
	}
	if d.Verdict != approver.VerdictApprove {
		return Result{}, fmt.Errorf("5_Cycle_Approver no aprobó la tarea (veredicto %s)", d.Verdict)
	}
	var p reviewers.PacketInfo
	if err := readJSON(filepath.Join(taskDir, "review", "packet.json"), &p); err != nil {
		return Result{}, fmt.Errorf("paquete de revisión ilegible: %w", err)
	}
	if p.Head != d.Head || p.DirtyHash != d.Dirty {
		return Result{}, fmt.Errorf("el paquete de revisión no corresponde a la decisión de 5_Cycle_Approver")
	}
	// No se fía de packet.json: lo recalcula desde git y la bóveda actual.
	c, err := reviewers.Compute(taskDir, p.Vault, time.Time{})
	if err != nil {
		return Result{}, fmt.Errorf("no se pudo recalcular el paquete: %w", err)
	}
	if !samePacket(p, c) {
		return Result{}, fmt.Errorf("review/packet.json no coincide con el estado real (cambió el código, la bóveda o el archivo): repite review packet, el panel y cycle decide")
	}
	p = c
	// Lo que miraron los revisores: las láminas y las maestras de review/ deben
	// ser las del paquete recalculado.
	if err := reviewers.VerifyIrisReviewFiles(taskDir, p); err != nil {
		return Result{}, fmt.Errorf("%w: repite review packet, el panel y cycle decide", err)
	}
	// BCSX-R02: Nivel D no integrable
	if p.Level == reviewers.LevelD {
		return Result{}, fmt.Errorf("nivel D: %s solo cambia con un commit manual del autor; esta tarea no puede integrarse", strings.Join(p.LevelFiles[reviewers.LevelD], ", "))
	}
	var man builder.Manifest
	if err := readJSON(filepath.Join(taskDir, "build.json"), &man); err != nil {
		return Result{}, fmt.Errorf("build.json ilegible: %w", err)
	}
	r := Result{Tier: p.Tier, Level: p.Level, DocType: man.DocType, Doc: man.Doc, Branch: man.Branch,
		Base: d.Base, Head: d.Head, Dirty: d.Dirty, Cycle: d.Cycle, Notes: len(d.Notes)}

	covers, cerr := docCovers(man.Doc)
	var widened []string
	current := covers
	if cerr == nil && len(man.CoversPaths) > 0 {
		// El alcance que cuenta es el registrado al crear la tarea.
		widened = coversWidened(man.CoversPaths, covers)
		covers = man.CoversPaths
	}
	r.Reasons, r.OutOfScope, r.SoftNotes = rulesWithSidecars(p, covers, cerr, man.Sidecars)
	if len(widened) > 0 {
		r.Reasons = appendUnique(r.Reasons, "covers_paths ampliado tras build task: "+strings.Join(widened, ", "))
	}
	// Si el documento redujo su alcance después, lo que quedó fuera también cuenta.
	if cerr == nil && len(man.CoversPaths) > 0 && len(current) > 0 {
		var outNow []string
		for _, f := range p.ChangedFiles {
			if !inCoverWithSidecars(f, current, man.Sidecars) && !containsStr(r.OutOfScope, f) {
				outNow = append(outNow, f)
			}
		}
		if len(outNow) > 0 {
			r.OutOfScope = append(r.OutOfScope, outNow...)
			r.Reasons = appendUnique(r.Reasons, "archivos fuera del alcance actual del documento (covers_paths reducido tras build task): "+strings.Join(outNow, ", "))
		}
	}
	// BCSX-R29: Revisor gratuito solo con permiso y firma humana
	// Un revisor gratuito no libera nada por sí solo, sea cual sea el nivel.
	free, err := freeReviewers(taskDir, p)
	if err != nil {
		return Result{}, err
	}
	if len(free) > 0 {
		r.Reasons = appendUnique(r.Reasons, "revisor gratuito: "+strings.Join(free, ", "))
	}
	for _, f := range forced {
		if f = strings.TrimSpace(f); f != "" {
			r.Forced = appendUnique(r.Forced, f)
			r.Reasons = appendUnique(r.Reasons, "evaluación asistida: "+f)
		}
	}
	r.Route = RouteFast
	if len(r.Reasons) > 0 {
		r.Route = RouteHITL
	}
	return r, nil
}

// freeReviewers devuelve los roles obligatorios cuyo informe vigente es de un
// revisor gratuito. Un informe sin procedencia es de un revisor normal. Si un
// informe obligatorio no se puede leer o es de otro paquete, falla (cerrado).
func freeReviewers(taskDir string, p reviewers.PacketInfo) ([]string, error) {
	var free []string
	for _, role := range p.Required {
		var rep reviewers.Report
		if err := readJSON(filepath.Join(taskDir, "review", role+".json"), &rep); err != nil {
			return nil, fmt.Errorf("informe %s ilegible: %w", role, err)
		}
		if rep.PacketHead != p.Head || rep.PacketDirty != p.DirtyHash {
			return nil, fmt.Errorf("el informe %s no es del paquete vigente: repite el panel y cycle decide", role)
		}
		if rep.Free {
			free = append(free, role)
		}
	}
	return free, nil
}

// rules aplica las reglas deterministas: devuelve los motivos de HITL y los
// archivos fuera del alcance del documento.
func rules(p reviewers.PacketInfo, covers []string, coversErr error) (reasons, outOfScope []string) {
	reasons, outOfScope, _ = rulesWithSidecars(p, covers, coversErr, nil)
	return reasons, outOfScope
}

// BCSX-R11: Tamaño y alcance del cambio

// rulesWithSidecars son las reglas de contenido (contentRules) seguidas de las
// reglas de alcance (covers_paths y archivos fuera de alcance), en ese orden.
func rulesWithSidecars(p reviewers.PacketInfo, covers []string, coversErr error, sidecars []string) (reasons, outOfScope, notes []string) {
	reasons, notes = contentRulesWithNotes(p)
	add := func(s string) { reasons = appendUnique(reasons, s) }
	if coversErr != nil {
		add("alcance no comprobable: " + coversErr.Error())
	} else {
		unbounded := len(covers) == 0
		for _, c := range covers {
			if unboundedCover(c) {
				unbounded = true
			}
		}
		if unbounded {
			add("el documento no declara un alcance acotado (covers_paths)")
		} else {
			for _, f := range p.ChangedFiles {
				if !inCoverWithSidecars(f, covers, sidecars) {
					outOfScope = append(outOfScope, f)
				}
			}
			if len(outOfScope) > 0 {
				add("archivos fuera del alcance del documento: " + strings.Join(outOfScope, ", "))
			}
		}
	}
	return reasons, outOfScope, notes
}

// contentRules devuelve los motivos de HITL que dependen solo del contenido
// del cambio: nivel C, nivel de riesgo 2 sin motivos blandos, zonas de riesgo,
// G4, G3, maestras de IRIS y tamaño según el nivel. No mira el alcance (covers_paths).
func contentRules(p reviewers.PacketInfo) (reasons []string) {
	reasons, _ = contentRulesWithNotes(p)
	return reasons
}

// contentRulesWithNotes separa los motivos de HITL de las notas para la
// evaluación de la tarea y la repetición del histórico.
func contentRulesWithNotes(p reviewers.PacketInfo) (reasons, notes []string) {
	add := func(s string) { reasons = appendUnique(reasons, s) }
	// BCSX-R03: Nivel C con HITL fijo y seguridad obligatoria
	if p.Level == reviewers.LevelC {
		add("nivel C (HITL fijo): " + strings.Join(p.LevelFiles[reviewers.LevelC], ", "))
		// BCSX-R06: Avisos de pruebas como notas en nivel C

		// SoftReasons es un subconjunto de TierReasons. Recorremos la lista
		// completa para conservar el orden al incluir los avisos de pruebas.
		for _, reason := range p.TierReasons {
			if strings.HasSuffix(reason, " [prueba]") || containsStr(p.SoftReasons, reason) {
				notes = appendUnique(notes, reason)
			}
		}
	} else {
		// BCSX-R05: Motivos blandos en A y B
		notes = append([]string(nil), p.SoftReasons...)
	}
	if p.Tier >= 2 {
		var hard []string
		for _, reason := range p.TierReasons {
			if !containsStr(notes, reason) {
				hard = append(hard, reason)
			}
		}
		if len(hard) > 0 {
			add("nivel de riesgo 2: " + strings.Join(hard, "; "))
		}
	}
	// BCSX-R09: Zonas de riesgo de 0_Brain
	if len(p.RiskZones) > 0 {
		add("zonas de riesgo de 0_Brain: " + strings.Join(p.RiskZones, ", "))
	}
	// BCSX-R17: Guardia del núcleo
	if len(p.BCSXGuard) > 0 {
		add("regla BCSX cambiada sin tocar el núcleo (BCSX/reglas.json): " + strings.Join(p.BCSXGuard, ", "))
	}
	for _, hit := range p.G4Hits {
		if !hit.InTest || containsStr(p.LevelFiles[reviewers.LevelC], hit.File) {
			add("posibles datos sensibles en el diff (G4)")
			break
		}
	}
	// BCSX-R19: Escáneres de BASTION en el diff
	var graves []string
	for _, f := range p.Bastion {
		label := fmt.Sprintf("%s %s en %s", f.Tool, f.Rule, f.File)
		if f.Line > 0 {
			label += fmt.Sprintf(":%d", f.Line)
		}
		if f.Grave {
			graves = appendUnique(graves, label)
		} else if f.Preexisting {
			notes = appendUnique(notes, "BASTION (preexistente, "+strings.ToLower(f.Severity)+"): "+label)
		} else {
			notes = appendUnique(notes, "BASTION ("+strings.ToLower(f.Severity)+"): "+label)
		}
	}
	if len(graves) > 0 {
		add("BASTION, hallazgos graves de seguridad: " + strings.Join(graves, "; "))
	}
	// BCSX-R28: Los revisores de interfaz ven la captura
	// IRIS: con pantallas exigidas y sin maestra en la base, o si la tarea toca
	// las maestras, decide una persona.
	if p.IrisCommit != "" && len(p.IrisMasters) == 0 {
		add(reasonIrisNoMaster)
	}
	for _, f := range p.ChangedFiles {
		if f == reviewers.IrisMastersDir || strings.HasPrefix(f, reviewers.IrisMastersDir+"/") {
			add(reasonIrisMastersChanged)
			break
		}
	}
	// BCSX-R10: G3 en bases de datos y esquemas
	var db []string
	for _, f := range p.ChangedFiles {
		if reDB.MatchString(f) {
			db = append(db, f)
		}
	}
	if len(db) > 0 {
		add("base de datos o esquema (G3): " + strings.Join(db, ", "))
	}
	maxFiles, maxBytes := MaxFastFiles, MaxFastDiffBytes
	// BCSX-R04: Límites de la vía rápida en nivel A
	if p.Level == reviewers.LevelA {
		maxFiles, maxBytes = MaxFastFilesA, MaxFastDiffBytesA
	}
	if n := len(p.ChangedFiles); n > maxFiles {
		add(fmt.Sprintf("cambio extenso (%d archivos; máximo de la vía rápida %d)", n, maxFiles))
	}
	if p.DiffTruncated || p.DiffBytes > maxBytes {
		add(fmt.Sprintf("diff grande (%d bytes; máximo de la vía rápida %d)", p.DiffBytes, maxBytes))
	}
	return reasons, notes
}

func inCoverWithSidecars(f string, covers, sidecars []string) bool {
	for _, c := range covers {
		if bfcore.MatchCoverPath(c, f) {
			return true
		}
	}
	if reviewers.IsHarnessPath(f) || reDB.MatchString(f) {
		return false
	}
	for _, raw := range sidecars {
		suf := ring.NormalizeSidecarSuffix(raw)
		if suf == "" || !strings.HasSuffix(f, suf) {
			continue
		}
		base := strings.TrimSuffix(f, suf)
		if base == "" || strings.HasSuffix(base, "/") {
			continue
		}
		for _, c := range covers {
			if bfcore.MatchCoverPath(c, base) {
				return true
			}
		}
	}
	return false
}

func samePacket(a, b reviewers.PacketInfo) bool {
	key := func(p reviewers.PacketInfo) string {
		mat := p.Maturity
		if mat == "" {
			mat = "prod"
		}
		js, _ := json.Marshal([]any{p.Base, p.Head, p.DirtyHash, mat, p.Tier, p.TierReasons, p.UI, p.Required,
			p.Level, p.LevelFiles, p.SoftReasons, p.BCSXGuard, p.BastionScanned, p.Bastion, p.Iris, p.IrisMasters,
			p.ChangedFiles, p.RiskZones, p.G4Warnings, p.G4Hits, p.Signals, p.SignalsCapped, p.DiffBytes, p.DiffTruncated})
		return string(js)
	}
	return key(a) == key(b)
}

func containsStr(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

// coversWidened devuelve los patrones del documento que no estaban al crear la tarea.
func coversWidened(initial, now []string) []string {
	had := map[string]bool{}
	for _, c := range initial {
		had[bfcore.NormalizeCoverPath(c)] = true
	}
	var out []string
	for _, c := range now {
		if !had[bfcore.NormalizeCoverPath(c)] {
			out = append(out, c)
		}
	}
	return out
}

func docCovers(doc string) ([]string, error) {
	if strings.TrimSpace(doc) == "" {
		return nil, errors.New("build.json no indica el documento")
	}
	raw, err := os.ReadFile(doc)
	if err != nil {
		return nil, fmt.Errorf("no se puede leer el documento: %w", err)
	}
	d, err := bfcore.ParseDocument(filepath.Base(doc), string(raw))
	if err != nil {
		return nil, err
	}
	return d.Meta.CoversPaths, nil
}

// Check evalúa la ruta y la registra en gate/gate.json y gate/gate.md. Los
// motivos forzados de una comprobación anterior sobre el mismo código se
// conservan: la evaluación asistida no se puede retirar repitiendo check.
// Un cambio de ruta o de motivos invalida una aprobación anterior.
func Check(taskDir string, forced []string, now time.Time) (Result, error) {
	var prev Result
	err := readJSON(filepath.Join(taskDir, "gate", "gate.json"), &prev)
	switch {
	case err == nil:
		forced = append(append([]string{}, prev.Forced...), forced...)
	case !errors.Is(err, os.ErrNotExist):
		return Result{}, fmt.Errorf("gate.json ilegible: no se puede conservar la evaluación asistida previa: %w", err)
	}
	r, err := Evaluate(taskDir, forced)
	if err != nil {
		return r, err
	}
	r.CheckedAt = now.Format(time.RFC3339)
	dir := filepath.Join(taskDir, "gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return r, err
	}
	md := render(r)
	if r.Route == RouteHITL {
		if b := HumanBrief(taskDir); !b.Empty() {
			// Bloque sangrado: el texto de los revisores no puede cerrar una valla.
			md += "\n    " + strings.ReplaceAll(strings.TrimRight(b.Render(), "\n"), "\n", "\n    ") + "\n"
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "gate.md"), []byte(md), 0o644); err != nil {
		return r, err
	}
	return r, writeJSON(filepath.Join(dir, "gate.json"), r)
}

// HumanBrief une los bloques «Para la persona» de los informes del panel
// vigente. Es solo información para el HITL: si algo no se puede leer,
// devuelve un resumen vacío y nunca cambia la ruta ni la aprobación.
func HumanBrief(taskDir string) reviewers.Brief {
	st, err := reviewers.GetStatus(taskDir)
	if err != nil || !st.Current {
		return reviewers.Brief{}
	}
	var reps []reviewers.Report
	for _, role := range st.Submitted {
		var rep reviewers.Report
		if readJSON(filepath.Join(taskDir, "review", role+".json"), &rep) == nil {
			reps = append(reps, rep)
		}
	}
	return reviewers.MergeBrief(reps)
}

func render(r Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Filtro de riesgo: %s\n\n", r.Route)
	fmt.Fprintf(&b, "- Documento: `%s` (%s)\n- Rama: `%s`\n- Commit: `%s` (base `%s`)\n- Nivel de riesgo: %d · ciclo %d · notas P2/P3: %d\n\n",
		r.Doc, r.DocType, r.Branch, r.Head, r.Base, r.Tier, r.Cycle, r.Notes)
	if len(r.SoftNotes) > 0 {
		b.WriteString("## Notas del filtro (no bloquean)\n\n")
		for _, note := range r.SoftNotes {
			fmt.Fprintf(&b, "- %s\n", note)
		}
		b.WriteByte('\n')
	}
	if r.Route == RouteFast {
		b.WriteString("Ninguna regla exige revisión humana. La rama puede integrarse por la vía rápida.\n")
		return b.String()
	}
	b.WriteString("## Motivos de revisión humana\n\n")
	for _, m := range r.Reasons {
		fmt.Fprintf(&b, "- %s\n", m)
	}
	b.WriteString("\nAbre un PR de la rama y espera a que una persona ejecute `gate approve` en una terminal. El agente no puede aprobar.\n")
	return b.String()
}

// BCSX-R14: Aprobación humana presencial

// Approve registra la aprobación humana de una ruta HITL vigente. La
// comprobación de que la hace una persona (terminal y «aprobar») es del CLI.
//
// shown es el resultado que se enseñó a la persona: si el estado cambió
// mientras confirmaba (código, motivos o ciclo), no se aprueba.
func Approve(taskDir, by string, shown Result, now time.Time) (Approval, error) {
	return ApproveSigned(taskDir, by, shown, now, nil)
}

// BCSX-R18: Firma de la aprobación con la llave de la Mac

// ApproveSigned es Approve con la firma de la llave: si el commit base declara
// approver_keys, sign es obligatorio y la firma debe validar con una de ellas
// antes de escribir approval.json.
func ApproveSigned(taskDir, by string, shown Result, now time.Time, sign Signer) (Approval, error) {
	if strings.TrimSpace(by) == "" {
		return Approval{}, errors.New("falta quién aprueba")
	}
	if exampleSignature(by) {
		return Approval{}, fmt.Errorf("firma de ejemplo %q: usa tu nombre real", strings.TrimSpace(by))
	}
	r, err := current(taskDir)
	if err != nil {
		return Approval{}, err
	}
	if !SameResult(r, shown) {
		return Approval{}, errors.New("el estado cambió mientras se confirmaba (código, motivos o ciclo): vuelve a ejecutar gate approve para ver el estado actual")
	}
	if r.Route != RouteHITL {
		return Approval{}, errors.New("la ruta es vía rápida: no necesita aprobación humana")
	}
	a := Approval{By: strings.TrimSpace(by), ApprovedAt: now.Format(time.RFC3339), Head: r.Head, Dirty: r.Dirty, Cycle: r.Cycle, Reasons: reasonsHash(r)}
	keys, err := ApproverKeys(taskDir, r)
	if err != nil {
		return Approval{}, err
	}
	if len(keys) > 0 {
		if sign == nil {
			return Approval{}, errors.New("el repositorio exige firmar la aprobación con la llave de la Mac (approver_keys) y no hay firmante")
		}
		sig, err := sign(ApprovalMessage(a, r))
		if err != nil {
			return Approval{}, fmt.Errorf("firma con la llave de la Mac: %w", err)
		}
		a.Signature = strings.TrimSpace(sig)
		var lastErr error
		for _, k := range keys {
			a.KeyID = bfcore.ApproverKeyID(k)
			if lastErr = verifySignature(a, r, keys); lastErr == nil {
				break
			}
		}
		if lastErr != nil {
			return Approval{}, fmt.Errorf("la firma no valida con ninguna llave de approver_keys: %w", lastErr)
		}
	}
	return a, writeJSON(filepath.Join(taskDir, "gate", "approval.json"), a)
}

// exampleSignature dice si by es una firma de ejemplo copiada del comando
// («<tu nombre>», «...», «persona»…) en lugar de un nombre real.
func exampleSignature(by string) bool {
	s := strings.TrimSpace(by)
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		return true
	}
	switch strings.ToLower(s) {
	case "…", "...", "nombre", "tu nombre", "persona":
		return true
	}
	return false
}

// current lee gate.json y comprueba que recalcular da la misma ruta, motivos
// y estado del código.
func current(taskDir string) (Result, error) {
	var saved Result
	if err := readJSON(filepath.Join(taskDir, "gate", "gate.json"), &saved); err != nil {
		return saved, fmt.Errorf("no hay comprobación registrada (ejecuta gate check): %w", err)
	}
	r, err := Evaluate(taskDir, saved.Forced)
	if err != nil {
		return saved, fmt.Errorf("la comprobación ya no vale: %w", err)
	}
	r.CheckedAt = saved.CheckedAt
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(saved)
	if string(a) != string(b) {
		return saved, errors.New("gate.json no coincide con el estado actual (código, decisión o reglas): ejecuta gate check")
	}
	return r, nil
}

// SameResult compara dos resultados de la compuerta sin la hora de comprobación.
func SameResult(a, b Result) bool {
	a.CheckedAt, b.CheckedAt = "", ""
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// Status indica si la tarea puede integrarse.
type Status struct {
	Result   Result    `json:"result"`
	Approval *Approval `json:"approval,omitempty"`
	Cleared  bool      `json:"cleared"` // vía rápida, o HITL con aprobación vigente
	// SignatureError explica por qué una aprobación vigente no vale por su firma.
	SignatureError string `json:"signature_error,omitempty"`
}

// GetStatus recalcula la ruta y, si es HITL, comprueba la aprobación humana.
func GetStatus(taskDir string) (Status, error) {
	r, err := current(taskDir)
	if err != nil {
		return Status{}, err
	}
	st := Status{Result: r, Cleared: r.Route == RouteFast}
	if r.Route == RouteHITL {
		var a Approval
		if readJSON(filepath.Join(taskDir, "gate", "approval.json"), &a) == nil {
			st.Approval = &a
			st.Cleared = a.Head == r.Head && a.Dirty == r.Dirty && a.Cycle == r.Cycle && a.Reasons == reasonsHash(r) && a.By != ""
			if st.Cleared {
				keys, err := ApproverKeys(taskDir, r)
				if err == nil && len(keys) > 0 {
					err = verifySignature(a, r, keys)
				}
				if err != nil {
					st.Cleared = false
					st.SignatureError = err.Error()
				}
			}
		}
	}
	return st, nil
}
