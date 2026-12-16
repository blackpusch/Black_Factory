package optics

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Caso sintético del banco de I2 (gen.py): 30 nodos con verdad exacta,
// incluidos los 6 pares APCA publicados.
func TestInkMatchesTruth(t *testing.T) {
	t.Parallel()
	c, err := LoadCapture("testdata/ink_720")
	if err != nil {
		t.Fatal(err)
	}
	var truth map[string]struct {
		Ink *[4]int  `json:"ink"`
		BG  string   `json:"bg"`
		FG  *string  `json:"fg"`
		LC  *float64 `json:"lc"`
	}
	raw, _ := os.ReadFile("testdata/ink_720/truth.json")
	if err := json.Unmarshal(raw, &truth); err != nil {
		t.Fatal(err)
	}
	got := map[string]InkNode{}
	for _, n := range Ink(c) {
		got[n.ID] = n
	}
	if len(truth) == 0 || len(got) < len(truth) {
		t.Fatalf("medidos %d de %d nodos", len(got), len(truth))
	}
	for id, w := range truth {
		g := got[id]
		if g.BG != w.BG || (w.Ink == nil) != (g.Ink == nil) || (w.Ink != nil && *g.Ink != *w.Ink) {
			t.Errorf("%s: tinta %v fondo %s, verdad %v %s", id, g.Ink, g.BG, w.Ink, w.BG)
			continue
		}
		if w.FG != nil && *g.FG != *w.FG {
			t.Errorf("%s: fg %s, verdad %s", id, *g.FG, *w.FG)
		}
		if w.LC != nil && math.Abs(*g.LC-*w.LC) > 0.1 {
			t.Errorf("%s: Lc %.2f, verdad %.2f", id, *g.LC, *w.LC)
		}
		if g.Ink != nil && (g.Fill <= 0 || g.Fill > 1) {
			t.Errorf("%s: peso óptico %v", id, g.Fill)
		}
	}
}

