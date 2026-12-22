package bfcore

import (
	"bytes"
	"context"
	_ "embed" // reglas de opengrep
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
)

// BCSX-R19: Escáneres de BASTION en el diff

// Versiones fijas de las herramientas de BASTION (BASTION/instalar.sh las
// instala con su SHA-256). Otra versión es un error: el resultado debe ser
// reproducible entre el paquete de revisión y el gate.
var BastionVersions = map[string]string{"gitleaks": "8.30.1", "opengrep": "2.1.0", "trivy": "0.77.0"}

//go:embed bastion/opengrep.yaml
var bastionRules []byte

// BastionTimeout limita cada herramienta.
const BastionTimeout = 5 * time.Minute

// BastionFinding es un hallazgo de una herramienta de BASTION. Nunca incluye
// el valor de un secreto.
type BastionFinding struct {
	Tool        string `json:"tool"`
	Rule        string `json:"rule"`
	File        string `json:"file"`
	Line        int    `json:"line,omitempty"`
	Severity    string `json:"severity"`
	Grave       bool   `json:"grave"` // motivo de HITL en el gate
	Preexisting bool   `json:"preexisting,omitempty"`
	Message     string `json:"message"`
}

// BastionBinDir es donde se buscan las herramientas: $BF_BASTION_BIN o
// ~/.blackfactory/bastion/bin.
func BastionBinDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("BF_BASTION_BIN")); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".blackfactory", "bastion", "bin"), nil
}

var versionRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// RunBastion escanea los archivos cambiados (rutas relativas al worktree,
// con su contenido actual) con gitleaks, opengrep y trivy, sin red. Falla si
// falta una herramienta o su versión no es la fijada (fallo cerrado).
func RunBastion(ctx context.Context, worktree string, files []string) ([]BastionFinding, error) {
	bin, err := BastionBinDir()
	if err != nil {
		return nil, err
	}
	tools := map[string]string{}
	for name, want := range BastionVersions {
		path := filepath.Join(bin, name)
		out, err := runTool(ctx, path, "--version")
		if name == "gitleaks" && err != nil {
			out, err = runTool(ctx, path, "version")
		}
		if err != nil {
			return nil, fmt.Errorf("BASTION: falta %s %s en %s (instálalo con BASTION/instalar.sh): %w", name, want, bin, err)
		}
		if got := versionRe.FindString(string(out)); got != want {
			return nil, fmt.Errorf("BASTION: %s es la versión %q y se exige %s (BASTION/instalar.sh)", name, got, want)
		}
		tools[name] = path
	}
	// Copia aislada de los archivos cambiados: solo eso se escanea.
	scan, err := os.MkdirTemp("", "bf-bastion-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scan)
	src := filepath.Join(scan, "src")
	n := 0
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(f)))
		if errors.Is(err, os.ErrNotExist) {
			continue // borrado en la tarea
		}
		if err != nil {
			return nil, fmt.Errorf("BASTION: %s: %w", f, err)
		}
		dst := filepath.Join(src, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return nil, err
		}
		n++
	}
	if n == 0 {
		return []BastionFinding{}, nil
	}
	rules := filepath.Join(scan, "opengrep.yaml")
	if err := os.WriteFile(rules, bastionRules, 0o644); err != nil {
		return nil, err
	}
	var all []BastionFinding

	report := filepath.Join(scan, "gitleaks.json")
	if _, err := runTool(ctx, tools["gitleaks"], "dir", src, "--no-banner", "--redact", "--exit-code", "0",
		"--report-format", "json", "--report-path", report); err != nil {
		return nil, fmt.Errorf("BASTION: gitleaks: %w", err)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		return nil, fmt.Errorf("BASTION: gitleaks sin informe: %w", err)
	}
	f, err := ParseGitleaks(raw, src)
	if err != nil {
		return nil, err
	}
	all = append(all, f...)

	// opengrep no tiene telemetría ni comprobación de versión: las opciones
	// --metrics y --disable-version-check de semgrep no existen y lo hacen
	// fallar (comprobado con opengrep 2.1.0).
	out, err := runTool(ctx, tools["opengrep"], "scan", "--json", "--quiet", "--config", rules, src)
	if err != nil {
		return nil, fmt.Errorf("BASTION: opengrep: %w", err)
	}
	if f, err = ParseOpengrep(out, src); err != nil {
		return nil, err
	}
	all = append(all, f...)

	cache := filepath.Join(bin, "..", "trivy-cache")
	out, err = runTool(ctx, tools["trivy"], "fs", "--quiet", "--format", "json", "--scanners", "vuln,misconfig",
		"--skip-db-update", "--skip-java-db-update", "--skip-check-update", "--offline-scan", "--cache-dir", cache, src)
	if err != nil {
		return nil, fmt.Errorf("BASTION: trivy (¿base de datos descargada? BASTION/instalar.sh): %w", err)
	}
	if f, err = ParseTrivy(out); err != nil {
		return nil, err
	}
	all = append(all, f...)
	SortBastion(all)
	return all, nil
}

