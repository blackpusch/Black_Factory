// Package optics es iris-optics v0: mediciones ópticas deterministas sobre
// capturas iris-capture/1 (screen.png + tree.json + meta.json). Solo mide y
// devuelve números: no aprueba ni rechaza, y no usa red ni modelos.
package optics

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/png" // decodificador PNG
	"os"
	"path/filepath"
)

// Contract es la versión del contrato de captura que lee iris-optics.
const Contract = "iris-capture/1"

// Roles del vocabulario cerrado de iris-capture/1.
var Roles = map[string]bool{"button": true, "textbox": true, "text": true, "image": true,
	"progress": true, "container": true, "region": true, "graphic": true}

// Node es un nodo visible de tree.json.
type Node struct {
	ID     string  `json:"id"`
	Parent *string `json:"parent"`
	Role   string  `json:"role"`
	Native string  `json:"native"`
	Box    [4]int  `json:"box"`
	Order  int     `json:"order"`
	Text   string  `json:"text,omitempty"`
	FontPx float64 `json:"font_px,omitempty"`
}

// Meta es meta.json.
type Meta struct {
	Contract string  `json:"contract"`
	Project  string  `json:"project"`
	Surface  string  `json:"surface"`
	Scale    float64 `json:"scale"`
	Units    string  `json:"units"`
	Screen   struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"screen"`
}

// Capture es una pantalla capturada.
type Capture struct {
	Dir   string
	Image *RGB
	Nodes []Node
	Meta  Meta
}

// RGB es una imagen en memoria, 4 bytes por píxel (NRGBA).
type RGB struct {
	W, H int
	Pix  []uint8
}

// At devuelve el color 0xRRGGBB del píxel (x, y).
func (im *RGB) At(x, y int) uint32 {
	i := 4 * (y*im.W + x)
	return uint32(im.Pix[i])<<16 | uint32(im.Pix[i+1])<<8 | uint32(im.Pix[i+2])
}

// LoadPNG lee una imagen PNG.
func LoadPNG(path string) (*RGB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return FromImage(src), nil
}

// FromImage copia una imagen a RGB.
func FromImage(src image.Image) *RGB {
	b := src.Bounds()
	n, ok := src.(*image.NRGBA)
	if !ok || n.Stride != 4*b.Dx() || b.Min != (image.Point{}) {
		dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
		n = dst
	}
	return &RGB{b.Dx(), b.Dy(), n.Pix}
}

// LoadCapture lee y valida una carpeta iris-capture/1. Cualquier falta es un
// error: IRIS no mide a ciegas (fallo = parada).
func LoadCapture(dir string) (*Capture, error) {
	c := &Capture{Dir: dir}
	img, err := LoadPNG(filepath.Join(dir, "screen.png"))
	if err != nil {
		return nil, fmt.Errorf("captura inválida: %w", err)
	}
	c.Image = img
	var tree struct {
		Contract string `json:"contract"`
		Nodes    []Node `json:"nodes"`
	}
	if err := readJSON(filepath.Join(dir, "tree.json"), &tree); err != nil {
		return nil, fmt.Errorf("captura inválida: %w", err)
	}
	if err := readJSON(filepath.Join(dir, "meta.json"), &c.Meta); err != nil {
		return nil, fmt.Errorf("captura inválida: %w", err)
	}
	if tree.Contract != Contract || c.Meta.Contract != Contract {
		return nil, fmt.Errorf("captura inválida: contrato %q/%q, se esperaba %s", tree.Contract, c.Meta.Contract, Contract)
	}
	if c.Meta.Units != "" && c.Meta.Units != "screen_px" {
		return nil, fmt.Errorf("captura inválida: unidades %q, se esperaba screen_px", c.Meta.Units)
	}
	if c.Meta.Screen.Width != 0 && (c.Meta.Screen.Width != img.W || c.Meta.Screen.Height != img.H) {
		return nil, fmt.Errorf("captura inválida: meta.json dice %dx%d y screen.png mide %dx%d",
			c.Meta.Screen.Width, c.Meta.Screen.Height, img.W, img.H)
	}
	if c.Meta.Scale <= 0 {
		c.Meta.Scale = 1
	}
	seen := map[string]bool{}
	for _, n := range tree.Nodes {
		switch {
		case n.ID == "" || seen[n.ID]:
			return nil, fmt.Errorf("captura inválida: id vacío o repetido %q", n.ID)
		case !Roles[n.Role]:
			return nil, fmt.Errorf("captura inválida: %s: rol %q fuera del vocabulario", n.ID, n.Role)
		case n.Box[2] <= 0 || n.Box[3] <= 0:
			return nil, fmt.Errorf("captura inválida: %s: caja vacía %v", n.ID, n.Box)
		case n.Box[0] >= img.W || n.Box[1] >= img.H || n.Box[0]+n.Box[2] <= 0 || n.Box[1]+n.Box[3] <= 0:
			return nil, fmt.Errorf("captura inválida: %s: caja %v fuera de la pantalla", n.ID, n.Box)
		}
		seen[n.ID] = true
	}
	c.Nodes = tree.Nodes
	return c, nil
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

var errSize = errors.New("las imágenes tienen tamaños distintos")
