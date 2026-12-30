package bfcore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

const (
	// MaturityProd indica perfil de madurez de produccion (bloquean P0 y P1).
	MaturityProd = "prod"
	// MaturityBeta indica perfil de madurez beta (bloquea unicamente P0).
	MaturityBeta = "beta"
)

// FormatterRule define una regla determinista de auto-formateo sin shell.
type FormatterRule struct {
	Extensions []string `json:"extensions"`
	Command    []string `json:"command"`
}

// ProjectConfig representa la configuracion declarativa opcional en .blackfactory.json.
type ProjectConfig struct {
	Maturity        string          `json:"maturity,omitempty"`
	Formatters      []FormatterRule `json:"formatters,omitempty"`
	Sidecars        []string        `json:"sidecars,omitempty"`
	IgnoreGenerated []string        `json:"ignore_generated,omitempty"`

	// Levels asigna patrones de covers_paths (semantica de MatchCoverPath) a los
	// niveles de riesgo "A", "C" y "D". El nivel "B" es el resto y no se declara.
	Levels map[string][]string `json:"levels,omitempty"`

	// FreeProviders permite proveedores gratuitos (opencode, grok) en los roles
	// intake y retro de este repositorio. Ausente o false: no se usan nunca (los
	// repositorios con codigo de empresa no lo declaran). Solo cuenta el valor
	// del commit base; ninguna bandera de la CLI lo cambia.
	FreeProviders bool `json:"free_providers,omitempty"`

	// BCSX-R29: Revisor gratuito solo con permiso y firma humana

	// FreeReviewers permite además un proveedor gratuito como último respaldo de
	// reviewer:security y reviewer:quality. Es un permiso aparte: free_providers
	// no lo concede, pero hace falta (declararlo solo es un error). Solo cuenta
	// el valor del commit base; ninguna bandera de la CLI lo cambia.
	FreeReviewers bool `json:"free_reviewers,omitempty"`

	// ApproverKeys son las claves públicas (P-256, DER SubjectPublicKeyInfo en
	// base64, las que escribe bf-llave) que firman las aprobaciones HITL de
	// gate approve. Si hay alguna, una aprobación sin firma válida de una de
	// ellas no vale. Solo cuenta el valor del commit base.
	ApproverKeys []string `json:"approver_keys,omitempty"`

	// Bastion activa los escáneres de BASTION (gitleaks, opengrep, trivy) en el
	// paquete de revisión de cada tarea. Solo cuenta el valor del commit base.
	Bastion bool `json:"bastion,omitempty"`

	// ShortLane permite el carril corto: una regla determinista decide si una
	// tarea pequeña salta spec, builder y revisores y termina en un PR en
	// borrador. Solo cuenta el valor del commit base.
	ShortLane bool `json:"short_lane,omitempty"`

	// Iris activa las capturas de IRIS en cada tarea que toca una pantalla
	// declarada. Solo cuenta el valor del commit base.
	Iris *IrisConfig `json:"iris,omitempty"`
}

// Valores por defecto y límites del bloque iris.
const (
	IrisDefaultWidth               = 1440
	IrisDefaultHeight              = 1000
	IrisDefaultStartTimeoutSeconds = 60
	IrisMinSide                    = 200
	IrisMaxSide                    = 4000
	IrisMinStartTimeoutSeconds     = 1
	IrisMaxStartTimeoutSeconds     = 300
)

// IrisConfig describe el servidor de muestra y las pantallas que IRIS captura.
type IrisConfig struct {
	// Server es el argv (sin shell) que arranca el servidor de muestra.
	Server []string `json:"server"`
	// Ready es la ruta que debe responder 200 cuando el servidor está listo.
	Ready string `json:"ready"`
	// StartTimeoutSeconds es la espera máxima hasta que Ready responde.
	StartTimeoutSeconds int `json:"start_timeout_seconds,omitempty"`

	// Screens son las pantallas capturables.
	Screens []IrisScreen `json:"screens"`

	// NoScreen exime de pantalla a archivos de interfaz, con su motivo.
	NoScreen []IrisNoScreen `json:"no_screen,omitempty"`
}

// IrisScreen es una pantalla capturable y los archivos que la exigen.
type IrisScreen struct {
	Name   string   `json:"name"`
	Path   string   `json:"path"`
	Width  int      `json:"width,omitempty"`
	Height int      `json:"height,omitempty"`
	Files  []string `json:"files"`
}

