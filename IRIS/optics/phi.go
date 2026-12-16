package optics

import (
	"fmt"
	"math"
	"sort"
)

// Phi es la proporción áurea.
const Phi = 1.618033988749895

// Ratio es una proporción medida y su distancia relativa a φ.
type Ratio struct {
	ID    string  `json:"id"`
	Kind  string  `json:"kind"` // aspect, split-x, split-y, type-scale o mass-void
	Value float64 `json:"value"`
	Err   float64 `json:"err"` // |value − φ| / φ
}

// PhiResult agrupa las proporciones de una captura. φ es una métrica entre
// varias: aquí solo se mide; el umbral lo fija el perfil de dominio.
type PhiResult struct {
	Aspects   []Ratio            `json:"aspects"`
	Splits    []Ratio            `json:"splits"`
	TypeScale []Ratio            `json:"type_scale"`
	MassVoid  *Ratio             `json:"mass_void"`
	MeanErr   map[string]float64 `json:"mean_err"`
}

func ratio(id, kind string, a, b float64) Ratio {
	v := math.Max(a, b) / math.Min(a, b)
	return Ratio{id, kind, round(v, 4), round(math.Abs(v-Phi)/Phi, 4)}
}

// PhiMetrics mide:
//   - aspect: lado mayor / lado menor de cada contenedor, región, imagen, botón o gráfico;
//   - split-x / split-y: cómo divide un padre con exactamente dos hijos el
//     espacio (anchos si van lado a lado, altos si van apilados);
//   - type-scale: razón entre tamaños de letra consecutivos (font_px);
//   - mass-void: píxeles de fondo / píxeles de tinta de toda la pantalla.
func PhiMetrics(c *Capture) PhiResult {
	r := PhiResult{Aspects: []Ratio{}, Splits: []Ratio{}, TypeScale: []Ratio{}, MeanErr: map[string]float64{}}
	children := map[string][]Node{}
	fonts := map[float64]bool{}
	for _, n := range c.Nodes {
		switch n.Role {
		case "container", "region", "image", "button", "graphic":
			r.Aspects = append(r.Aspects, ratio(n.ID, "aspect", float64(n.Box[2]), float64(n.Box[3])))
		}
		if n.Parent != nil {
			children[*n.Parent] = append(children[*n.Parent], n)
		}
		if n.FontPx > 0 {
			fonts[math.Round(n.FontPx*2)/2] = true
		}
	}
	parents := make([]string, 0, len(children))
	for p := range children {
		parents = append(parents, p)
	}
	sort.Strings(parents)
	for _, p := range parents {
		ch := children[p]
		if len(ch) != 2 {
			continue
		}
		a, b := ch[0].Box, ch[1].Box
		switch {
		case a[0]+a[2] <= b[0] || b[0]+b[2] <= a[0]:
			r.Splits = append(r.Splits, ratio(p, "split-x", float64(a[2]), float64(b[2])))
		case a[1]+a[3] <= b[1] || b[1]+b[3] <= a[1]:
			r.Splits = append(r.Splits, ratio(p, "split-y", float64(a[3]), float64(b[3])))
		}
	}
	sizes := make([]float64, 0, len(fonts))
	for f := range fonts {
		sizes = append(sizes, f)
	}
	sort.Float64s(sizes)
	for i := 1; i < len(sizes); i++ {
		r.TypeScale = append(r.TypeScale, ratio(fmt.Sprintf("%g→%g", sizes[i-1], sizes[i]), "type-scale", sizes[i-1], sizes[i]))
	}
	if mass, void := massVoid(c.Image); mass > 0 && void > 0 {
		mv := ratio("screen", "mass-void", float64(void), float64(mass))
		mv.Value = round(float64(void)/float64(mass), 4) // conserva el sentido vacío/masa
		mv.Err = round(math.Abs(mv.Value-Phi)/Phi, 4)
		r.MassVoid = &mv
	}
	for kind, list := range map[string][]Ratio{"aspect": r.Aspects, "split": r.Splits, "type-scale": r.TypeScale} {
		if len(list) == 0 {
			continue
		}
		s := 0.0
		for _, x := range list {
			s += x.Err
		}
		r.MeanErr[kind] = round(s/float64(len(list)), 4)
	}
	return r
}

// massVoid cuenta píxeles de tinta (distintos del color dominante) y de fondo.
func massVoid(im *RGB) (mass, void int) {
	counts := map[uint32]int{}
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			counts[im.At(x, y)]++
		}
	}
	bg := mode(counts)
	for c, n := range counts {
		if Dist(c, bg) > InkThreshold {
			mass += n
		} else {
			void += n
		}
	}
	return mass, void
}
