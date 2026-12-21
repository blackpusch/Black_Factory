package reviewers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"blackfactory/iris/optics"
)

// IrisMeasurement conserva las medidas de optics sin incluir la imagen ni el
// texto de los nodos. Name es la ruta relativa a iris ("." si es directa).
type IrisMeasurement struct {
	Name string             `json:"name"`
	Ink  []optics.InkNode   `json:"ink"`
	Grid optics.GridResult  `json:"grid"`
	Phi  optics.PhiResult   `json:"phi"`
	DNA  *optics.DNACompare `json:"dna,omitempty"`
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
		c, err := optics.LoadCapture(dir)
		if err != nil {
			return nil, fmt.Errorf("captura %q: %w", name, err)
		}
		// Misma retícula que iris-optics grid por defecto, en píxeles lógicos.
		m := IrisMeasurement{Name: name, Ink: optics.Ink(c), Grid: optics.Grid(c, 4, 2), Phi: optics.PhiMetrics(c)}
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

func writeIrisMD(b *strings.Builder, measurements []IrisMeasurement) {
	if len(measurements) == 0 {
		return
	}
	b.WriteString("\n## Medición óptica IRIS\n\n")
	for _, m := range measurements {
		var fill float64
		for _, n := range m.Ink {
			fill += n.Fill
		}
		fmt.Fprintf(b, "- Captura %q\n  - Ink · %d nodos", m.Name, len(m.Ink))
		if len(m.Ink) > 0 {
			fmt.Fprintf(b, ", fracción media de tinta %.4f", fill/float64(len(m.Ink)))
		}
		fmt.Fprintf(b, "\n  - Grid · %d/%d bordes en la retícula de %d px, %d casi-alineaciones\n",
			m.Grid.OnGrid, m.Grid.Edges, m.Grid.Base, len(m.Grid.NearMisses))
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
	}
}
