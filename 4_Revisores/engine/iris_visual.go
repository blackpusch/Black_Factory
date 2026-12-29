package reviewers

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"

	"blackfactory/iris/optics"
)

// BCSX-R28: Los revisores de interfaz ven la captura

// Imagen de control: seis dígitos dibujados con irisDigits, en negro sobre
// blanco. Cada celda de la plantilla ocupa irisControlCell px de lado, hay una
// celda vacía entre dígitos e irisControlMargin celdas vacías alrededor.
const (
	irisControlDigits = 6
	irisControlCell   = 16
	irisControlMargin = 2
	irisDigitW        = 5
	irisDigitH        = 7
)

// irisDigits es la plantilla de píxeles de cada dígito ('#' es tinta).
var irisDigits = [10][irisDigitH]string{
	{".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	{"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	{".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	{".###.", "#...#", "....#", "..##.", "....#", "#...#", ".###."},
	{"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	{"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	{"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	{"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	{".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	{".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."},
}

// NewIrisControl genera un código de seis dígitos al azar y su imagen de
// control en PNG. El código solo se devuelve a quien llama, que no debe
// escribirlo en el prompt, el nombre del archivo, el paquete ni el registro.
func NewIrisControl() (code string, pngData []byte, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", nil, fmt.Errorf("IRIS: código de la imagen de control: %w", err)
	}
	code = fmt.Sprintf("%0*d", irisControlDigits, n.Int64())
	pngData, err = irisControlPNG(code)
	if err != nil {
		return "", nil, err
	}
	return code, pngData, nil
}

func irisControlPNG(code string) ([]byte, error) {
	// Los errores no citan el código: podrían acabar en el registro.
	if len(code) != irisControlDigits {
		return nil, fmt.Errorf("IRIS: el código de control debe tener %d dígitos", irisControlDigits)
	}
	w := irisControlDigits*(irisDigitW+1) - 1 + 2*irisControlMargin
	h := irisDigitH + 2*irisControlMargin
	img := image.NewGray(image.Rect(0, 0, w*irisControlCell, h*irisControlCell))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return nil, fmt.Errorf("IRIS: el código de control debe tener %d dígitos", irisControlDigits)
		}
		for row, line := range irisDigits[code[i]-'0'] {
			for col := range len(line) {
				if line[col] != '#' {
					continue
				}
				x := (irisControlMargin + i*(irisDigitW+1) + col) * irisControlCell
				y := (irisControlMargin + row) * irisControlCell
				draw.Draw(img, image.Rect(x, y, x+irisControlCell, y+irisControlCell), image.Black, image.Point{}, draw.Src)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("IRIS: imagen de control: %w", err)
	}
	return out.Bytes(), nil
}

// Lámina de piezas: cuadrícula de irisSheetCols columnas como máximo, con
// celdas de irisSheetCellW×irisSheetCellH px separadas por irisSheetGap px.
const (
	irisMaxPieces    = 40
	irisPieceMargin  = 4 // px lógicos
	irisSheetCols    = 4
	irisSheetCellW   = 480
	irisSheetCellH   = 240
	irisSheetGap     = 8
	irisMaxNearMiss  = 30
	irisSheetDir     = "laminas" // dentro de <tarea>/review
	irisSheetPNGName = "lamina.png"
)

var (
	irisSheetGapColor  = color.NRGBA{0x30, 0x30, 0x30, 0xff}
	irisSheetCellColor = color.NRGBA{0x80, 0x80, 0x80, 0xff}
)

// IrisPiece es una pieza de la lámina. Row y Col empiezan en 1; Box es la caja
// del nodo en tree.json: x, y, ancho y alto en px de screen.png.
type IrisPiece struct {
	Row  int    `json:"row"`
	Col  int    `json:"col"`
	ID   string `json:"id"`
	Role string `json:"role"`
	Box  [4]int `json:"box"`
}

// irisPieces elige los nodos image, graphic y button en el orden de order,
// hasta irisMaxPieces, y dice cuántos quedaron fuera.
func irisPieces(c *optics.Capture) (pieces []IrisPiece, leftOut int) {
	var nodes []optics.Node
	for _, n := range c.Nodes {
		if n.Role == "image" || n.Role == "graphic" || n.Role == "button" {
			nodes = append(nodes, n)
		}
	}
	slices.SortStableFunc(nodes, func(a, b optics.Node) int { return cmp.Compare(a.Order, b.Order) })
	if len(nodes) > irisMaxPieces {
		leftOut = len(nodes) - irisMaxPieces
		nodes = nodes[:irisMaxPieces]
	}
	for i, n := range nodes {
		pieces = append(pieces, IrisPiece{Row: i/irisSheetCols + 1, Col: i%irisSheetCols + 1, ID: n.ID, Role: n.Role, Box: n.Box})
	}
	return pieces, leftOut
}

// irisCrop es la caja con su margen, en px de screen.png, recortada a la
// pantalla.
func irisCrop(c *optics.Capture, box [4]int) image.Rectangle {
	margin := int(math.Round(math.Min(irisPieceMargin*c.Meta.Scale, float64(max(c.Image.W, c.Image.H)))))
	return image.Rect(box[0]-margin, box[1]-margin, box[0]+box[2]+margin, box[1]+box[3]+margin).
		Intersect(image.Rect(0, 0, c.Image.W, c.Image.H))
}

// irisFit es el tamaño de un recorte de w×h en la lámina: el mayor múltiplo
// entero que cabe en la celda o, si ni a tamaño real cabe, reducido en
// proporción.
func irisFit(w, h int) (int, int) {
	if k := min(irisSheetCellW/w, irisSheetCellH/h); k >= 1 {
		return w * k, h * k
	}
	if w*irisSheetCellH >= h*irisSheetCellW {
		return irisSheetCellW, max(1, h*irisSheetCellW/w)
	}
	return max(1, w*irisSheetCellH/h), irisSheetCellH
}

// irisSheet dibuja la lámina: cada pieza centrada en su celda, al píxel más
// cercano (sin suavizar). Sin piezas devuelve nil.
func irisSheet(c *optics.Capture, pieces []IrisPiece) *image.NRGBA {
	if len(pieces) == 0 {
		return nil
	}
	cols := min(len(pieces), irisSheetCols)
	rows := (len(pieces) + irisSheetCols - 1) / irisSheetCols
	sheet := image.NewNRGBA(image.Rect(0, 0,
		irisSheetGap+cols*(irisSheetCellW+irisSheetGap), irisSheetGap+rows*(irisSheetCellH+irisSheetGap)))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(irisSheetGapColor), image.Point{}, draw.Src)
	for _, p := range pieces {
		x0 := irisSheetGap + (p.Col-1)*(irisSheetCellW+irisSheetGap)
		y0 := irisSheetGap + (p.Row-1)*(irisSheetCellH+irisSheetGap)
		draw.Draw(sheet, image.Rect(x0, y0, x0+irisSheetCellW, y0+irisSheetCellH), image.NewUniform(irisSheetCellColor), image.Point{}, draw.Src)
		crop := irisCrop(c, p.Box)
		if crop.Empty() { // LoadCapture ya rechaza las cajas fuera de la pantalla
			continue
		}
		w, h := irisFit(crop.Dx(), crop.Dy())
		x0 += (irisSheetCellW - w) / 2
		y0 += (irisSheetCellH - h) / 2
		for y := range h {
			for x := range w {
				px := c.Image.At(crop.Min.X+x*crop.Dx()/w, crop.Min.Y+y*crop.Dy()/h)
				sheet.SetNRGBA(x0+x, y0+y, color.NRGBA{uint8(px >> 16), uint8(px >> 8), uint8(px), 0xff})
			}
		}
	}
	return sheet
}

// irisSheetPNG es la lámina codificada; sin piezas devuelve nil.
func irisSheetPNG(c *optics.Capture, pieces []IrisPiece) ([]byte, error) {
	sheet := irisSheet(c, pieces)
	if sheet == nil {
		return nil, nil
	}
	var data bytes.Buffer
	if err := png.Encode(&data, sheet); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// irisSheetPath es la lámina de una captura:
// <tarea>/review/laminas/<captura>/lamina.png (sin <captura> si es directa).
func irisSheetPath(taskDir, name string) string {
	return filepath.Join(taskDir, "review", irisSheetDir, name, irisSheetPNGName)
}

// writeIrisSheets rehace <tarea>/review/laminas con la lámina de cada captura
// medida que tenga piezas. Si alguna no da la huella medida (la captura cambió
// mientras tanto), es un error.
func writeIrisSheets(taskDir string, measurements []IrisMeasurement) error {
	if err := os.RemoveAll(filepath.Join(taskDir, "review", irisSheetDir)); err != nil {
		return fmt.Errorf("IRIS: láminas: %w", err)
	}
	for _, m := range measurements {
		if len(m.Pieces) == 0 {
			continue
		}
		c, err := optics.LoadCapture(filepath.Join(taskDir, "iris", m.Name))
		if err != nil {
			return fmt.Errorf("IRIS: lámina de %q: %w", m.Name, err)
		}
		data, err := irisSheetPNG(c, m.Pieces)
		if err != nil {
			return fmt.Errorf("IRIS: lámina de %q: %w", m.Name, err)
		}
		if irisSHA256(data) != m.SheetSHA256 {
			return fmt.Errorf("IRIS: lámina de %q: la captura cambió mientras se generaba el paquete", m.Name)
		}
		path := irisSheetPath(taskDir, m.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("IRIS: lámina de %q: %w", m.Name, err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("IRIS: lámina de %q: %w", m.Name, err)
		}
	}
	return nil
}

// IrisReviewImage es una imagen del paquete que reciben los revisores de
// interfaz: qué es (para nombrarla en el prompt) y su ruta absoluta.
type IrisReviewImage struct {
	Label string
	Path  string
}

// IrisReviewImages lista las imágenes del paquete p: por captura, su
// screen.png, su lámina de piezas (si tiene) y sus maestras, cada maestra una
// sola vez. No incluye la imagen de control, que es de cada invocación.
func IrisReviewImages(taskDir string, p PacketInfo) ([]IrisReviewImage, error) {
	abs, err := filepath.Abs(taskDir)
	if err != nil {
		return nil, err
	}
	var out []IrisReviewImage
	masters := map[string]bool{}
	for _, m := range p.Iris {
		out = append(out, IrisReviewImage{fmt.Sprintf("Captura de la pantalla %q", m.Name), filepath.Join(abs, "iris", m.Name, "screen.png")})
		if m.SheetSHA256 != "" {
			out = append(out, IrisReviewImage{fmt.Sprintf("Lámina de piezas de la pantalla %q", m.Name), irisSheetPath(abs, m.Name)})
		}
		for _, name := range m.Masters {
			if !masters[name] {
				masters[name] = true
				out = append(out, IrisReviewImage{fmt.Sprintf("Pantalla maestra %q", name), filepath.Join(irisMasterPath(abs, name), "screen.png")})
			}
		}
	}
	return out, nil
}

// irisNearMisses ordena las casi-alineaciones de mayor a menor diferencia, sin
// modificar all, y las recorta a irisMaxNearMiss.
func irisNearMisses(all []optics.NearMiss) (top []optics.NearMiss, leftOut int) {
	top = slices.Clone(all)
	slices.SortStableFunc(top, func(a, b optics.NearMiss) int { return cmp.Compare(b.Delta, a.Delta) })
	if len(top) > irisMaxNearMiss {
		leftOut = len(top) - irisMaxNearMiss
		top = top[:irisMaxNearMiss]
	}
	return top, leftOut
}
