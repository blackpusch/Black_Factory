package optics

// InkNode es la tinta medida dentro de la caja de un nodo.
type InkNode struct {
	ID   string   `json:"id"`
	Role string   `json:"role"`
	Ink  *[4]int  `json:"ink"`       // caja mínima con toda la tinta, o null
	BG   string   `json:"bg"`        // color más frecuente del perímetro
	FG   *string  `json:"fg"`        // color más frecuente de la tinta
	LC   *float64 `json:"lc"`        // APCA de fg sobre bg
	Fill float64  `json:"ink_ratio"` // píxeles de tinta / área de la caja (peso óptico)
}

// InkThreshold es la diferencia por canal a partir de la cual un píxel es tinta.
const InkThreshold = 32

// inkRoles son los roles con tinta propia que mide Ink.
var inkRoles = map[string]bool{"text": true, "button": true, "image": true, "graphic": true}

// Ink mide, para cada nodo text, button, image o graphic, el fondo, la tinta,
// su color, el contraste APCA y el peso óptico (SPEC del banco de I2).
func Ink(c *Capture) []InkNode {
	im := c.Image
	out := []InkNode{}
	for _, n := range c.Nodes {
		if !inkRoles[n.Role] {
			continue
		}
		x0, y0 := max(n.Box[0], 0), max(n.Box[1], 0)
		x1, y1 := min(n.Box[0]+n.Box[2], im.W), min(n.Box[1]+n.Box[3], im.H)
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		per := map[uint32]int{}
		for x := x0; x < x1; x++ {
			per[im.At(x, y0)]++
			if y1-1 > y0 {
				per[im.At(x, y1-1)]++
			}
		}
		for y := y0 + 1; y < y1-1; y++ {
			per[im.At(x0, y)]++
			if x1-1 > x0 {
				per[im.At(x1-1, y)]++
			}
		}
		bg := mode(per)
		ic := map[uint32]int{}
		inkPx := 0
		mx0, my0, mx1, my1 := x1, y1, -1, -1
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if px := im.At(x, y); Dist(px, bg) > InkThreshold {
					ic[px]++
					inkPx++
					mx0, my0, mx1, my1 = min(mx0, x), min(my0, y), max(mx1, x), max(my1, y)
				}
			}
		}
		o := InkNode{ID: n.ID, Role: n.Role, BG: Hex(bg), Fill: round(float64(inkPx)/float64((x1-x0)*(y1-y0)), 4)}
		if mx1 >= 0 {
			fg := mode(ic)
			fs, lc := Hex(fg), APCA(fg, bg)
			o.Ink = &[4]int{mx0, my0, mx1 - mx0 + 1, my1 - my0 + 1}
			o.FG, o.LC = &fs, &lc
		}
		out = append(out, o)
	}
	return out
}