// IrisNoScreen exime de pantalla a archivos de interfaz, con un motivo.
type IrisNoScreen struct {
	Files  []string `json:"files"`
	Reason string   `json:"reason"`
}

// Niveles de riesgo por ruta declarables en ProjectConfig.Levels.
const (
	LevelA = "A"
	LevelB = "B"
	LevelC = "C"
	LevelD = "D"
)

var forbiddenShellInterpreters = map[string]bool{
	"sh":         true,
	"bash":       true,
	"zsh":        true,
	"dash":       true,
	"ksh":        true,
	"fish":       true,
	"cmd":        true,
	"powershell": true,
	"pwsh":       true,
}

// ValidateMaturity verifica que m sea exactamente "beta" o "prod".
func ValidateMaturity(m string) error {
	if m != MaturityBeta && m != MaturityProd {
		return fmt.Errorf("madurez invalida %q: debe ser %q o %q", m, MaturityBeta, MaturityProd)
	}
	return nil
}

// ValidateFormatterRule valida una regla de formateo asegurando extensiones no vacias,
// comando no vacio, ejecutable sin ruta ni espacios y prohibicion estricta de shells.
func ValidateFormatterRule(r FormatterRule) error {
	_, err := normalizeAndValidateFormatterRule(r)
	return err
}

func normalizeAndValidateFormatterRule(r FormatterRule) (FormatterRule, error) {
	if len(r.Extensions) == 0 {
		return FormatterRule{}, errors.New("regla de formateador invalida: extensions no puede estar vacio")
	}

	seenExt := make(map[string]bool, len(r.Extensions))
	normExts := make([]string, 0, len(r.Extensions))
	for _, rawExt := range r.Extensions {
		ext := strings.ToLower(strings.TrimSpace(rawExt))
		if ext == "" || ext == "." {
			return FormatterRule{}, fmt.Errorf("extension invalida %q en regla de formateador", rawExt)
		}
		if strings.ContainsAny(ext, "/\\ \t\r\n*?[") {
			return FormatterRule{}, fmt.Errorf("extension invalida %q en regla de formateador", rawExt)
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if !seenExt[ext] {
			seenExt[ext] = true
			normExts = append(normExts, ext)
		}
	}

	normCmd, err := validateExecArgv(r.Command, "regla de formateador invalida", "command")
	if err != nil {
		return FormatterRule{}, err
	}

	return FormatterRule{
		Extensions: normExts,
		Command:    normCmd,
	}, nil
}

// validateExecArgv valida un argv que se ejecuta sin shell: no vacio, argv[0]
// sin espacios, sin ruta ('/' o '\') y que no sea un interprete de shell.
// Devuelve una copia con argv[0] recortado. Los mensajes de error tienen la
// forma "<prefix>: <field>[0] ...", de modo que cada llamador conserva los suyos.
func validateExecArgv(argv []string, prefix, field string) ([]string, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("%s: %s no puede estar vacio", prefix, field)
	}

	cmd0 := strings.TrimSpace(argv[0])
	if cmd0 == "" {
		return nil, fmt.Errorf("%s: %s[0] no puede estar vacio", prefix, field)
	}
	if strings.ContainsAny(argv[0], " \t\r\n") {
		return nil, fmt.Errorf("%s: %s[0] %q no puede contener espacios", prefix, field, argv[0])
	}
	if strings.ContainsAny(cmd0, "/\\") {
		return nil, fmt.Errorf("%s: %s[0] %q no puede contener rutas con '/' o '\\'", prefix, field, cmd0)
	}

	baseBin := strings.TrimSuffix(strings.ToLower(cmd0), ".exe")
	if forbiddenShellInterpreters[baseBin] {
		return nil, fmt.Errorf("%s: interprete de shell prohibido %q", prefix, cmd0)
	}

	out := make([]string, len(argv))
	out[0] = cmd0
	copy(out[1:], argv[1:])
	return out, nil
}

// ParseProjectConfig parsea y valida el contenido JSON de .blackfactory.json.
func ParseProjectConfig(data []byte) (ProjectConfig, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return ProjectConfig{}, errors.New("configuracion de proyecto vacia")
	}
	var cfg ProjectConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ProjectConfig{}, fmt.Errorf("parseando configuracion de proyecto: %w", err)
	}
	return normalizeAndValidateProjectConfig(cfg)
}

