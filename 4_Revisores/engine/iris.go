package reviewers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"blackfactory/iris/optics"
	bfcore "blackfactory/pkg/bfcore"
)

// IrisExemption es un archivo de interfaz eximido de pantalla por no_screen.
type IrisExemption struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

// BCSX-R27: Capturas de IRIS del commit revisado

// IrisRequired es el único cálculo compartido de qué exige IRIS a un conjunto
// de archivos, según el bloque iris de cfg (el del commit base):
//   - screens: las pantallas con algún archivo que cumple MatchCoverPath con
//     sus files, en el orden de la configuración y sin repetir;
//   - unscreened: los archivos de interfaz (reUIFile) que no coinciden con
//     ninguna pantalla ni con no_screen;
//   - exempt: los archivos de interfaz que no coinciden con ninguna pantalla y
//     sí con no_screen, con el motivo de la primera exención que los cubre.
//
// Si un archivo coincide con una pantalla, manda la pantalla: no genera
// exención. Sin bloque iris no exige nada.
func IrisRequired(cfg bfcore.ProjectConfig, files []string) (screens []bfcore.IrisScreen, unscreened []string, exempt []IrisExemption) {
	iris := cfg.Iris
	if iris == nil {
		return nil, nil, nil
	}
	required := make([]bool, len(iris.Screens))
	seen := map[string]bool{}
	for _, raw := range files {
		file := bfcore.NormalizeCoverPath(raw)
		if file == "" || seen[file] {
			continue
		}
		seen[file] = true
		matched := false
		for i, s := range iris.Screens {
			if irisMatchAny(s.Files, file) {
				required[i] = true
				matched = true
			}
		}
		if matched || !reUIFile.MatchString(file) {
			continue
		}
		reason, ok := "", false
		for _, ns := range iris.NoScreen {
			if irisMatchAny(ns.Files, file) {
				reason, ok = ns.Reason, true
				break
			}
		}
		if ok {
			exempt = append(exempt, IrisExemption{File: file, Reason: reason})
		} else {
			unscreened = append(unscreened, file)
		}
	}
	for i, s := range iris.Screens {
		if required[i] {
			s.Files = slices.Clone(s.Files)
			screens = append(screens, s)
		}
	}
	return screens, unscreened, exempt
}

func irisMatchAny(patterns []string, file string) bool {
	for _, p := range patterns {
		if bfcore.MatchCoverPath(p, file) {
			return true
		}
	}
	return false
}

// IrisManifestFile es el manifiesto de capturas, en la carpeta de la tarea
// (junto a iris/, no dentro): <tarea>/iris.json.
const IrisManifestFile = "iris.json"

// IrisManifestScreen guarda, por pantalla, el sha256 (hex) de sus tres archivos
// en <tarea>/iris/<name>/.
type IrisManifestScreen struct {
	Name      string `json:"name"`
	ScreenPNG string `json:"screen_png"`
	TreeJSON  string `json:"tree_json"`
	MetaJSON  string `json:"meta_json"`
}

// IrisManifest liga las capturas de <tarea>/iris al commit capturado.
type IrisManifest struct {
	Commit  string               `json:"commit"`
	Screens []IrisManifestScreen `json:"screens"`
}

// Errores distinguibles con errors.Is de VerifyIrisManifest.
var (
	ErrIrisManifestMissing = errors.New("IRIS: falta iris.json")
	ErrIrisManifestCommit  = errors.New("IRIS: iris.json es de otro commit")
	ErrIrisManifestScreen  = errors.New("IRIS: falta una pantalla en iris.json")
	ErrIrisManifestHash    = errors.New("IRIS: la huella de una captura no coincide con iris.json")
	ErrIrisManifestInvalid = errors.New("IRIS: iris.json inválido")
	// ErrIrisManifestUnnamed: con pantallas exigidas, <tarea>/iris contiene una
	// captura (carpeta o captura directa) que iris.json no nombra.
	ErrIrisManifestUnnamed = errors.New("IRIS: hay una captura que iris.json no nombra")
)

