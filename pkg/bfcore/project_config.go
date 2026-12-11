package bfcore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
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
}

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

	if len(r.Command) == 0 {
		return FormatterRule{}, errors.New("regla de formateador invalida: command no puede estar vacio")
	}

	cmd0 := strings.TrimSpace(r.Command[0])
	if cmd0 == "" {
		return FormatterRule{}, errors.New("regla de formateador invalida: command[0] no puede estar vacio")
	}
	if strings.ContainsAny(r.Command[0], " \t\r\n") {
		return FormatterRule{}, fmt.Errorf("regla de formateador invalida: command[0] %q no puede contener espacios", r.Command[0])
	}
	if strings.ContainsAny(cmd0, "/\\") {
		return FormatterRule{}, fmt.Errorf("regla de formateador invalida: command[0] %q no puede contener rutas con '/' o '\\'", cmd0)
	}

	baseBin := strings.TrimSuffix(strings.ToLower(cmd0), ".exe")
	if forbiddenShellInterpreters[baseBin] {
		return FormatterRule{}, fmt.Errorf("regla de formateador invalida: interprete de shell prohibido %q", cmd0)
	}

	normCmd := make([]string, len(r.Command))
	normCmd[0] = cmd0
	copy(normCmd[1:], r.Command[1:])

	return FormatterRule{
		Extensions: normExts,
		Command:    normCmd,
	}, nil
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
		Maturity: strings.TrimSpace(cfg.Maturity),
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

	return out, nil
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
// Si ninguno define Maturity, fija MaturityProd ("prod"). Valida la configuracion resultante.
func MergeProjectConfig(base, overrides ProjectConfig) (ProjectConfig, error) {
	merged := ProjectConfig{
		Maturity: strings.TrimSpace(base.Maturity),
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
