package reviewers

import (
	"bytes"
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"blackfactory/iris/optics"
)

func TestIrisUIReviewers(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"x.tscn", "y.gdshader", "scenes/a.go", "ui/b.go", "game/scenes/a.gd", "src/UI/b.go"} {
		a := AssessDiff("", []string{path}, nil, nil)
		if !a.UI || !slices.Contains(a.Required, RoleUX) || !slices.Contains(a.Required, RoleUI) {
			t.Errorf("%s: UI=%v, revisores=%v", path, a.UI, a.Required)
		}
	}
	for _, path := range []string{"gui/b.go", "cutscenes/a.go", "x.tscn.bak"} {
		if AssessDiff("", []string{path}, nil, nil).UI {
			t.Errorf("%s no es una ruta de interfaz", path)
		}
	}
}

// El botón ocupa 16×8 y tiene 32 píxeles de tinta sobre fondo blanco.
func writeIrisCapture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, 16, 8))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(4, 2, 12, 6), image.Black, image.Point{}, draw.Src)
	var screen bytes.Buffer
	if err := png.Encode(&screen, img); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"screen.png": screen.Bytes(),
		"meta.json":  []byte(`{"contract":"iris-capture/1","surface":"menu","scale":1,"units":"screen_px","screen":{"width":16,"height":8}}`),
		"tree.json":  []byte(`{"contract":"iris-capture/1","nodes":[{"id":"ok","role":"button","box":[0,0,16,8],"font_px":16}]}`),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPacketIrisMetrics(t *testing.T) {
	t.Parallel()
	// La maestra es totalmente blanca, sin el botón de la captura.
	master := &optics.Capture{Image: &optics.RGB{W: 1, H: 1, Pix: []byte{255, 255, 255, 255}}}
	master.Meta.Surface = "inicio"
	dna, err := json.Marshal(optics.BuildDNA([]*optics.Capture{master}))
	if err != nil {
		t.Fatal(err)
	}
	task, _ := fixtureWithBase(t, map[string]string{"visual_dna.json": string(dna)}, map[string]string{"visual_dna.json": "roto"})
	vault := emptyVault(t)
	for _, name := range []string{"zeta", "alfa"} {
		writeIrisCapture(t, filepath.Join(task, "iris", name))
	}
	p, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := readPacket(task)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Iris) != 2 || saved.Iris[0].Name != "alfa" || saved.Iris[1].Name != "zeta" {
		t.Fatalf("capturas de packet.json sin ordenar o incompletas: %+v", saved.Iris)
	}
	for _, m := range saved.Iris {
		if len(m.Ink) != 1 || m.Ink[0].Fill != 0.25 || m.Grid.Edges != 4 || m.Grid.OnGrid != 4 ||
			len(m.Phi.Aspects) != 1 || m.Phi.Aspects[0].Value != 2 || m.Phi.MassVoid == nil || m.Phi.MassVoid.Value != 3 ||
			m.DNA == nil || m.DNA.PaletteDistance != 0.25 || !slices.Equal(m.DNA.NewFontPx, []float64{16}) {
			t.Fatalf("métricas incorrectas en packet.json: %+v", m)
		}
	}
	recomputed, err := Compute(task, vault, now)
	if err != nil || !reflect.DeepEqual(saved.Iris, recomputed.Iris) || !reflect.DeepEqual(saved.Iris, p.Iris) {
		t.Fatalf("las medidas guardadas y recalculadas difieren: %+v, %v", recomputed.Iris, err)
	}
	md, err := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Medición óptica IRIS", "alfa", "zeta", "Ink", "0.2500", "Grid", "4/4", "Phi", "vacío/tinta 3", "DNA", "distancia de paleta 0.25"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("falta %q en packet.md:\n%s", want, md)
		}
	}
}

func TestPacketIrisOptionalAndDirect(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, map[string]string{"x.tscn": "escena", "visual_dna.json": "fuera de la base"})
	vault := emptyVault(t)
	p, err := Packet(task, vault, now)
	if err != nil || len(p.Iris) != 0 {
		t.Fatalf("sin carpeta iris: %+v, %v", p.Iris, err)
	}
	md, err := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if err != nil || strings.Contains(string(md), "Medición óptica IRIS") {
		t.Fatalf("packet.md sin capturas: %s, %v", md, err)
	}
	writeIrisCapture(t, filepath.Join(task, "iris"))
	direct, err := Packet(task, vault, now)
	if err != nil || len(direct.Iris) != 1 || direct.Iris[0].DNA != nil || direct.ID == p.ID {
		t.Fatalf("captura directa sin DNA en la base: %+v, %v", direct.Iris, err)
	}
	// Otro id de nodo mantiene las cifras del resumen pero cambia el detalle.
	path := filepath.Join(task, "iris", "tree.json")
	tree, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(tree, []byte(`"ok"`), []byte(`"salir"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := Packet(task, vault, now)
	if err != nil || changed.ID == direct.ID {
		t.Fatalf("el detalle de IRIS debe cambiar la huella: %s, %v", changed.ID, err)
	}
}

func TestPacketIrisInvalidTree(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, nil)
	dir := filepath.Join(task, "iris")
	writeIrisCapture(t, dir)
	tree := `{"contract":"iris-capture/1","nodes":[{"id":"ok","role":"desconocido","box":[0,0,16,8]}]}`
	if err := os.WriteFile(filepath.Join(dir, "tree.json"), []byte(tree), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Packet(task, emptyVault(t), now); err == nil || !strings.Contains(err.Error(), "desconocido") {
		t.Fatalf("se esperaba el error de validación de optics: %v", err)
	}
}

func TestPacketIrisFailsClosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, dna, want string }{
		{"captura incompleta", "", "zeta"},
		{"JSON roto", "{", "visual_dna.json"},
		{"formato desconocido", `{"format":"otro","sources":["a"],"palette":{"L0 a4 b4":1},"spacing":{},"font_px":[]}`, "visual_dna.json"},
		{"huella incompleta", `{"format":"iris-visual-dna/1"}`, "visual_dna.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := map[string]string{}
			if tc.dna != "" {
				base["visual_dna.json"] = tc.dna
			}
			task, _ := fixtureWithBase(t, base, nil)
			writeIrisCapture(t, filepath.Join(task, "iris", "alfa"))
			if tc.dna == "" {
				if err := os.Mkdir(filepath.Join(task, "iris", "zeta"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Packet(task, emptyVault(t), now); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("se esperaba un error de %s, obtenido %v", tc.want, err)
			}
			if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); !os.IsNotExist(err) {
				t.Fatalf("no debe escribirse un paquete parcial: %v", err)
			}
		})
	}
}
