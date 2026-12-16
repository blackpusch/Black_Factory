package optics

import (
	"fmt"
	"math"
	"sort"
)

// DNAFormat identifica visual_dna.json.
const DNAFormat = "iris-visual-dna/1"

// DNA es la huella de las pantallas maestras aprobadas: paleta en OKLab,
// escala de espaciado y tamaños de letra. Vive en el repo del proyecto.
type DNA struct {
	Format  string             `json:"format"`
	Sources []string           `json:"sources"` // superficies de las capturas maestras
	Palette map[string]float64 `json:"palette"` // celda OKLab → fracción de píxeles
	Spacing map[string]int     `json:"spacing"` // separación o margen en px lógicos → veces
	FontPx  []float64          `json:"font_px"`
}

// Celdas OKLab: L en 10 tramos de [0, 1]; a y b en 8 tramos de [−0.4, 0.4].
func labCell(c uint32) string {
	l, a, b := OKLab(c)
	bin := func(v, lo, hi float64, n int) int {
		i := int(math.Floor((v - lo) / (hi - lo) * float64(n)))
		return min(max(i, 0), n-1)
	}
	return fmt.Sprintf("L%d a%d b%d", bin(l, 0, 1, 10), bin(a, -0.4, 0.4, 8), bin(b, -0.4, 0.4, 8))
}

// minCell es la fracción mínima para que una celda entre en la paleta.
const minCell = 0.001

func palette(im *RGB) map[string]float64 {
	counts := map[uint32]int{}
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			counts[im.At(x, y)]++
		}
	}
	cells := map[string]float64{}
	total := float64(im.W * im.H)
	for c, n := range counts {
		cells[labCell(c)] += float64(n) / total
	}
	return cells
}

// spacing mide en px lógicos la separación entre hermanos vecinos (lado a lado
// o apilados) y el margen de cada hijo respecto de su padre (izquierda, arriba).
func spacing(c *Capture) map[int]int {
	s := c.Meta.Scale
	out := map[int]int{}
	add := func(px int) {
		if px >= 0 {
			out[int(math.Round(float64(px)/s))]++
		}
	}
	byID := map[string]Node{}
	for _, n := range c.Nodes {
		byID[n.ID] = n
	}
	for _, g := range siblings(c.Nodes) {
		for i, a := range g {
			right, below := math.MaxInt, math.MaxInt
			for j, b := range g {
				if i == j {
					continue
				}
				A, B := a.Box, b.Box
				if overlap(A[1], A[3], B[1], B[3]) && B[0] >= A[0]+A[2] {
					right = min(right, B[0]-A[0]-A[2])
				}
				if overlap(A[0], A[2], B[0], B[2]) && B[1] >= A[1]+A[3] {
					below = min(below, B[1]-A[1]-A[3])
				}
			}
			if right != math.MaxInt {
				add(right)
			}
			if below != math.MaxInt {
				add(below)
			}
			if a.Parent != nil {
				if p, ok := byID[*a.Parent]; ok {
					add(a.Box[0] - p.Box[0])
					add(a.Box[1] - p.Box[1])
				}
			}
		}
	}
	return out
}

func overlap(a0, aw, b0, bw int) bool { return a0 < b0+bw && b0 < a0+aw }

// BuildDNA crea la huella a partir de una o más capturas maestras.
func BuildDNA(caps []*Capture) DNA {
	d := DNA{Format: DNAFormat, Sources: []string{}, Palette: map[string]float64{}, Spacing: map[string]int{}, FontPx: []float64{}}
	fonts := map[float64]bool{}
	for _, c := range caps {
		d.Sources = append(d.Sources, c.Meta.Surface)
		for k, v := range palette(c.Image) {
			d.Palette[k] += v / float64(len(caps))
		}
		for k, v := range spacing(c) {
			d.Spacing[fmt.Sprint(k)] += v
		}
		for _, n := range c.Nodes {
			if n.FontPx > 0 {
				fonts[math.Round(n.FontPx*2)/2] = true
			}
		}
	}
	for k, v := range d.Palette {
		if v < minCell {
			delete(d.Palette, k)
		} else {
			d.Palette[k] = round(v, 4)
		}
	}
	for f := range fonts {
		d.FontPx = append(d.FontPx, f)
	}
	sort.Float64s(d.FontPx)
	return d
}

// DNACompare dice cuánto se aparta una captura de la huella.
type DNACompare struct {
	PaletteDistance float64   `json:"palette_distance"` // variación total entre paletas, 0 a 1
	NewColors       []string  `json:"new_colors"`       // celdas con ≥ 1 % que la huella no tiene
	NewSpacing      []int     `json:"new_spacing"`      // separaciones que la huella no usa
	NewFontPx       []float64 `json:"new_font_px"`      // tamaños de letra que la huella no usa
}

// CompareDNA compara una captura con la huella.
func CompareDNA(d DNA, c *Capture) (DNACompare, error) {
	if d.Format != DNAFormat {
		return DNACompare{}, fmt.Errorf("visual_dna: formato %q, se esperaba %s", d.Format, DNAFormat)
	}
	r := DNACompare{NewColors: []string{}, NewSpacing: []int{}, NewFontPx: []float64{}}
	p := palette(c.Image)
	keys := map[string]bool{}
	for k := range p {
		keys[k] = true
	}
	for k := range d.Palette {
		keys[k] = true
	}
	tv := 0.0
	for k := range keys {
		tv += math.Abs(p[k] - d.Palette[k])
		if p[k] >= 0.01 && d.Palette[k] == 0 {
			r.NewColors = append(r.NewColors, k)
		}
	}
	r.PaletteDistance = round(tv/2, 4)
	sort.Strings(r.NewColors)
	for k := range spacing(c) {
		if _, ok := d.Spacing[fmt.Sprint(k)]; !ok {
			r.NewSpacing = append(r.NewSpacing, k)
		}
	}
	sort.Ints(r.NewSpacing)
	known := map[float64]bool{}
	for _, f := range d.FontPx {
		known[f] = true
	}
	seen := map[float64]bool{}
	for _, n := range c.Nodes {
		if f := math.Round(n.FontPx*2) / 2; n.FontPx > 0 && !known[f] && !seen[f] {
			seen[f] = true
			r.NewFontPx = append(r.NewFontPx, f)
		}
	}
	sort.Float64s(r.NewFontPx)
	return r, nil
}
