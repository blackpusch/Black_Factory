package bfcore

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const maxSuggestedEntries = 15

var allowedExtensionlessFiles = map[string]bool{
	"Makefile":      true,
	"Dockerfile":    true,
	"Containerfile": true,
	"Jenkinsfile":   true,
	"Procfile":      true,
	"Justfile":      true,
	"Vagrantfile":   true,
	"LICENSE":       true,
	"NOTICE":        true,
}

// RepoPathIssue describe una ruta invalida de covers_paths respecto al arbol real del repositorio.
type RepoPathIssue struct {
	Path       string   `json:"path"`
	Reason     string   `json:"reason"`
	NearestDir string   `json:"nearest_dir,omitempty"`
	Available  []string `json:"available,omitempty"`
	// Hint explica cómo corregir la ruta cuando no basta con elegir una existente.
	Hint string `json:"hint,omitempty"`
}

// String formatea el problema con su ruta, motivo y sugerencias de entradas reales si existen.
func (i RepoPathIssue) String() string {
	var b strings.Builder
	b.WriteString(i.Reason)
	if i.NearestDir != "" && len(i.Available) > 0 {
		dirLabel := i.NearestDir
		if dirLabel == "." {
			b.WriteString("; en la raiz del repositorio existen: ")
		} else {
			b.WriteString(fmt.Sprintf("; bajo «%s» existen: ", dirLabel))
		}
		b.WriteString(strings.Join(i.Available, ", "))
	}
	if i.Hint != "" {
		b.WriteString("; ")
		b.WriteString(i.Hint)
	}
	return b.String()
}

// FormatRepoPathIssues formatea multiples RepoPathIssue en un bloque legible para feedback o error.
func FormatRepoPathIssues(issues []RepoPathIssue) string {
	if len(issues) == 0 {
		return ""
	}
	lines := make([]string, len(issues))
	for idx, issue := range issues {
		lines[idx] = "- " + issue.String()
	}
	return strings.Join(lines, "\n")
}

// ValidateRepoCoverPaths valida deterministamente las rutas de covers_paths contra repoRoot.
func ValidateRepoCoverPaths(repoRoot string, paths []string) []RepoPathIssue {
	if len(paths) == 0 {
		return nil
	}

	var issues []RepoPathIssue
	for _, rawPath := range paths {
		if issue, ok := validateSingleCoverPath(repoRoot, rawPath); !ok {
			issues = append(issues, issue)
		}
	}
	return issues
}