// RunBastionDiff compara los hallazgos actuales con los del commit base.
// Cada aparición en la base cubre una sola aparición actual, salvo secretos,
// que siempre conservan la gravedad que les asigna ParseGitleaks.
func RunBastionDiff(ctx context.Context, worktree, baseCommit string, files []string) ([]BastionFinding, error) {
	for _, file := range files {
		if !filepath.IsLocal(file) {
			return nil, fmt.Errorf("BASTION: ruta no local %q", file)
		}
	}
	current, err := RunBastion(ctx, worktree, files)
	baseCommit = strings.TrimSpace(baseCommit)
	if err != nil || len(current) == 0 || baseCommit == "" {
		return current, err
	}

	dir, err := os.MkdirTemp("", "bf-bastion-base-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// Solo se materializan rutas de entrada, nunca rutas arbitrarias del informe.
	wanted := make(map[string]bool)
	for _, f := range current {
		wanted[f.File] = true
	}
	var paths []string
	for _, file := range files {
		path := filepath.ToSlash(filepath.Clean(file))
		if wanted[path] {
			paths = append(paths, path)
			delete(wanted, path)
		}
	}
	baseFiles, err := copyBastionBase(ctx, worktree, baseCommit, dir, paths)
	if err != nil {
		return nil, err
	}
	if len(baseFiles) == 0 {
		return current, nil
	}
	base, err := RunBastion(ctx, dir, baseFiles)
	if err != nil {
		return nil, err
	}

	// Solo se leen rutas de entrada que también existen en la base.
	inBase := make(map[string]bool, len(baseFiles))
	for _, file := range baseFiles {
		inBase[file] = true
	}
	// SortBastion agrupa los hallazgos por archivo. Basta conservar el último.
	var cachedPath string
	var lines [][]byte
	type fingerprint struct{ tool, rule, file, message, lineText string }
	key := func(root string, f BastionFinding) (fingerprint, error) {
		k := fingerprint{tool: f.Tool, rule: f.Rule, file: f.File}
		if f.Tool == "opengrep" || f.Tool == "gitleaks" {
			k.message = f.Message // los parsers ya normalizan los espacios con clip
		}
		if f.Tool == "opengrep" && f.Line > 0 && inBase[f.File] {
			path := filepath.Join(root, filepath.FromSlash(f.File))
			if path != cachedPath {
				data, err := os.ReadFile(path)
				if err != nil {
					return fingerprint{}, fmt.Errorf("BASTION: leyendo %s: %w", f.File, err)
				}
				lines = bytes.Split(data, []byte{'\n'})
				cachedPath = path
			}
			if f.Line <= len(lines) {
				k.lineText = clip(string(lines[f.Line-1]), 200)
			}
		}
		return k, nil
	}
	counts := make(map[fingerprint]int)
	for _, f := range base {
		k, err := key(dir, f)
		if err != nil {
			return nil, err
		}
		counts[k]++
	}
	for i, f := range current {
		k, err := key(worktree, f)
		if err != nil {
			return nil, err
		}
		if f.Tool != "gitleaks" && counts[k] > 0 {
			counts[k]--
			current[i].Preexisting = true
			current[i].Grave = false
		}
	}
	return current, nil
}

func copyBastionBase(ctx context.Context, worktree, baseCommit, dir string, paths []string) ([]string, error) {
	git := func(args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"-C", worktree}, args...)...)
	}
	// Fija el commit antes de distinguir archivos nuevos de una base inválida.
	out, err := git("rev-parse", "--verify", "--end-of-options", baseCommit+"^{commit}").Output()
	if err != nil {
		return nil, fmt.Errorf("BASTION: commit base inválido %q: %w", baseCommit, err)
	}
	commit := strings.TrimSpace(string(out))
	var copied []string
	for _, path := range paths {
		obj := commit + ":" + path
		if err := git("cat-file", "-e", "--", obj).Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && ctx.Err() == nil {
				continue // sin archivo en la base, todos sus hallazgos son nuevos
			}
			return nil, fmt.Errorf("BASTION: comprobando %s: %w", obj, err)
		}
		data, err := git("show", obj, "--").Output()
		if err != nil {
			return nil, fmt.Errorf("BASTION: leyendo %s: %w", obj, err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return nil, err
		}
		copied = append(copied, path)
	}
	return copied, nil
}

