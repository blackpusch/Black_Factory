package optics

import "errors"

var errTooSmall = errors.New("imagen demasiado pequeña para SSIM (mínimo 11×11)")

// DiffResult cuenta los píxeles distintos y su caja.
type DiffResult struct {
	Count int     `json:"count"`
	BBox  *[4]int `json:"bbox"`
}

// Diff cuenta los píxeles cuya mayor diferencia por canal supera thr.
func Diff(a, b *RGB, thr int) (DiffResult, error) {
	if a.W != b.W || a.H != b.H {
		return DiffResult{}, errSize
	}
	n, x0, y0, x1, y1 := 0, a.W, a.H, -1, -1
	for y := 0; y < a.H; y++ {
		for x := 0; x < a.W; x++ {
			if int(Dist(a.At(x, y), b.At(x, y))) > thr {
				n++
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	if n == 0 {
		return DiffResult{}, nil
	}
	return DiffResult{n, &[4]int{x0, y0, x1 - x0 + 1, y1 - y0 + 1}}, nil
}
