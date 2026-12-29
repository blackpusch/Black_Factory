package reviewers

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"testing"

	"blackfactory/iris/optics"
)

// readIrisControl lee los dígitos de una imagen de control comparando todos sus
// píxeles con la plantilla: falla si alguno no es blanco o negro, si un dígito
// no coincide exactamente con una sola plantilla o si hay tinta fuera de ellos.
func readIrisControl(t *testing.T, data []byte) string {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// 6 dígitos de 5 celdas, 5 huecos y 2 celdas de margen por lado, a 16 px.
	if img.Bounds() != image.Rect(0, 0, 39*16, 11*16) {
		t.Fatalf("tamaño de la imagen de control: %v", img.Bounds())
	}
	var cells [11][39]bool
	for y := range 11 * 16 {
		for x := range 39 * 16 {
			g := color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y
			if g != 0 && g != 255 {
				t.Fatalf("píxel (%d,%d) con gris %d", x, y, g)
			}
			ink := g == 0
			if x%16 == 0 && y%16 == 0 {
				cells[y/16][x/16] = ink
			} else if cells[y/16][x/16] != ink {
				t.Fatalf("la celda (%d,%d) no es uniforme", x/16, y/16)
			}
		}
	}
	code := ""
	inDigits := 0
	for i := range 6 {
		match := ""
		for d, tpl := range irisDigits {
			same := true
			for row := range 7 {
				for col := range 5 {
					if cells[2+row][2+i*6+col] != (tpl[row][col] == '#') {
						same = false
					}
				}
			}
			if same {
				match += fmt.Sprint(d)
			}
		}
		if len(match) != 1 {
			t.Fatalf("el dígito %d coincide con las plantillas %q", i, match)
		}
		code += match
		for _, line := range irisDigits[match[0]-'0'] {
			for _, r := range line {
				if r == '#' {
					inDigits++
				}
			}
		}
	}
	total := 0
	for _, row := range cells {
		for _, ink := range row {
			if ink {
				total++
			}
		}
	}
	if total != inDigits {
		t.Fatalf("hay %d celdas con tinta y los dígitos tienen %d", total, inDigits)
	}
	return code
}

func TestIrisControlImage(t *testing.T) {
	t.Parallel()
	for d, tpl := range irisDigits {
		for row, line := range tpl {
			if len(line) != irisDigitW {
				t.Fatalf("plantilla del %d, fila %d: %q", d, row, line)
			}
		}
	}
	for _, code := range []string{"012345", "678900", "777777"} {
		data, err := irisControlPNG(code)
		if err != nil {
			t.Fatal(err)
		}
		if got := readIrisControl(t, data); got != code {
			t.Errorf("la imagen muestra %s, quiero %s", got, code)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "12a456"} {
		if _, err := irisControlPNG(bad); err == nil {
			t.Errorf("se aceptó el código %q", bad)
		}
	}

	seen := map[string]bool{}
	for range 5 {
		code, data, err := NewIrisControl()
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(code) {
			t.Fatalf("código %q", code)
		}
		if got := readIrisControl(t, data); got != code {
			t.Errorf("la imagen muestra %s, quiero %s", got, code)
		}
		if bytes.Contains(data, []byte(code)) {
			t.Error("el PNG contiene el código como texto")
		}
		seen[code] = true
	}
	if len(seen) == 1 {
		t.Error("NewIrisControl repite siempre el mismo código")
	}
}

// irisTestCapture es una captura en memoria en la que cada píxel tiene un color
// que identifica su posición (para tamaños de hasta 256×256).
func irisTestCapture(w, h int, scale float64, nodes ...optics.Node) *optics.Capture {
	im := &optics.RGB{W: w, H: h, Pix: make([]uint8, 4*w*h)}
	for y := range h {
		for x := range w {
			copy(im.Pix[4*(y*w+x):], []uint8{uint8(x), uint8(y), 7, 255})
		}
	}
	c := &optics.Capture{Image: im, Nodes: nodes}
	c.Meta.Scale = scale
	return c
}

func TestIrisSheetCrop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		w, h   int
		scale  float64
		box    [4]int
		crop   image.Rectangle // en px de la captura
		factor int
		at     image.Point // esquina de la pieza en la lámina
	}{
		{"escala 1", 100, 60, 1, [4]int{20, 20, 16, 12}, image.Rect(16, 16, 40, 36), 12, image.Pt(8+96, 8)},
		{"escala 2", 200, 120, 2, [4]int{40, 40, 32, 24}, image.Rect(32, 32, 80, 72), 6, image.Pt(8+96, 8)},
		{"borde superior izquierdo", 100, 60, 1, [4]int{0, 0, 16, 12}, image.Rect(0, 0, 20, 16), 15, image.Pt(8+90, 8)},
		{"sobresale por abajo a la derecha", 100, 60, 1, [4]int{90, 50, 30, 30}, image.Rect(86, 46, 100, 60), 17, image.Pt(8+121, 8+1)},
		{"sobresale por la izquierda", 100, 60, 2, [4]int{-10, 20, 14, 8}, image.Rect(0, 12, 12, 36), 10, image.Pt(8+180, 8)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := irisTestCapture(tc.w, tc.h, tc.scale, optics.Node{ID: "p", Role: "graphic", Box: tc.box})
			pieces, leftOut := irisPieces(c)
			if len(pieces) != 1 || leftOut != 0 || pieces[0] != (IrisPiece{Row: 1, Col: 1, ID: "p", Role: "graphic", Box: tc.box}) {
				t.Fatalf("piezas %+v, fuera %d", pieces, leftOut)
			}
			sheet := irisSheet(c, pieces)
			if sheet.Bounds() != image.Rect(0, 0, 496, 256) {
				t.Fatalf("lámina de %v", sheet.Bounds())
			}
			area := image.Rectangle{Min: tc.at, Max: tc.at.Add(tc.crop.Size().Mul(tc.factor))}
			cell := image.Rect(8, 8, 488, 248)
			for y := range 256 {
				for x := range 496 {
					want := irisSheetGapColor
					switch p := image.Pt(x, y); {
					case p.In(area):
						src := tc.crop.Min.Add(p.Sub(tc.at).Div(tc.factor))
						want = color.NRGBA{uint8(src.X), uint8(src.Y), 7, 255}
					case p.In(cell):
						want = irisSheetCellColor
					}
					if got := sheet.NRGBAAt(x, y); got != want {
						t.Fatalf("píxel (%d,%d) = %v, quiero %v", x, y, got, want)
					}
				}
			}
		})
	}
}