func normalizeAndValidateProjectConfig(cfg ProjectConfig) (ProjectConfig, error) {
	out := ProjectConfig{
		Maturity:      strings.TrimSpace(cfg.Maturity),
		FreeProviders: cfg.FreeProviders,
		FreeReviewers: cfg.FreeReviewers,
		Bastion:       cfg.Bastion,
		ShortLane:     cfg.ShortLane,
	}
	if out.FreeReviewers && !out.FreeProviders {
		return ProjectConfig{}, errors.New(`free_reviewers necesita además "free_providers": true`)
	}
	for _, k := range cfg.ApproverKeys {
		k = strings.TrimSpace(k)
		if _, err := ParseApproverKey(k); err != nil {
			return ProjectConfig{}, err
		}
		out.ApproverKeys = append(out.ApproverKeys, k)
	}
	if out.Maturity != "" {
		if err := ValidateMaturity(out.Maturity); err != nil {
			return ProjectConfig{}, err
		}
	}

	if len(cfg.Formatters) > 0 {
		out.Formatters = make([]FormatterRule, 0, len(cfg.Formatters))
		for i, rule := range cfg.Formatters {
			normRule, err := normalizeAndValidateFormatterRule(rule)
			if err != nil {
				return ProjectConfig{}, fmt.Errorf("formatters[%d]: %w", i, err)
			}
			out.Formatters = append(out.Formatters, normRule)
		}
	}

	if len(cfg.Sidecars) > 0 {
		out.Sidecars = make([]string, 0, len(cfg.Sidecars))
		for i, raw := range cfg.Sidecars {
			s := strings.TrimSpace(raw)
			if err := validateConfigPattern(s); err != nil {
				return ProjectConfig{}, fmt.Errorf("sidecars[%d]: %w", i, err)
			}
			out.Sidecars = append(out.Sidecars, s)
		}
	}

	if len(cfg.IgnoreGenerated) > 0 {
		out.IgnoreGenerated = make([]string, 0, len(cfg.IgnoreGenerated))
		for i, raw := range cfg.IgnoreGenerated {
			ig := strings.TrimSpace(raw)
			if err := validateConfigPattern(ig); err != nil {
				return ProjectConfig{}, fmt.Errorf("ignore_generated[%d]: %w", i, err)
			}
			out.IgnoreGenerated = append(out.IgnoreGenerated, ig)
		}
	}

	if len(cfg.Levels) > 0 {
		levels, err := normalizeAndValidateLevels(cfg.Levels)
		if err != nil {
			return ProjectConfig{}, err
		}
		out.Levels = levels
	}

	if cfg.Iris != nil {
		iris, err := normalizeAndValidateIris(*cfg.Iris)
		if err != nil {
			return ProjectConfig{}, err
		}
		out.Iris = &iris
	}

	return out, nil
}

// BCSX-R27: Capturas de IRIS del commit revisado

