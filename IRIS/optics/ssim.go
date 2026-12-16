package optics

import (
	"math"
	"runtime"
	"sync"
)

func gray(im *RGB) []float64 {
	g := make([]float64, im.W*im.H)
	for i := range g {
		g[i] = 0.299*float64(im.Pix[4*i]) + 0.587*float64(im.Pix[4*i+1]) + 0.114*float64(im.Pix[4*i+2])
	}
	return g
}

var kern = func() [11]float64 {
	var k [11]float64
	s := 0.0
	for i := range k {
		d := float64(i - 5)
		k[i] = math.Exp(-d * d / (2 * 1.5 * 1.5))
		s += k[i]
	}
	for i := range k {
		k[i] /= s
	}
	return k
}()

func reflect(i, n int) int {
	for i < 0 || i >= n {
		if i < 0 {
			i = -i - 1
		} else {
			i = 2*n - i - 1
		}
	}
	return i
}

func reflectIndex(n int) []int {
	t := make([]int, n+10)
	for i := range t {
		t[i] = reflect(i-5, n)
	}
	return t
}

func parallel(n int, f func(lo, hi int)) {
	p := runtime.NumCPU()
	var wg sync.WaitGroup
	for k := 0; k < p; k++ {
		lo, hi := n*k/p, n*(k+1)/p
		wg.Add(1)
		go func() { defer wg.Done(); f(lo, hi) }()
	}
	wg.Wait()
}

// blur aplica la ventana gaussiana 11×11 (σ = 1.5) separable con borde reflect.
func blur(src []float64, w, h int) []float64 {
	tmp := make([]float64, len(src))
	dst := make([]float64, len(src))
	ix, iy := reflectIndex(w), reflectIndex(h)
	parallel(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			row, out := src[y*w:(y+1)*w], tmp[y*w:(y+1)*w]
			for x := 0; x < w; x++ {
				s := 0.0
				for k := 0; k < 11; k++ {
					s += kern[k] * row[ix[x+k]]
				}
				out[x] = s
			}
		}
	})
	parallel(h, func(lo, hi int) {
		for y := lo; y < hi; y++ {
			out := dst[y*w : (y+1)*w]
			for k := 0; k < 11; k++ {
				r := tmp[iy[y+k]*w : (iy[y+k]+1)*w]
				c := kern[k]
				for x := 0; x < w; x++ {
					out[x] += c * r[x]
				}
			}
		}
	})
	return dst
}

// SSIM es la similitud estructural media de dos imágenes del mismo tamaño
// (gris BT.601, como scikit-image con gaussian_weights=True), a 6 decimales.
func SSIM(a, b *RGB) (float64, error) {
	if a.W != b.W || a.H != b.H {
		return 0, errSize
	}
	w, h := a.W, a.H
	if w <= 10 || h <= 10 {
		return 0, errTooSmall
	}
	x, y := gray(a), gray(b)
	xx, yy, xy := make([]float64, len(x)), make([]float64, len(x)), make([]float64, len(x))
	for i := range x {
		xx[i], yy[i], xy[i] = x[i]*x[i], y[i]*y[i], x[i]*y[i]
	}
	mx, my, bxx, byy, bxy := blur(x, w, h), blur(y, w, h), blur(xx, w, h), blur(yy, w, h), blur(xy, w, h)
	c1, c2 := math.Pow(0.01*255, 2), math.Pow(0.03*255, 2)
	sum, n := 0.0, 0
	for j := 5; j < h-5; j++ {
		for i := 5; i < w-5; i++ {
			k := j*w + i
			sx, sy, sxy := bxx[k]-mx[k]*mx[k], byy[k]-my[k]*my[k], bxy[k]-mx[k]*my[k]
			sum += ((2*mx[k]*my[k] + c1) * (2*sxy + c2)) / ((mx[k]*mx[k] + my[k]*my[k] + c1) * (sx + sy + c2))
			n++
		}
	}
	return round(sum/float64(n), 6), nil
}

func round(v float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(v*p) / p
}