// Una pieza mayor que la celda se reduce en proporción y cabe entera.
func TestIrisFitLargePiece(t *testing.T) {
	t.Parallel()
	for _, tc := range [][4]int{{1000, 100, 480, 48}, {100, 1000, 24, 240}, {10000, 1, 480, 1}, {480, 240, 480, 240}} {
		if w, h := irisFit(tc[0], tc[1]); w != tc[2] || h != tc[3] {
			t.Errorf("irisFit(%d, %d) = %d×%d, quiero %d×%d", tc[0], tc[1], w, h, tc[2], tc[3])
		}
	}
}

func TestIrisPiecesOrderAndLimit(t *testing.T) {
	t.Parallel()
	// 43 piezas en orden inverso al de tree.json, mezcladas con nodos de otros
	// roles que no son piezas.
	roles := []string{"image", "graphic", "button"}
	var nodes []optics.Node
	for i := range 43 {
		nodes = append(nodes,
			optics.Node{ID: fmt.Sprintf("t%d", i), Role: "text", Order: 100 - i, Box: [4]int{0, 0, 5, 5}},
			optics.Node{ID: fmt.Sprintf("p%d", 42-i), Role: roles[i%3], Order: 42 - i, Box: [4]int{42 - i, 10, 8, 8}})
	}
	c := irisTestCapture(100, 60, 1, nodes...)
	pieces, leftOut := irisPieces(c)
	if len(pieces) != 40 || leftOut != 3 {
		t.Fatalf("%d piezas y %d fuera, quiero 40 y 3", len(pieces), leftOut)
	}
	for i, p := range pieces {
		if p.ID != fmt.Sprintf("p%d", i) || p.Row != i/4+1 || p.Col != i%4+1 {
			t.Fatalf("pieza %d: %+v", i, p)
		}
	}
	sheet := irisSheet(c, pieces)
	if sheet.Bounds() != image.Rect(0, 0, 8+4*488, 8+10*248) {
		t.Fatalf("lámina de %v", sheet.Bounds())
	}
	// p5 va en la fila 2, columna 2: recorte (1,6)-(17,22) a factor 15, centrado.
	if got, want := sheet.NRGBAAt(8+488+120, 8+248), (color.NRGBA{1, 6, 7, 255}); got != want {
		t.Errorf("esquina de p5 = %v, quiero %v", got, want)
	}

	if pieces, leftOut := irisPieces(irisTestCapture(100, 60, 1, nodes[0])); len(pieces) != 0 || leftOut != 0 || irisSheet(c, pieces) != nil {
		t.Errorf("captura sin piezas: %+v, fuera %d", pieces, leftOut)
	}
}