// normalizeAndValidateIris devuelve una copia profunda del bloque iris con los
// valores por defecto aplicados (1440x1000, 60 s) y comprueba los límites:
// lados de 200 a 4000 y espera de 1 a 300 segundos. También exige que ready y
// cada path sean rutas locales (validateIrisPath), que cada name cumpla
// ^[a-z0-9][a-z0-9-]{0,59}$ sin repetirse, que cada pantalla tenga files no vacío y
// que haya al menos una pantalla. server se valida con validateExecArgv (sin
// shell, sin ruta, sin espacios) y cada no_screen exige un motivo, al menos un
// patrón y que ninguno esté vacío, deje de designar una ruta («.», «/») o
// abarque todo el repo (coversWholeRepo).
func normalizeAndValidateIris(in IrisConfig) (IrisConfig, error) {
	server, err := validateExecArgv(in.Server, "iris", "server")
	if err != nil {
		return IrisConfig{}, err
	}
	out := IrisConfig{
		Server:              server,
		Ready:               strings.TrimSpace(in.Ready),
		StartTimeoutSeconds: in.StartTimeoutSeconds,
	}
	if out.StartTimeoutSeconds == 0 {
		out.StartTimeoutSeconds = IrisDefaultStartTimeoutSeconds
	}
	if out.StartTimeoutSeconds < IrisMinStartTimeoutSeconds || out.StartTimeoutSeconds > IrisMaxStartTimeoutSeconds {
		return IrisConfig{}, fmt.Errorf("iris: start_timeout_seconds %d fuera de rango (%d-%d)",
			out.StartTimeoutSeconds, IrisMinStartTimeoutSeconds, IrisMaxStartTimeoutSeconds)
	}
	if err := validateIrisPath(out.Ready); err != nil {
		return IrisConfig{}, fmt.Errorf("iris: ready: %w", err)
	}

	if len(in.Screens) == 0 {
		return IrisConfig{}, errors.New("iris: screens no puede estar vacio (declara al menos una pantalla)")
	}
	seenName := make(map[string]bool, len(in.Screens))
	out.Screens = make([]IrisScreen, 0, len(in.Screens))
	for i, s := range in.Screens {
		ns := IrisScreen{
			Name:   strings.TrimSpace(s.Name),
			Path:   strings.TrimSpace(s.Path),
			Width:  s.Width,
			Height: s.Height,
		}
		if !irisNameRe.MatchString(ns.Name) {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d]: name %q invalido (debe cumplir %s)", i, ns.Name, irisNameRe.String())
		}
		if seenName[ns.Name] {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d]: name %q repetido", i, ns.Name)
		}
		seenName[ns.Name] = true
		if err := validateIrisPath(ns.Path); err != nil {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d] (%s): path: %w", i, ns.Name, err)
		}
		if len(s.Files) == 0 {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d] (%s): files no puede estar vacio", i, ns.Name)
		}
		if ns.Width == 0 {
			ns.Width = IrisDefaultWidth
		}
		if ns.Height == 0 {
			ns.Height = IrisDefaultHeight
		}
		if ns.Width < IrisMinSide || ns.Width > IrisMaxSide {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d]: width %d fuera de rango (%d-%d)", i, ns.Width, IrisMinSide, IrisMaxSide)
		}
		if ns.Height < IrisMinSide || ns.Height > IrisMaxSide {
			return IrisConfig{}, fmt.Errorf("iris: screens[%d]: height %d fuera de rango (%d-%d)", i, ns.Height, IrisMinSide, IrisMaxSide)
		}
		for j, raw := range s.Files {
			f := strings.TrimSpace(raw)
			if err := validateConfigPattern(f); err != nil {
				return IrisConfig{}, fmt.Errorf("iris: screens[%d] (%s): files[%d]: %w", i, ns.Name, j, err)
			}
			if NormalizeCoverPath(f) == "" {
				return IrisConfig{}, fmt.Errorf("iris: screens[%d] (%s): files[%d]: patron %q no designa ninguna ruta", i, ns.Name, j, raw)
			}
			ns.Files = append(ns.Files, f)
		}
		out.Screens = append(out.Screens, ns)
	}

	for i, n := range in.NoScreen {
		nn := IrisNoScreen{Reason: strings.TrimSpace(n.Reason)}
		if nn.Reason == "" {
			return IrisConfig{}, fmt.Errorf("iris: no_screen[%d]: reason no puede estar vacio", i)
		}
		if len(n.Files) == 0 {
			return IrisConfig{}, fmt.Errorf("iris: no_screen[%d]: files no puede estar vacio", i)
		}
		for j, raw := range n.Files {
			f := strings.TrimSpace(raw)
			if err := validateConfigPattern(f); err != nil {
				return IrisConfig{}, fmt.Errorf("iris: no_screen[%d]: files[%d]: %w", i, j, err)
			}
			if NormalizeCoverPath(f) == "" {
				return IrisConfig{}, fmt.Errorf("iris: no_screen[%d]: files[%d]: patron %q no designa ninguna ruta", i, j, raw)
			}
			if coversWholeRepo(f) {
				return IrisConfig{}, fmt.Errorf("iris: no_screen[%d]: files[%d]: el patron %q abarca todo el repo y no se admite", i, j, raw)
			}
			nn.Files = append(nn.Files, f)
		}
		out.NoScreen = append(out.NoScreen, nn)
	}

	return out, nil
}

