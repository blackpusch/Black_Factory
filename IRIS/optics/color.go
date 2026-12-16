package optics

import (
	"fmt"
	"math"
)

func absd(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

// Dist es la mayor diferencia por canal entre dos colores 0xRRGGBB.
func Dist(a, b uint32) uint32 {
	return max(absd(a>>16&255, b>>16&255), absd(a>>8&255, b>>8&255), absd(a&255, b&255))
}

// mode devuelve el color más frecuente; en un empate, el menor 0xRRGGBB.
func mode(counts map[uint32]int) uint32 {
	var best uint32
	bc := -1
	for c, n := range counts {
		if n > bc || (n == bc && c < best) {
			best, bc = c, n
		}
	}
	return best
}

// Hex escribe un color como #rrggbb.
func Hex(v uint32) string { return fmt.Sprintf("#%06x", v) }

// APCA calcula el contraste APCA-W3 0.0.98G (Lc) de txt sobre bg, a 2 decimales.
func APCA(txt, bg uint32) float64 {
	y := func(c uint32) float64 {
		r, g, b := float64(c>>16&255)/255, float64(c>>8&255)/255, float64(c&255)/255
		return 0.2126729*math.Pow(r, 2.4) + 0.7151522*math.Pow(g, 2.4) + 0.0721750*math.Pow(b, 2.4)
	}
	clamp := func(v float64) float64 {
		if v > 0.022 {
			return v
		}
		return v + math.Pow(0.022-v, 1.414)
	}
	yt, yb := clamp(y(txt)), clamp(y(bg))
	if math.Abs(yb-yt) < 0.0005 {
		return 0
	}
	var out float64
	if yb > yt {
		if s := (math.Pow(yb, 0.56) - math.Pow(yt, 0.57)) * 1.14; s >= 0.1 {
			out = s - 0.027
		}
	} else {
		if s := (math.Pow(yb, 0.65) - math.Pow(yt, 0.62)) * 1.14; s <= -0.1 {
			out = s + 0.027
		}
	}
	return math.Round(out*100*100) / 100
}

// OKLab convierte un color sRGB 0xRRGGBB a OKLab (L, a, b).
func OKLab(c uint32) (float64, float64, float64) {
	lin := func(v uint32) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	r, g, b := lin(c>>16&255), lin(c>>8&255), lin(c&255)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}