func runTool(ctx context.Context, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, BastionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "SEMGREP_SEND_METRICS=off", "TRIVY_NO_PROGRESS=true", "DO_NOT_TRACK=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, clip(strings.TrimSpace(stderr.String()), 300))
	}
	return out, nil
}

// rel convierte una ruta del escaneo en la ruta relativa al worktree.
func rel(src, p string) string {
	if r, err := filepath.Rel(src, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(p)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ParseGitleaks lee el informe JSON de gitleaks. Todo secreto es grave, y el
// valor nunca se copia.
func ParseGitleaks(raw []byte, src string) ([]BastionFinding, error) {
	var items []struct {
		RuleID      string
		File        string
		StartLine   int
		Description string
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("BASTION: informe de gitleaks ilegible: %w", err)
	}
	out := []BastionFinding{}
	for _, it := range items {
		out = append(out, BastionFinding{Tool: "gitleaks", Rule: it.RuleID, File: rel(src, it.File), Line: it.StartLine,
			Severity: "SECRET", Grave: true, Message: clip(it.Description, 200)})
	}
	return out, nil
}

// opengrepRuleID quita el prefijo que opengrep antepone al ID de la regla
// (la carpeta del archivo de reglas, con puntos: «var.folders….bastion.go.x»).
// Todas las reglas embebidas empiezan por «bastion.».
func opengrepRuleID(id string) string {
	if i := strings.LastIndex(id, ".bastion."); i >= 0 {
		return id[i+1:]
	}
	return id
}

// ParseOpengrep lee la salida JSON de opengrep: ERROR es grave.
func ParseOpengrep(raw []byte, src string) ([]BastionFinding, error) {
	var r struct {
		Results []struct {
			CheckID string `json:"check_id"`
			Path    string `json:"path"`
			Start   struct {
				Line int `json:"line"`
			} `json:"start"`
			Extra struct {
				Severity string `json:"severity"`
				Message  string `json:"message"`
			} `json:"extra"`
		} `json:"results"`
		Errors []struct {
			Message string `json:"message"`
			Level   string `json:"level"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("BASTION: salida de opengrep ilegible: %w", err)
	}
	for _, e := range r.Errors {
		if strings.EqualFold(e.Level, "error") {
			return nil, fmt.Errorf("BASTION: opengrep: %s", clip(e.Message, 300))
		}
	}
	out := []BastionFinding{}
	for _, it := range r.Results {
		sev := strings.ToUpper(it.Extra.Severity)
		out = append(out, BastionFinding{Tool: "opengrep", Rule: opengrepRuleID(it.CheckID), File: rel(src, it.Path), Line: it.Start.Line,
			Severity: sev, Grave: sev == "ERROR", Message: clip(it.Extra.Message, 200)})
	}
	return out, nil
}

// ParseTrivy lee la salida JSON de trivy fs: CRITICAL y HIGH son graves.
func ParseTrivy(raw []byte) ([]BastionFinding, error) {
	var r struct {
		Results []struct {
			Target          string
			Vulnerabilities []struct {
				VulnerabilityID  string
				PkgName          string
				InstalledVersion string
				Severity         string
				Title            string
			}
			Misconfigurations []struct {
				ID            string
				Severity      string
				Title         string
				CauseMetadata struct{ StartLine int }
			}
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("BASTION: salida de trivy ilegible: %w", err)
	}
	grave := func(s string) bool { return s == "CRITICAL" || s == "HIGH" }
	out := []BastionFinding{}
	for _, res := range r.Results {
		for _, v := range res.Vulnerabilities {
			sev := strings.ToUpper(v.Severity)
			out = append(out, BastionFinding{Tool: "trivy", Rule: v.VulnerabilityID, File: filepath.ToSlash(res.Target),
				Severity: sev, Grave: grave(sev), Message: clip(fmt.Sprintf("%s %s: %s", v.PkgName, v.InstalledVersion, v.Title), 200)})
		}
		for _, m := range res.Misconfigurations {
			sev := strings.ToUpper(m.Severity)
			out = append(out, BastionFinding{Tool: "trivy", Rule: m.ID, File: filepath.ToSlash(res.Target), Line: m.CauseMetadata.StartLine,
				Severity: sev, Grave: grave(sev), Message: clip(m.Title, 200)})
		}
	}
	return out, nil
}

// SortBastion ordena los hallazgos de forma estable.
func SortBastion(f []BastionFinding) {
	sort.SliceStable(f, func(i, j int) bool {
		a, b := f[i], f[j]
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})
}