// irisNameRe es la forma de IrisScreen.Name: también se usa como nombre de
// carpeta y como argumento del programa de captura, así que no admite
// mayúsculas, puntos ni separadores, y empieza por letra o número (un nombre
// como "-inicio" se tomaría por una opción).
var irisNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,59}$`)

// validateIrisPath exige una ruta local del servidor de muestra: empieza por
// una sola '/', no contiene '//' ni '\', ni espacios o caracteres de control,
// y no lleva esquema ni dominio.
func validateIrisPath(p string) error {
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%q debe empezar por '/'", p)
	}
	if strings.Contains(p, "//") {
		return fmt.Errorf("%q no puede contener '//'", p)
	}
	if strings.Contains(p, `\`) {
		return fmt.Errorf("%q no puede contener '\\'", p)
	}
	for _, r := range p {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("%q no puede contener espacios ni caracteres de control", p)
		}
	}
	u, err := url.Parse(p)
	if err != nil {
		return fmt.Errorf("%q no es una ruta valida: %v", p, err)
	}
	if u.Scheme != "" || u.Host != "" || u.User != nil {
		return fmt.Errorf("%q no puede llevar esquema ni dominio", p)
	}
	return nil
}

// normalizeAndValidateLevels acepta solo las claves "A", "C" y "D", rechaza patrones
// vacios (o que no designan ninguna ruta) y, solo en "A", patrones que abarcan todo el repo.
func normalizeAndValidateLevels(in map[string][]string) (map[string][]string, error) {
	out := make(map[string][]string, len(in))
	for _, key := range sortedLevelKeys(in) {
		switch key {
		case LevelA, LevelC, LevelD:
		default:
			return nil, fmt.Errorf("levels: clave %q no permitida (solo %q, %q o %q; %q es el resto y no se declara)", key, LevelA, LevelC, LevelD, LevelB)
		}
		pats := in[key]
		norm := make([]string, 0, len(pats))
		for i, raw := range pats {
			p := strings.TrimSpace(raw)
			if err := validateConfigPattern(p); err != nil {
				return nil, fmt.Errorf("levels.%s[%d]: %w", key, i, err)
			}
			if NormalizeCoverPath(p) == "" {
				return nil, fmt.Errorf("levels.%s[%d]: patron %q no designa ninguna ruta", key, i, raw)
			}
			if key == LevelA && coversWholeRepo(p) {
				return nil, fmt.Errorf("levels.%s[%d]: el patron %q abarca todo el repo y no se admite en el nivel %s", key, i, raw, LevelA)
			}
			norm = append(norm, p)
		}
		if len(norm) > 0 {
			out[key] = norm
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func sortedLevelKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// coversWholeRepo indica si un patron de covers_paths abarca todo el repo
// (todos sus segmentos son comodines: «*», «**», «**/*», «*/**»...).
func coversWholeRepo(pat string) bool {
	n := NormalizeCoverPath(pat)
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

func cloneLevels(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// cloneIris devuelve una copia profunda del bloque iris (nil si no hay), de modo
// que mutar el resultado nunca alcance a la configuración de origen.
func cloneIris(in *IrisConfig) *IrisConfig {
	if in == nil {
		return nil
	}
	out := IrisConfig{
		Server:              append([]string(nil), in.Server...),
		Ready:               in.Ready,
		StartTimeoutSeconds: in.StartTimeoutSeconds,
	}
	if in.Screens != nil {
		out.Screens = make([]IrisScreen, len(in.Screens))
		for i, s := range in.Screens {
			s.Files = append([]string(nil), s.Files...)
			out.Screens[i] = s
		}
	}
	if in.NoScreen != nil {
		out.NoScreen = make([]IrisNoScreen, len(in.NoScreen))
		for i, n := range in.NoScreen {
			n.Files = append([]string(nil), n.Files...)
			out.NoScreen[i] = n
		}
	}
	return &out
}

func validateConfigPattern(pat string) error {
	if pat == "" {
		return errors.New("patron vacio no permitido")
	}
	if strings.Contains(pat, "..") {
		return fmt.Errorf("traversal '..' no permitido en patron %q", pat)
	}
	return nil
}

// BCSX-R01: Niveles A–D desde la base

// LoadProjectConfigFromGit carga .blackfactory.json de forma inmutable desde un commit/ref de Git.
// Si ref esta vacio utiliza "HEAD". Si .blackfactory.json no existe en ese commit, devuelve
// ProjectConfig{}, nil. Nunca lee el archivo desde el arbol de trabajo en disco.
func LoadProjectConfigFromGit(repo, ref string) (ProjectConfig, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return ProjectConfig{}, errors.New("ruta de repositorio vacia")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "HEAD"
	}

	verifyCmd := exec.Command("git", "-C", repo, "rev-parse", "--verify", ref+"^{commit}")
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return ProjectConfig{}, fmt.Errorf("ref git invalido %q: %w (%s)", ref, err, strings.TrimSpace(string(out)))
	}

	objSpec := ref + ":.blackfactory.json"
	existsCmd := exec.Command("git", "-C", repo, "cat-file", "-e", objSpec)
	if out, err := existsCmd.CombinedOutput(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return ProjectConfig{}, nil
		}
		return ProjectConfig{}, fmt.Errorf("comprobando .blackfactory.json en %q: %w (%s)", ref, err, strings.TrimSpace(string(out)))
	}

	showCmd := exec.Command("git", "-C", repo, "show", objSpec)
	data, err := showCmd.Output()
	if err != nil {
		return ProjectConfig{}, fmt.Errorf("leyendo .blackfactory.json en %q: %w", ref, err)
	}
	return ParseProjectConfig(data)
}

// MergeProjectConfig aplica precedencia de overrides CLI sobre base (.blackfactory.json).
// Si ninguno define Maturity, fija MaturityProd ("prod"). Levels se toma siempre de base
// (el archivo) y nunca de overrides. Valida la configuracion resultante.
func MergeProjectConfig(base, overrides ProjectConfig) (ProjectConfig, error) {
	// FreeProviders, FreeReviewers, ApproverKeys, Bastion, ShortLane, Levels e Iris salen
	// siempre de la base: no hay override. Iris se copia en profundidad y el de overrides se ignora, para que
	// una rama no pueda activar, ampliar ni relajar las capturas de IRIS.
	merged := ProjectConfig{
		Maturity:      strings.TrimSpace(base.Maturity),
		Levels:        cloneLevels(base.Levels),
		FreeProviders: base.FreeProviders,
		FreeReviewers: base.FreeReviewers,
		ApproverKeys:  append([]string(nil), base.ApproverKeys...),
		Bastion:       base.Bastion,
		ShortLane:     base.ShortLane,
		Iris:          cloneIris(base.Iris),
	}
	if ov := strings.TrimSpace(overrides.Maturity); ov != "" {
		merged.Maturity = ov
	}
	if merged.Maturity == "" {
		merged.Maturity = MaturityProd
	}

	if len(overrides.Formatters) > 0 {
		merged.Formatters = append([]FormatterRule(nil), overrides.Formatters...)
	} else if len(base.Formatters) > 0 {
		merged.Formatters = append([]FormatterRule(nil), base.Formatters...)
	}

	if len(overrides.Sidecars) > 0 {
		merged.Sidecars = append([]string(nil), overrides.Sidecars...)
	} else if len(base.Sidecars) > 0 {
		merged.Sidecars = append([]string(nil), base.Sidecars...)
	}

	if len(overrides.IgnoreGenerated) > 0 {
		merged.IgnoreGenerated = append([]string(nil), overrides.IgnoreGenerated...)
	} else if len(base.IgnoreGenerated) > 0 {
		merged.IgnoreGenerated = append([]string(nil), base.IgnoreGenerated...)
	}

	return normalizeAndValidateProjectConfig(merged)
}

// ParseFormatterSpec parsea un flag CLI --format con formato ".ext1,.ext2:bin arg1 arg2".
func ParseFormatterSpec(spec string) (FormatterRule, error) {
	idx := strings.IndexByte(spec, ':')
	if idx <= 0 || idx >= len(spec)-1 {
		return FormatterRule{}, fmt.Errorf("especificacion de formateador invalida %q: debe tener formato '.ext1,.ext2:bin args'", spec)
	}

	extPart := spec[:idx]
	cmdPart := spec[idx+1:]

	rawExts := strings.Split(extPart, ",")
	exts := make([]string, 0, len(rawExts))
	for _, raw := range rawExts {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			exts = append(exts, trimmed)
		}
	}

	cmdFields := strings.Fields(cmdPart)
	return normalizeAndValidateFormatterRule(FormatterRule{
		Extensions: exts,
		Command:    cmdFields,
	})
}
