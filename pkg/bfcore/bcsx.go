package bfcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

const bcsxRegistryPath = "BCSX/reglas.json"

var bcsxRuleID = regexp.MustCompile(`^BCSX-R[0-9]{2}$`)

// BCSXRegistry representa el registro de reglas del núcleo BCSX.
type BCSXRegistry struct {
	Version int        `json:"version"`
	Reglas  []BCSXRule `json:"reglas"`
}

// BCSXRule vincula una regla con sus archivos y las pruebas que la cubren.
type BCSXRule struct {
	ID        string   `json:"id"`
	Nombre    string   `json:"nombre"`
	Enunciado string   `json:"enunciado"`
	Origen    string   `json:"origen"`
	Archivos  []string `json:"archivos"`
	Pruebas   []string `json:"pruebas"`
}

// ParseBCSXRegistry valida el formato del registro sin consultar el repositorio.
func ParseBCSXRegistry(raw []byte) (BCSXRegistry, error) {
	var reg BCSXRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		return BCSXRegistry{}, fmt.Errorf("leyendo %s: %w", bcsxRegistryPath, err)
	}
	if reg.Version != 1 {
		return BCSXRegistry{}, fmt.Errorf("%s: versión no admitida: %d", bcsxRegistryPath, reg.Version)
	}
	if reg.Reglas == nil {
		return BCSXRegistry{}, fmt.Errorf("%s: falta la lista de reglas", bcsxRegistryPath)
	}
	seen := make(map[string]bool, len(reg.Reglas))
	for i, r := range reg.Reglas {
		if !bcsxRuleID.MatchString(r.ID) {
			return BCSXRegistry{}, fmt.Errorf("%s: reglas[%d]: id inválido %q", bcsxRegistryPath, i, r.ID)
		}
		if seen[r.ID] {
			return BCSXRegistry{}, fmt.Errorf("%s: id duplicado %s", bcsxRegistryPath, r.ID)
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.Nombre) == "" || strings.TrimSpace(r.Enunciado) == "" || strings.TrimSpace(r.Origen) == "" {
			return BCSXRegistry{}, fmt.Errorf("%s: %s requiere nombre, enunciado y origen", bcsxRegistryPath, r.ID)
		}
		if len(r.Archivos) == 0 || len(r.Pruebas) == 0 {
			return BCSXRegistry{}, fmt.Errorf("%s: %s requiere archivos y pruebas", bcsxRegistryPath, r.ID)
		}
		for _, file := range r.Archivos {
			if strings.TrimSpace(file) == "" || !fs.ValidPath(file) || file == "." || file == bcsxRegistryPath {
				return BCSXRegistry{}, fmt.Errorf("%s: %s: archivo inválido %q", bcsxRegistryPath, r.ID, file)
			}
		}
		for _, test := range r.Pruebas {
			if strings.TrimSpace(test) == "" {
				return BCSXRegistry{}, fmt.Errorf("%s: %s: nombre de prueba vacío", bcsxRegistryPath, r.ID)
			}
		}
	}
	return reg, nil
}

// LoadBCSXRegistryFromGit lee el registro del commit indicado (HEAD por defecto).
// Solo la ausencia del archivo en ese commit da un registro vacío sin error.
func LoadBCSXRegistryFromGit(repo, ref string) (BCSXRegistry, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return BCSXRegistry{}, errors.New("ruta de repositorio vacía")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "HEAD"
	}
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		return BCSXRegistry{}, fmt.Errorf("ref git inválida %q: %w", ref, err)
	}
	commit := strings.TrimSpace(string(out))

	// ls-tree distingue una ruta ausente de un fallo al leer el árbol.
	entry, err := exec.Command("git", "-C", repo, "ls-tree", "--full-tree", "--name-only", commit, "--", bcsxRegistryPath).Output()
	if err != nil {
		return BCSXRegistry{}, fmt.Errorf("comprobando %s en %q: %w", bcsxRegistryPath, ref, err)
	}
	if len(entry) == 0 {
		return BCSXRegistry{}, nil
	}
	raw, err := exec.Command("git", "-C", repo, "cat-file", "blob", commit+":"+bcsxRegistryPath).Output()
	if err != nil {
		return BCSXRegistry{}, fmt.Errorf("leyendo %s en %q: %w", bcsxRegistryPath, ref, err)
	}
	return ParseBCSXRegistry(raw)
}

// BCSX-R17: Guardia del núcleo

// BCSXGuard devuelve, sin duplicados y en orden, los archivos de reglas
// modificados sin actualizar el registro en el mismo cambio.
func BCSXGuard(reg BCSXRegistry, changedFiles []string) []string {
	if len(reg.Reglas) == 0 || slices.Contains(changedFiles, bcsxRegistryPath) {
		return nil
	}
	files := make(map[string]bool)
	for _, rule := range reg.Reglas {
		for _, file := range rule.Archivos {
			files[file] = true
		}
	}
	var hits []string
	for _, file := range changedFiles {
		if files[file] {
			hits = append(hits, file)
			delete(files, file)
		}
	}
	slices.Sort(hits)
	return hits
}
