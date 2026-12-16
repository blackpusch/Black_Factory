package optics

import (
	"math"
	"sort"
)

// GridEdge es un borde de nodo fuera de la retícula.
type GridEdge struct {
	ID    string  `json:"id"`
	Edge  string  `json:"edge"`  // left, top, right o bottom
	Value float64 `json:"value"` // posición en px lógicos
	Dev   float64 `json:"dev"`   // distancia al múltiplo de la base más cercano, px lógicos
}

// NearMiss es una casi-alineación: dos hermanos cuyos bordes o centros
// difieren en poco más de 0 (en px lógicos).
type NearMiss struct {
	A     string  `json:"a"`
	B     string  `json:"b"`
	Edge  string  `json:"edge"` // left, right, top, bottom, center-x o center-y
	Delta float64 `json:"delta"`
}

// GridResult resume la retícula de una captura.
type GridResult struct {
	Base       int        `json:"base"`     // base de la retícula en px lógicos (4 u 8)
	Edges      int        `json:"edges"`    // bordes medidos
	OnGrid     int        `json:"on_grid"`  // bordes en la retícula
	Ratio      float64    `json:"ratio"`    // on_grid / edges
	Off        []GridEdge `json:"off_grid"` // bordes fuera, del mayor desvío al menor
	NearMisses []NearMiss `json:"near_misses"`
}

// Grid mide la retícula base (en px lógicos: los de screen.png entre
// meta.scale) sobre los bordes de las cajas de tree.json, y las
// casi-alineaciones entre hermanos de hasta tol px lógicos.
func Grid(c *Capture, base int, tol float64) GridResult {
	s := c.Meta.Scale
	r := GridResult{Base: base, Off: []GridEdge{}, NearMisses: []NearMiss{}}
	for _, n := range c.Nodes {
		b := n.Box
		for _, e := range []struct {
			name string
			v    int
		}{{"left", b[0]}, {"top", b[1]}, {"right", b[0] + b[2]}, {"bottom", b[1] + b[3]}} {
			r.Edges++
			v := float64(e.v) / s
			off := math.Mod(v, float64(base))
			if off < 0 {
				off += float64(base)
			}
			dev := math.Min(off, float64(base)-off)
			// Dentro de medio píxel de pantalla cuenta como en la retícula.
			if dev*s < 0.5 {
				r.OnGrid++
				continue
			}
			r.Off = append(r.Off, GridEdge{n.ID, e.name, round(v, 2), round(dev, 2)})
		}
	}
	if r.Edges > 0 {
		r.Ratio = round(float64(r.OnGrid)/float64(r.Edges), 4)
	}
	sort.SliceStable(r.Off, func(i, j int) bool { return r.Off[i].Dev > r.Off[j].Dev })

	for _, group := range siblings(c.Nodes) {
		for i := 0; i < len(group); i++ {
			for j := i + 1; j < len(group); j++ {
				a, b := group[i].Box, group[j].Box
				for _, e := range []struct {
					name string
					d    float64
				}{
					{"left", float64(a[0] - b[0])},
					{"right", float64(a[0] + a[2] - b[0] - b[2])},
					{"top", float64(a[1] - b[1])},
					{"bottom", float64(a[1] + a[3] - b[1] - b[3])},
					{"center-x", float64(2*a[0]+a[2]-2*b[0]-b[2]) / 2},
					{"center-y", float64(2*a[1]+a[3]-2*b[1]-b[3]) / 2},
				} {
					if d := math.Abs(e.d) / s; d*s >= 0.5 && d <= tol {
						r.NearMisses = append(r.NearMisses, NearMiss{group[i].ID, group[j].ID, e.name, round(d, 2)})
					}
				}
			}
		}
	}
	return r
}

// siblings agrupa los nodos por padre, en el orden de tree.json.
func siblings(nodes []Node) [][]Node {
	idx := map[string]int{}
	var groups [][]Node
	for _, n := range nodes {
		p := ""
		if n.Parent != nil {
			p = *n.Parent
		}
		i, ok := idx[p]
		if !ok {
			i = len(groups)
			idx[p] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], n)
	}
	return groups
}