// Oráculo: scikit-image (structural_similarity, gaussian_weights=True).
func TestSSIMMatchesOracle(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"ssim_ruido", "ssim_desp"} {
		a, err := LoadPNG(filepath.Join("testdata", name, "a.png"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := LoadPNG(filepath.Join("testdata", name, "b.png"))
		var truth struct{ SSIM float64 }
		raw, _ := os.ReadFile(filepath.Join("testdata", name, "truth.json"))
		json.Unmarshal(raw, &truth)
		got, err := SSIM(a, b)
		if err != nil || math.Abs(got-truth.SSIM) > 1e-4 {
			t.Errorf("%s: SSIM %v (%v), oráculo %v", name, got, err, truth.SSIM)
		}
		if same, _ := SSIM(a, a); same != 1 {
			t.Errorf("%s: SSIM consigo misma %v", name, same)
		}
	}
	if _, err := SSIM(&RGB{W: 20, H: 20, Pix: make([]uint8, 1600)}, &RGB{W: 21, H: 20, Pix: make([]uint8, 1680)}); err == nil {
		t.Error("tamaños distintos deben dar error")
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()
	a := solid(100, 60, color.NRGBA{255, 255, 255, 255})
	b := solid(100, 60, color.NRGBA{255, 255, 255, 255})
	fill(b, image.Rect(10, 20, 15, 23), color.NRGBA{200, 255, 255, 255}) // Δ 55
	fill(b, image.Rect(50, 5, 52, 6), color.NRGBA{250, 255, 255, 255})   // Δ 5
	ra, rb := FromImage(a), FromImage(b)
	if d, _ := Diff(ra, rb, 0); d.Count != 17 || *d.BBox != [4]int{10, 5, 42, 18} {
		t.Fatalf("umbral 0: %+v %v", d, d.BBox)
	}
	if d, _ := Diff(ra, rb, 40); d.Count != 15 || *d.BBox != [4]int{10, 20, 5, 3} {
		t.Fatalf("umbral 40: %+v %v", d, d.BBox)
	}
	if d, _ := Diff(ra, ra, 0); d.Count != 0 || d.BBox != nil {
		t.Fatalf("iguales: %+v", d)
	}
}

func TestGrid(t *testing.T) {
	t.Parallel()
	// Escala 2: la base 4 lógica son 8 px de pantalla.
	c := capture(t, solid(400, 200, color.NRGBA{255, 255, 255, 255}), 2, []Node{
		{ID: "root", Role: "region", Box: [4]int{0, 0, 400, 200}},
		{ID: "a", Parent: ptr("root"), Role: "button", Box: [4]int{16, 16, 64, 32}},
		{ID: "b", Parent: ptr("root"), Role: "button", Box: [4]int{96, 18, 64, 32}}, // 1 px lógico más abajo
		{ID: "c", Parent: ptr("root"), Role: "button", Box: [4]int{176, 16, 64, 32}},
	})
	g := Grid(c, 4, 2)
	if g.Edges != 16 || g.OnGrid != 14 || len(g.Off) != 2 || g.Off[0].ID != "b" || g.Off[0].Dev != 1 {
		t.Fatalf("retícula: %+v", g)
	}
	var near []string
	for _, m := range g.NearMisses {
		near = append(near, m.A+"-"+m.B+":"+m.Edge)
		if m.Delta != 1 {
			t.Errorf("delta %v", m.Delta)
		}
	}
	if !contains(near, "a-b:top") || !contains(near, "b-c:center-y") || contains(near, "a-c:top") {
		t.Fatalf("casi-alineaciones: %v", near)
	}
	if g8 := Grid(c, 8, 2); g8.OnGrid >= g.OnGrid {
		t.Fatalf("la base 8 es más estricta: %d vs %d", g8.OnGrid, g.OnGrid)
	}
}

func TestPhi(t *testing.T) {
	t.Parallel()
	img := solid(400, 300, color.NRGBA{255, 255, 255, 255})
	fill(img, image.Rect(0, 0, 400, 116), color.NRGBA{0, 0, 0, 255}) // masa 116/300 → vacío/masa ≈ 1.586
	c := capture(t, img, 1, []Node{
		{ID: "panel", Role: "container", Box: [4]int{0, 0, 324, 200}}, // 1.62
		{ID: "izq", Parent: ptr("panel"), Role: "region", Box: [4]int{0, 0, 200, 200}},
		{ID: "der", Parent: ptr("panel"), Role: "region", Box: [4]int{200, 0, 124, 200}}, // 200/124 = 1.6129
		{ID: "t1", Parent: ptr("izq"), Role: "text", Box: [4]int{8, 8, 100, 20}, FontPx: 16},
		{ID: "t2", Parent: ptr("izq"), Role: "text", Box: [4]int{8, 40, 100, 30}, FontPx: 26},
	})
	r := PhiMetrics(c)
	find := func(list []Ratio, id string) Ratio {
		for _, x := range list {
			if x.ID == id {
				return x
			}
		}
		t.Fatalf("falta %s en %+v", id, list)
		return Ratio{}
	}
	if a := find(r.Aspects, "panel"); a.Value != 1.62 || a.Err > 0.002 {
		t.Errorf("aspecto: %+v", a)
	}
	if s := find(r.Splits, "panel"); s.Kind != "split-x" || s.Err > 0.004 {
		t.Errorf("división: %+v", s)
	}
	if s := find(r.Splits, "izq"); s.Kind != "split-y" || s.Value != 1.5 {
		t.Errorf("división apilada: %+v", s)
	}
	if ts := find(r.TypeScale, "16→26"); ts.Value != 1.625 {
		t.Errorf("escala tipográfica: %+v", ts)
	}
	if r.MassVoid == nil || math.Abs(r.MassVoid.Value-184.0/116) > 1e-3 {
		t.Errorf("masa/vacío: %+v", r.MassVoid)
	}
	if r.MeanErr["aspect"] == 0 || r.MeanErr["split"] == 0 {
		t.Errorf("medias: %v", r.MeanErr)
	}
}

func TestVisualDNA(t *testing.T) {
	t.Parallel()
	master := solid(320, 200, color.NRGBA{250, 250, 250, 255})
	fill(master, image.Rect(16, 16, 112, 48), color.NRGBA{30, 90, 200, 255})
	nodes := []Node{
		{ID: "root", Role: "region", Box: [4]int{0, 0, 320, 200}},
		{ID: "b1", Parent: ptr("root"), Role: "button", Box: [4]int{16, 16, 96, 32}, FontPx: 16},
		{ID: "b2", Parent: ptr("root"), Role: "button", Box: [4]int{128, 16, 96, 32}, FontPx: 16},
	}
	m := capture(t, master, 1, nodes)
	d := BuildDNA([]*Capture{m})
	if d.Format != DNAFormat || len(d.Palette) < 2 || d.Spacing["16"] == 0 || len(d.FontPx) != 1 {
		t.Fatalf("huella: %+v", d)
	}
	// Ida y vuelta por JSON, como visual_dna.json en el repo.
	raw, _ := json.Marshal(d)
	var back DNA
	json.Unmarshal(raw, &back)
	if same, err := CompareDNA(back, m); err != nil || same.PaletteDistance != 0 || len(same.NewColors)+len(same.NewSpacing)+len(same.NewFontPx) != 0 {
		t.Fatalf("la maestra contra sí misma: %+v %v", same, err)
	}
	// Una pantalla nueva con un rojo que no existía, otra separación y otro tamaño.
	mut := solid(320, 200, color.NRGBA{250, 250, 250, 255})
	fill(mut, image.Rect(0, 150, 320, 200), color.NRGBA{220, 20, 20, 255})
	n2 := append([]Node{}, nodes...)
	n2[2] = Node{ID: "b2", Parent: ptr("root"), Role: "button", Box: [4]int{133, 16, 96, 32}, FontPx: 18}
	diff, err := CompareDNA(back, capture(t, mut, 1, n2))
	if err != nil || diff.PaletteDistance < 0.2 || len(diff.NewColors) == 0 || !containsInt(diff.NewSpacing, 21) || len(diff.NewFontPx) != 1 || diff.NewFontPx[0] != 18 {
		t.Fatalf("mutación: %+v %v", diff, err)
	}
	if _, err := CompareDNA(DNA{Format: "otro"}, m); err == nil {
		t.Fatal("formato desconocido")
	}
}

// IRIS no mide a ciegas: cualquier falta en la captura es un error.
func TestLoadCaptureRejects(t *testing.T) {
	t.Parallel()
	ok := []Node{{ID: "a", Role: "text", Box: [4]int{0, 0, 10, 10}}}
	cases := map[string]func(dir string){
		"sin meta.json":   func(d string) { os.Remove(filepath.Join(d, "meta.json")) },
		"sin screen.png":  func(d string) { os.Remove(filepath.Join(d, "screen.png")) },
		"contrato":        func(d string) { writeJSONFile(t, d, "tree.json", map[string]any{"contract": "x", "nodes": ok}) },
		"rol":             func(d string) { writeTree(t, d, []Node{{ID: "a", Role: "widget", Box: [4]int{0, 0, 1, 1}}}) },
		"id repetido":     func(d string) { writeTree(t, d, append(ok, ok[0])) },
		"caja vacía":      func(d string) { writeTree(t, d, []Node{{ID: "a", Role: "text", Box: [4]int{0, 0, 0, 5}}}) },
		"fuera":           func(d string) { writeTree(t, d, []Node{{ID: "a", Role: "text", Box: [4]int{500, 0, 5, 5}}}) },
		"tamaño distinto": func(d string) { writeMeta(t, d, 1, 99, 99) },
		"unidades css": func(d string) {
			writeJSONFile(t, d, "meta.json", map[string]any{"contract": Contract, "units": "css_px"})
		},
	}
	for name, breakIt := range cases {
		c := capture(t, solid(40, 30, color.NRGBA{0, 0, 0, 255}), 1, ok)
		breakIt(c.Dir)
		if _, err := LoadCapture(c.Dir); err == nil || !strings.Contains(err.Error(), "captura inválida") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOKLab(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		c       uint32
		l, a, b float64
	}{{0xffffff, 1, 0, 0}, {0x000000, 0, 0, 0}, {0xff0000, 0.6279554, 0.22486306, 0.1258463}} {
		l, a, b := OKLab(tc.c)
		if math.Abs(l-tc.l) > 1e-4 || math.Abs(a-tc.a) > 1e-4 || math.Abs(b-tc.b) > 1e-4 {
			t.Errorf("%06x: %v %v %v", tc.c, l, a, b)
		}
	}
}

// --- ayudas ---

func ptr(s string) *string { return &s }

func solid(w, h int, c color.NRGBA) *image.NRGBA {
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	fill(im, im.Bounds(), c)
	return im
}

func fill(im *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			im.SetNRGBA(x, y, c)
		}
	}
}

func capture(t *testing.T, im *image.NRGBA, scale float64, nodes []Node) *Capture {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "screen.png"))
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, im)
	f.Close()
	writeTree(t, dir, nodes)
	writeMeta(t, dir, scale, im.Bounds().Dx(), im.Bounds().Dy())
	c, err := LoadCapture(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeTree(t *testing.T, dir string, nodes []Node) {
	writeJSONFile(t, dir, "tree.json", map[string]any{"contract": Contract, "nodes": nodes})
}

func writeMeta(t *testing.T, dir string, scale float64, w, h int) {
	writeJSONFile(t, dir, "meta.json", map[string]any{"contract": Contract, "surface": "prueba", "scale": scale,
		"units": "screen_px", "screen": map[string]int{"width": w, "height": h}})
}

func writeJSONFile(t *testing.T, dir, name string, v any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