func validateSingleCoverPath(repoRoot, rawPath string) (RepoPathIssue, bool) {
	isExplicitDir := strings.HasSuffix(strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/"), "/")

	clean, rejectReason := SanitizeRelativePaths([]string{rawPath}, repoRoot, PathSanitizeOpts{
		AllowDir:       true,
		SplitCommas:    false,
		FoldCaseDedupe: false,
	})
	if rejectReason != "" || len(clean) != 1 {
		reason := fmt.Sprintf("ruta «%s» invalida (%s)", rawPath, rejectReason)
		if rejectReason == "G4_personal_path_in_affected_paths" {
			reason = fmt.Sprintf("ruta «%s» rechazada por contener ruta personal (G4)", rawPath)
		}
		return RepoPathIssue{
			Path:   rawPath,
			Reason: reason,
		}, false
	}

	norm := clean[0]
	trimmed := strings.TrimSuffix(norm, "/")
	absPath := filepath.Join(repoRoot, filepath.FromSlash(trimmed))

	if err := CheckNoReparseChain(repoRoot, absPath); err != nil {
		return RepoPathIssue{
			Path:   rawPath,
			Reason: fmt.Sprintf("ruta «%s» rechazada por symlink o reparse point: %v", norm, err),
		}, false
	}

	info, err := os.Lstat(absPath)
	if err == nil {
		if isExplicitDir && !info.IsDir() {
			return RepoPathIssue{
				Path:   rawPath,
				Reason: fmt.Sprintf("«%s» termina en barra pero en el repositorio es un archivo", norm),
			}, false
		}
		return RepoPathIssue{}, true
	}

	if !errors.Is(err, os.ErrNotExist) {
		return RepoPathIssue{
			Path:   rawPath,
			Reason: fmt.Sprintf("error inspeccionando «%s»: %v", norm, err),
		}, false
	}

	// Caso A: directorio explicito inexistente. Se rechaza (atrapa directorios
	// inventados como «client/tests/»), pero si su padre existe puede ser un
	// paquete nuevo: el aviso indica cómo expresarlo (archivos con extensión).
	if isExplicitDir {
		issue := buildMissingPathIssue(repoRoot, rawPath, norm, trimmed)
		if parent := path.Dir(trimmed); parent != "" {
			pAbs := repoRoot
			if parent != "." {
				pAbs = filepath.Join(repoRoot, filepath.FromSlash(parent))
			}
			if pInfo, pErr := os.Lstat(pAbs); pErr == nil && pInfo.IsDir() {
				issue.Hint = fmt.Sprintf("si es un directorio nuevo, lista sus archivos nuevos con extensión (por ejemplo «%s/archivo.ext»), no el directorio", trimmed)
			}
		}
		return issue, false
	}

	// Caso B: ruta sin barra final y sin extension (salvo nombres estandar sin extension).
	base := path.Base(trimmed)
	if path.Ext(base) == "" && !allowedExtensionlessFiles[base] {
		return buildMissingPathIssue(repoRoot, rawPath, norm, trimmed), false
	}

	// Caso C: archivo nuevo con extension o nombre estandar permitido.
	parent := path.Dir(trimmed)
	if parent == "." {
		return RepoPathIssue{}, true
	}

	parentAbs := filepath.Join(repoRoot, filepath.FromSlash(parent))
	pInfo, pErr := os.Lstat(parentAbs)
	if pErr == nil {
		if pInfo.IsDir() {
			return RepoPathIssue{}, true
		}
		return RepoPathIssue{
			Path:   rawPath,
			Reason: fmt.Sprintf("«%s» no puede crearse porque «%s/» es un archivo existente en el repositorio", norm, parent),
		}, false
	}

	if errors.Is(pErr, os.ErrNotExist) {
		grandparent := path.Dir(parent)
		if grandparent != "." {
			gpAbs := filepath.Join(repoRoot, filepath.FromSlash(grandparent))
			if gpInfo, gpErr := os.Lstat(gpAbs); gpErr == nil && gpInfo.IsDir() {
				return RepoPathIssue{}, true
			}
		}
	}

	return buildMissingPathIssue(repoRoot, rawPath, norm, trimmed), false
}

func buildMissingPathIssue(repoRoot, rawPath, displayPath, trimmed string) RepoPathIssue {
	nearestDir, available := nearestExistingDirEntries(repoRoot, trimmed)
	return RepoPathIssue{
		Path:       rawPath,
		Reason:     fmt.Sprintf("«%s» no existe en el repositorio", displayPath),
		NearestDir: nearestDir,
		Available:  available,
	}
}

func nearestExistingDirEntries(repoRoot, trimmed string) (string, []string) {
	cur := path.Dir(trimmed)
	for cur != "" {
		abs := repoRoot
		if cur != "." {
			abs = filepath.Join(repoRoot, filepath.FromSlash(cur))
		}
		fi, err := os.Lstat(abs)
		if err == nil && fi.IsDir() {
			entries, readErr := os.ReadDir(abs)
			if readErr != nil {
				return formatDirLabel(cur), nil
			}
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() {
					name += "/"
				}
				names = append(names, name)
			}
			sort.Strings(names)
			if len(names) > maxSuggestedEntries {
				names = names[:maxSuggestedEntries]
			}
			return formatDirLabel(cur), names
		}
		if cur == "." {
			break
		}
		cur = path.Dir(cur)
	}
	return "", nil
}

func formatDirLabel(dir string) string {
	if dir == "." {
		return "."
	}
	return dir + "/"
}