var (
	irisCommitRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	irisSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// irisSafeName rechaza nombres que no designen una única carpeta bajo iris/.
func irisSafeName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\:`)
}

func (m IrisManifest) validate() error {
	if !irisCommitRe.MatchString(m.Commit) {
		return fmt.Errorf("%w: commit %q", ErrIrisManifestInvalid, m.Commit)
	}
	seen := map[string]bool{}
	for _, s := range m.Screens {
		if !irisSafeName(s.Name) {
			return fmt.Errorf("%w: nombre de pantalla %q", ErrIrisManifestInvalid, s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("%w: pantalla %q repetida", ErrIrisManifestInvalid, s.Name)
		}
		seen[s.Name] = true
		for _, h := range []string{s.ScreenPNG, s.TreeJSON, s.MetaJSON} {
			if !irisSHA256Re.MatchString(h) {
				return fmt.Errorf("%w: pantalla %q con huella %q", ErrIrisManifestInvalid, s.Name, h)
			}
		}
	}
	return nil
}

func irisFileSHA256(path string) (string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s debe ser un archivo regular", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// IrisFileHashes calcula el sha256 de screen.png, tree.json y meta.json de la
// carpeta dir (que no tiene por qué estar ya en <tarea>/iris) y los devuelve
// como la entrada de la pantalla name.
func IrisFileHashes(name, dir string) (IrisManifestScreen, error) {
	if !irisSafeName(name) {
		return IrisManifestScreen{}, fmt.Errorf("nombre de pantalla inválido %q", name)
	}
	out := IrisManifestScreen{Name: name}
	for file, dst := range map[string]*string{"screen.png": &out.ScreenPNG, "tree.json": &out.TreeJSON, "meta.json": &out.MetaJSON} {
		sum, err := irisFileSHA256(filepath.Join(dir, file))
		if err != nil {
			return IrisManifestScreen{}, fmt.Errorf("captura %q: %w", name, err)
		}
		*dst = sum
	}
	return out, nil
}

// WriteIrisManifest escribe <tarea>/iris.json de forma atómica (archivo
// temporal en la misma carpeta y rename).
func WriteIrisManifest(taskDir string, m IrisManifest) (err error) {
	if err := m.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(taskDir, ".iris.json-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(taskDir, IrisManifestFile))
}

// ReadIrisManifest lee y valida <tarea>/iris.json. Si no existe, el error
// cumple errors.Is(err, ErrIrisManifestMissing).
func ReadIrisManifest(taskDir string) (IrisManifest, error) {
	path := filepath.Join(taskDir, IrisManifestFile)
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return IrisManifest{}, fmt.Errorf("%w en %s", ErrIrisManifestMissing, taskDir)
	}
	if err != nil {
		return IrisManifest{}, err
	}
	if !fi.Mode().IsRegular() {
		return IrisManifest{}, fmt.Errorf("%w: %s debe ser un archivo regular", ErrIrisManifestInvalid, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return IrisManifest{}, err
	}
	var m IrisManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return IrisManifest{}, fmt.Errorf("%w: %v", ErrIrisManifestInvalid, err)
	}
	if err := m.validate(); err != nil {
		return IrisManifest{}, err
	}
	return m, nil
}

// VerifyIrisManifest comprueba que <tarea>/iris.json exista, sea del commit
// head e incluya cada pantalla de screens. Si screens no está vacío, además
// comprueba las huellas de todas las pantallas de iris.json (no solo de las
// exigidas) en <tarea>/iris/<name>/, y que <tarea>/iris no contenga ninguna
// captura que iris.json no nombre: así todo lo que mide y muestra el paquete
// está verificado. Cada caso da un error distinto (ErrIrisManifestMissing,
// ErrIrisManifestCommit, ErrIrisManifestScreen, ErrIrisManifestHash,
// ErrIrisManifestUnnamed). Sin pantallas exigidas no comprueba capturas.
func VerifyIrisManifest(taskDir, head string, screens []bfcore.IrisScreen) (IrisManifest, error) {
	m, err := ReadIrisManifest(taskDir)
	if err != nil {
		return IrisManifest{}, err
	}
	if m.Commit != head {
		return IrisManifest{}, fmt.Errorf("%w: capturas de %s, HEAD %s", ErrIrisManifestCommit, short(m.Commit), short(head))
	}
	if len(screens) == 0 {
		return m, nil
	}
	named := make(map[string]bool, len(m.Screens))
	for _, s := range m.Screens {
		named[s.Name] = true
	}
	for _, s := range screens {
		if !named[s.Name] {
			return IrisManifest{}, fmt.Errorf("%w: %q", ErrIrisManifestScreen, s.Name)
		}
	}
	root := filepath.Join(taskDir, "iris")
	for _, want := range m.Screens {
		got, err := IrisFileHashes(want.Name, filepath.Join(root, want.Name))
		if err != nil {
			return IrisManifest{}, fmt.Errorf("%w: %v", ErrIrisManifestHash, err)
		}
		for _, f := range []struct{ file, want, got string }{
			{"screen.png", want.ScreenPNG, got.ScreenPNG},
			{"tree.json", want.TreeJSON, got.TreeJSON},
			{"meta.json", want.MetaJSON, got.MetaJSON},
		} {
			if f.want != f.got {
				return IrisManifest{}, fmt.Errorf("%w: pantalla %q, %s", ErrIrisManifestHash, want.Name, f.file)
			}
		}
	}
	names, err := irisCaptureNames(root)
	if err != nil {
		return IrisManifest{}, fmt.Errorf("IRIS: %w", err)
	}
	for _, name := range names {
		if !named[name] {
			if name == "." {
				return IrisManifest{}, fmt.Errorf("%w: captura directa en iris/", ErrIrisManifestUnnamed)
			}
			return IrisManifest{}, fmt.Errorf("%w: %q", ErrIrisManifestUnnamed, name)
		}
	}
	return m, nil
}

// IrisMeasurement conserva las medidas de optics sin incluir la imagen ni el
// texto de los nodos. Name es la ruta relativa a iris ("." si es directa).
// ScreenSHA256 es el sha256 (hex) de screen.png: dos capturas con las mismas
// medidas pero distinta imagen dan un identificador de paquete distinto.
type IrisMeasurement struct {
	Name         string             `json:"name"`
	ScreenSHA256 string             `json:"screen_sha256"`
	Ink          []optics.InkNode   `json:"ink"`
	Grid         optics.GridResult  `json:"grid"`
	Phi          optics.PhiResult   `json:"phi"`
	DNA          *optics.DNACompare `json:"dna,omitempty"`
	// Pieces son las piezas de la lámina (hasta irisMaxPieces) y PiecesLeftOut,
	// cuántas no cupieron.
	Pieces        []IrisPiece `json:"pieces,omitempty"`
	PiecesLeftOut int         `json:"pieces_left_out,omitempty"`
	// SheetSHA256 es el sha256 (hex) de la lámina; vacío si no tiene piezas.
	SheetSHA256 string `json:"sheet_sha256,omitempty"`
	// Masters son los nombres de las maestras que se entregan con esta captura
	// (hasta irisMaxMasters); sus huellas están en PacketInfo.IrisMasters.
	Masters []string `json:"masters,omitempty"`
}

// BCSX-R28: Los revisores de interfaz ven la captura

// IrisMastersDir es la carpeta de pantallas maestras en la raíz del repositorio
// del proyecto: una captura iris-capture/1 por carpeta, iris_maestras/<nombre>/.
const IrisMastersDir = "iris_maestras"

const (
	irisMaxMasters       = 2
	irisReviewMastersDir = "maestras" // dentro de <tarea>/review
)

var (
	// ErrIrisMasterInvalid: iris_maestras del commit base tiene algo que no es
	// una captura válida.
	ErrIrisMasterInvalid = errors.New("IRIS: pantalla maestra inválida")
	// ErrIrisReviewFile: una lámina o una maestra de <tarea>/review no es la que
	// identifica el paquete.
	ErrIrisReviewFile = errors.New("IRIS: una lámina o una maestra cambió después de generar el paquete")
)

func irisSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// gitBlob devuelve el contenido exacto de un blob (git recorta los saltos de
// línea finales).
func gitBlob(repo, spec string) ([]byte, error) {
	cmd := exec.Command("git", "-C", repo, "cat-file", "blob", spec)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file blob %s: %w: %s", spec, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// irisWriteMaster escribe en dir los tres archivos de la maestra name del
// commit base y devuelve sus huellas.
func irisWriteMaster(repo, base, name, dir string) (IrisManifestScreen, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return IrisManifestScreen{}, err
	}
	for _, file := range irisFiles {
		data, err := gitBlob(repo, base+":"+IrisMastersDir+"/"+name+"/"+file)
		if err != nil {
			return IrisManifestScreen{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			return IrisManifestScreen{}, err
		}
	}
	return IrisFileHashes(name, dir)
}

// irisMasters lee y valida todas las maestras del commit base, por orden
// alfabético. Nunca mira la rama ni el worktree. Los archivos sueltos de
// iris_maestras (p. ej. un README) no cuentan; una captura suelta, un enlace
// simbólico, un submódulo o una carpeta sin captura válida son un error.
func irisMasters(repo, base string) ([]IrisManifestScreen, error) {
	invalid := func(format string, args ...any) ([]IrisManifestScreen, error) {
		return nil, fmt.Errorf("%w: %s", ErrIrisMasterInvalid, fmt.Sprintf(format, args...))
	}
	raw, err := git(repo, "ls-tree", "-r", "-z", "--full-tree", base, "--", IrisMastersDir)
	if err != nil {
		return nil, fmt.Errorf("IRIS: %s de la base %s: %w", IrisMastersDir, short(base), err)
	}
	found := map[string][]string{}
	for _, entry := range splitZ(raw) {
		info, path, _ := strings.Cut(entry, "\t")
		mode, _, _ := strings.Cut(info, " ")
		if mode != "100644" && mode != "100755" {
			return invalid("%s no es un archivo regular", path)
		}
		rel, inside := strings.CutPrefix(path, IrisMastersDir+"/")
		if !inside {
			return invalid("%s debe ser una carpeta", IrisMastersDir)
		}
		name, file, nested := strings.Cut(rel, "/")
		if !nested {
			if slices.Contains(irisFiles, rel) {
				return invalid("%s está suelto; cada maestra va en su carpeta", path)
			}
			continue
		}
		found[name] = append(found[name], file)
	}
	if len(found) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(found))
	folded := map[string]string{}
	for name := range found {
		names = append(names, name)
	}
	slices.Sort(names)
	tmp, err := os.MkdirTemp("", "bf-iris-maestras-")
	if err != nil {
		return nil, fmt.Errorf("IRIS: maestras: %w", err)
	}
	defer os.RemoveAll(tmp)
	out := make([]IrisManifestScreen, 0, len(names))
	for _, name := range names {
		if !irisSafeName(name) {
			return invalid("nombre %q", name)
		}
		// En un disco que no distingue mayúsculas, una copia pisaría a la otra.
		if other, dup := folded[strings.ToLower(name)]; dup {
			return invalid("%q y %q solo difieren en mayúsculas", other, name)
		}
		folded[strings.ToLower(name)] = name
		for _, file := range irisFiles {
			if !slices.Contains(found[name], file) {
				return invalid("%q: falta %s", name, file)
			}
		}
		dir := filepath.Join(tmp, name)
		m, err := irisWriteMaster(repo, base, name, dir)
		if err != nil {
			return nil, fmt.Errorf("IRIS: maestra %q: %w", name, err)
		}
		if _, err := optics.LoadCapture(dir); err != nil {
			return invalid("%q: %v", name, err)
		}
		out = append(out, m)
	}
	return out, nil
}

// irisPickMasters elige hasta irisMaxMasters maestras para una pantalla:
// primero la de su mismo nombre y después las demás en el orden de all.
func irisPickMasters(all []IrisManifestScreen, screen string) (names []string) {
	for _, m := range all {
		if m.Name == screen {
			names = append(names, m.Name)
		}
	}
	for _, m := range all {
		if m.Name != screen && len(names) < irisMaxMasters {
			names = append(names, m.Name)
		}
	}
	return names
}

// irisAssignMasters anota en cada captura sus maestras y devuelve las que usa
// alguna, en el orden de all.
func irisAssignMasters(measurements []IrisMeasurement, all []IrisManifestScreen) (used []IrisManifestScreen) {
	picked := map[string]bool{}
	for i := range measurements {
		measurements[i].Masters = irisPickMasters(all, measurements[i].Name)
		for _, name := range measurements[i].Masters {
			picked[name] = true
		}
	}
	for _, m := range all {
		if picked[m.Name] {
			used = append(used, m)
		}
	}
	return used
}

// irisMasterPath es la copia de una maestra que leen los revisores:
// <tarea>/review/maestras/<nombre>.
func irisMasterPath(taskDir, name string) string {
	return filepath.Join(taskDir, "review", irisReviewMastersDir, name)
}

// writeIrisMasters rehace <tarea>/review/maestras con las maestras del paquete,
// leídas otra vez del commit base.
func writeIrisMasters(taskDir string, p PacketInfo) error {
	if err := os.RemoveAll(filepath.Join(taskDir, "review", irisReviewMastersDir)); err != nil {
		return fmt.Errorf("IRIS: maestras: %w", err)
	}
	for _, want := range p.IrisMasters {
		got, err := irisWriteMaster(p.Worktree, p.Base, want.Name, irisMasterPath(taskDir, want.Name))
		if err != nil {
			return fmt.Errorf("IRIS: maestra %q: %w", want.Name, err)
		}
		if got != want {
			return fmt.Errorf("IRIS: maestra %q: la copia no coincide con el commit base", want.Name)
		}
	}
	return nil
}

// VerifyIrisReviewFiles comprueba que las láminas y las maestras de
// <tarea>/review sean las que identifica el paquete p. Un archivo cambiado o
// ausente cumple errors.Is(err, ErrIrisReviewFile).
func VerifyIrisReviewFiles(taskDir string, p PacketInfo) error {
	for _, m := range p.Iris {
		if m.SheetSHA256 == "" {
			continue
		}
		got, err := irisFileSHA256(irisSheetPath(taskDir, m.Name))
		if err != nil {
			return fmt.Errorf("%w: lámina de %q: %v", ErrIrisReviewFile, m.Name, err)
		}
		if got != m.SheetSHA256 {
			return fmt.Errorf("%w: lámina de %q", ErrIrisReviewFile, m.Name)
		}
	}
	for _, want := range p.IrisMasters {
		got, err := IrisFileHashes(want.Name, irisMasterPath(taskDir, want.Name))
		if err != nil {
			return fmt.Errorf("%w: maestra %q: %v", ErrIrisReviewFile, want.Name, err)
		}
		if got != want {
			return fmt.Errorf("%w: maestra %q", ErrIrisReviewFile, want.Name)
		}
	}
	return nil
}

var irisFiles = []string{"screen.png", "tree.json", "meta.json"}

func irisCaptureNames(root string) ([]string, error) {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s debe ser un directorio", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var names []string
	direct := false
	for _, entry := range entries {
		switch {
		case entry.IsDir():
			names = append(names, entry.Name())
		case entry.Type()&os.ModeSymlink != 0:
			return nil, fmt.Errorf("enlace simbólico en iris/%s", entry.Name())
		case slices.Contains(irisFiles, entry.Name()):
			direct = true
		}
	}
	if direct {
		names = append(names, ".")
	}
	if len(names) == 0 {
		return nil, errors.New("iris no contiene capturas")
	}
	slices.Sort(names)
	return names, nil
}

func measureIris(taskDir, repo, base string) ([]IrisMeasurement, error) {
	root := filepath.Join(taskDir, "iris")
	names, err := irisCaptureNames(root)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	dna, err := irisDNA(repo, base)
	if err != nil {
		return nil, fmt.Errorf("visual_dna.json de la base %s: %w", short(base), err)
	}
	out := make([]IrisMeasurement, 0, len(names))
	for _, name := range names {
		dir := filepath.Join(root, name)
		for _, file := range irisFiles {
			fi, err := os.Lstat(filepath.Join(dir, file))
			if err != nil {
				return nil, err
			}
			if !fi.Mode().IsRegular() {
				return nil, fmt.Errorf("captura %q: %s debe ser un archivo regular", name, file)
			}
		}
		screenSum, err := irisFileSHA256(filepath.Join(dir, "screen.png"))
		if err != nil {
			return nil, fmt.Errorf("captura %q: %w", name, err)
		}
		c, err := optics.LoadCapture(dir)
		if err != nil {
			return nil, fmt.Errorf("captura %q: %w", name, err)
		}
		// Misma retícula que iris-optics grid por defecto, en píxeles lógicos.
		m := IrisMeasurement{Name: name, ScreenSHA256: screenSum, Ink: optics.Ink(c), Grid: optics.Grid(c, 4, 2), Phi: optics.PhiMetrics(c)}
		m.Pieces, m.PiecesLeftOut = irisPieces(c)
		sheet, err := irisSheetPNG(c, m.Pieces)
		if err != nil {
			return nil, fmt.Errorf("lámina de %q: %w", name, err)
		}
		if sheet != nil {
			m.SheetSHA256 = irisSHA256(sheet)
		}
		if dna != nil {
			comparison, err := optics.CompareDNA(*dna, c)
			if err != nil {
				return nil, fmt.Errorf("visual_dna.json, captura %q: %w", name, err)
			}
			m.DNA = &comparison
		}
		out = append(out, m)
	}
	return out, nil
}

var irisPaletteCell = regexp.MustCompile(`^L[0-9] a[0-7] b[0-7]$`)
var irisSpacing = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

// Solo la ausencia en el árbol de la base permite omitir la comparación.
func irisDNA(repo, base string) (*optics.DNA, error) {
	const path = "visual_dna.json"
	entry, err := git(repo, "ls-tree", "--full-tree", "--name-only", base, "--", path)
	if err != nil || entry == "" {
		return nil, err
	}
	raw, err := git(repo, "cat-file", "blob", base+":"+path)
	if err != nil {
		return nil, err
	}
	var d optics.DNA
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, err
	}
	// CompareDNA valida la versión, pero los campos ausentes se interpretarían
	// como una maestra sin colores, separaciones ni tamaños de letra.
	if len(d.Sources) == 0 || len(d.Palette) == 0 || d.Spacing == nil || d.FontPx == nil {
		return nil, errors.New("huella incompleta")
	}
	for cell, fraction := range d.Palette {
		if !irisPaletteCell.MatchString(cell) || fraction <= 0 || fraction > 1 {
			return nil, fmt.Errorf("celda de paleta inválida %q", cell)
		}
	}
	for gap, count := range d.Spacing {
		if !irisSpacing.MatchString(gap) || count <= 0 {
			return nil, fmt.Errorf("espaciado inválido %q", gap)
		}
	}
	for _, size := range d.FontPx {
		if size <= 0 {
			return nil, fmt.Errorf("tamaño de letra inválido %g", size)
		}
	}
	return &d, nil
}

// writeIrisMD escribe la sección IRIS de packet.md: el commit capturado (de
// iris.json), las exenciones de no_screen con su motivo literal y, por cada
// captura, la ruta absoluta de su screen.png, sus medidas, sus
// casi-alineaciones y las piezas de su lámina. Sin capturas, commit ni
// exenciones no escribe nada.
func writeIrisMD(b *strings.Builder, p PacketInfo, taskDir string) {
	measurements := p.Iris
	if len(measurements) == 0 && p.IrisCommit == "" && len(p.IrisExempt) == 0 {
		return
	}
	absTask := taskDir
	if abs, err := filepath.Abs(taskDir); err == nil {
		absTask = abs
	}
	irisRoot := filepath.Join(absTask, "iris")
	b.WriteString("\n## Medición óptica IRIS\n\n")
	if p.IrisCommit != "" {
		fmt.Fprintf(b, "- Commit capturado: %s (iris.json; igual al HEAD revisado)\n", p.IrisCommit)
	}
	for _, e := range p.IrisExempt {
		fmt.Fprintf(b, "- Eximido por no_screen: %s — motivo: %s\n", e.File, e.Reason)
	}
	if p.IrisCommit != "" && len(p.IrisMasters) == 0 {
		fmt.Fprintf(b, "- Maestras: no hay ninguna aprobada en %s/ del commit base; la sincronía se juzga entre las pantallas de esta tarea\n", IrisMastersDir)
	}
	for _, m := range measurements {
		var fill float64
		for _, n := range m.Ink {
			fill += n.Fill
		}
		fmt.Fprintf(b, "- Captura %q\n  - Imagen: %s\n  - Ink · %d nodos", m.Name, filepath.Join(irisRoot, m.Name, "screen.png"), len(m.Ink))
		if len(m.Ink) > 0 {
			fmt.Fprintf(b, ", fracción media de tinta %.4f", fill/float64(len(m.Ink)))
		}
		fmt.Fprintf(b, "\n  - Grid · %d/%d bordes en la retícula de %d px, %d casi-alineaciones\n",
			m.Grid.OnGrid, m.Grid.Edges, m.Grid.Base, len(m.Grid.NearMisses))
		if top, leftOut := irisNearMisses(m.Grid.NearMisses); len(top) > 0 {
			fmt.Fprintf(b, "  - Casi-alineaciones · %d de %d, de mayor a menor diferencia en px lógicos (quedaron fuera %d):\n",
				len(top), len(m.Grid.NearMisses), leftOut)
			for _, n := range top {
				fmt.Fprintf(b, "    - %q y %q · %s · %g px\n", n.A, n.B, irisEdgeName(n.Edge), n.Delta)
			}
		}
		fmt.Fprintf(b, "  - Phi · %d proporciones", len(m.Phi.Aspects)+len(m.Phi.Splits)+len(m.Phi.TypeScale))
		for _, kind := range []string{"aspect", "split", "type-scale"} {
			if mean, ok := m.Phi.MeanErr[kind]; ok {
				fmt.Fprintf(b, ", error medio %s %g", kind, mean)
			}
		}
		if mv := m.Phi.MassVoid; mv != nil {
			fmt.Fprintf(b, ", vacío/tinta %g", mv.Value)
		}
		b.WriteByte('\n')
		if d := m.DNA; d != nil {
			fmt.Fprintf(b, "  - DNA · distancia de paleta %g, colores nuevos %v, separaciones nuevas %v, tamaños de letra nuevos %v\n",
				d.PaletteDistance, d.NewColors, d.NewSpacing, d.NewFontPx)
		}
		for _, name := range m.Masters {
			fmt.Fprintf(b, "  - Maestra %q (commit base): %s\n", name, filepath.Join(irisMasterPath(absTask, name), "screen.png"))
		}
		if len(m.Pieces) == 0 {
			b.WriteString("  - Lámina de piezas · sin piezas (ningún nodo image, graphic o button)\n")
			continue
		}
		fmt.Fprintf(b, "  - Lámina de piezas · %d de %d (quedaron fuera %d): %s\n",
			len(m.Pieces), len(m.Pieces)+m.PiecesLeftOut, m.PiecesLeftOut, irisSheetPath(absTask, m.Name))
		for _, p := range m.Pieces {
			fmt.Fprintf(b, "    - fila %d, columna %d · %q (%s) · caja x=%d y=%d ancho=%d alto=%d px de imagen\n",
				p.Row, p.Col, p.ID, p.Role, p.Box[0], p.Box[1], p.Box[2], p.Box[3])
		}
	}
}

// irisEdgeName nombra en packet.md el borde o centro de una casi-alineación.
func irisEdgeName(edge string) string {
	switch edge {
	case "left":
		return "borde izquierdo"
	case "right":
		return "borde derecho"
	case "top":
		return "borde superior"
	case "bottom":
		return "borde inferior"
	case "center-x":
		return "centro horizontal"
	case "center-y":
		return "centro vertical"
	}
	return edge
}
