package reviewers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	bfcore "blackfactory/pkg/bfcore"
)

func TestIrisRequired(t *testing.T) {
	t.Parallel()
	inicio := bfcore.IrisScreen{Name: "inicio", Path: "/", Width: 1440, Height: 1000, Files: []string{"web/templates/index.html", "web/static/app.css"}}
	panel := bfcore.IrisScreen{Name: "panel", Path: "/panel", Width: 1440, Height: 1000, Files: []string{"web/templates/panel/**"}}
	cfg := bfcore.ProjectConfig{Iris: &bfcore.IrisConfig{
		Server:  []string{"python3", "serve.py"},
		Ready:   "/health",
		Screens: []bfcore.IrisScreen{inicio, panel},
		NoScreen: []bfcore.IrisNoScreen{
			{Files: []string{"web/templates/email/*.html"}, Reason: "plantillas de correo, no se sirven"},
			{Files: []string{"web/templates/index.html"}, Reason: "no debe usarse: manda la pantalla"},
		},
	}}

	cases := []struct {
		name       string
		cfg        bfcore.ProjectConfig
		files      []string
		screens    []string
		unscreened []string
		exempt     []IrisExemption
	}{
		{name: "coincide un archivo", cfg: cfg, files: []string{"web/static/app.css", "main.go"}, screens: []string{"inicio"}},
		{name: "glob de pantalla", cfg: cfg, files: []string{"web/templates/panel/x/tabla.html"}, screens: []string{"panel"}},
		{name: "no coincide ninguno", cfg: cfg, files: []string{"main.go", "README.md"}},
		{name: "cfg sin iris", cfg: bfcore.ProjectConfig{}, files: []string{"web/static/app.css", "otro.html"}},
		{name: "html sin pantalla", cfg: cfg, files: []string{"web/otro.html", "main.go"}, unscreened: []string{"web/otro.html"}},
		{name: "archivo eximido", cfg: cfg, files: []string{"web/templates/email/alta.html"},
			exempt: []IrisExemption{{File: "web/templates/email/alta.html", Reason: "plantillas de correo, no se sirven"}}},
		{name: "manda la pantalla", cfg: cfg, files: []string{"web/templates/index.html"}, screens: []string{"inicio"}},
		{name: "sin repetir y en orden de configuración", cfg: cfg,
			files:   []string{"web/templates/panel/a.html", "web/static/app.css", `web\static\app.css`, "web/otro.html", "web/otro.html"},
			screens: []string{"inicio", "panel"}, unscreened: []string{"web/otro.html"}},
	}
	for _, tc := range cases {
		screens, unscreened, exempt := IrisRequired(tc.cfg, tc.files)
		var names []string
		for _, s := range screens {
			names = append(names, s.Name)
		}
		if !reflect.DeepEqual(names, tc.screens) {
			t.Errorf("%s: pantallas %v, quiero %v", tc.name, names, tc.screens)
		}
		if !reflect.DeepEqual(unscreened, tc.unscreened) {
			t.Errorf("%s: sin pantalla %v, quiero %v", tc.name, unscreened, tc.unscreened)
		}
		if !reflect.DeepEqual(exempt, tc.exempt) {
			t.Errorf("%s: exentos %v, quiero %v", tc.name, exempt, tc.exempt)
		}
	}

	// Las pantallas devueltas son copias: modificarlas no altera la configuración.
	screens, _, _ := IrisRequired(cfg, []string{"web/static/app.css"})
	if len(screens) != 1 || !reflect.DeepEqual(screens[0], inicio) {
		t.Fatalf("pantalla devuelta %+v, quiero %+v", screens, inicio)
	}
	screens[0].Files[0] = "cambiado"
	if cfg.Iris.Screens[0].Files[0] != "web/templates/index.html" {
		t.Error("IrisRequired comparte los files de la configuración")
	}
}

func TestVerifyIrisManifest(t *testing.T) {
	t.Parallel()
	const head = "0123456789abcdef0123456789abcdef01234567"
	const other = "fedcba9876543210fedcba9876543210fedcba98"
	screens := []bfcore.IrisScreen{{Name: "inicio", Path: "/"}, {Name: "panel", Path: "/panel"}}
	sentinels := []error{ErrIrisManifestMissing, ErrIrisManifestCommit, ErrIrisManifestScreen, ErrIrisManifestHash, ErrIrisManifestUnnamed}

	setup := func(t *testing.T, names ...string) string {
		t.Helper()
		task := t.TempDir()
		m := IrisManifest{Commit: head}
		for _, s := range screens {
			dir := filepath.Join(task, "iris", s.Name)
			writeIrisCapture(t, dir)
			if !slices.Contains(names, s.Name) {
				continue
			}
			h, err := IrisFileHashes(s.Name, dir)
			if err != nil {
				t.Fatal(err)
			}
			m.Screens = append(m.Screens, h)
		}
		if err := WriteIrisManifest(task, m); err != nil {
			t.Fatal(err)
		}
		return task
	}

	// Un manifiesto correcto pasa y se lee igual que se escribió.
	task := setup(t, "inicio", "panel")
	got, err := VerifyIrisManifest(task, head, screens)
	if err != nil {
		t.Fatalf("manifiesto correcto: %v", err)
	}
	if got.Commit != head || len(got.Screens) != 2 || got.Screens[0].Name != "inicio" || got.Screens[1].Name != "panel" {
		t.Fatalf("manifiesto leído %+v", got)
	}
	if read, err := ReadIrisManifest(task); err != nil || !reflect.DeepEqual(read, got) {
		t.Fatalf("ReadIrisManifest %+v, %v", read, err)
	}
	entries, err := os.ReadDir(task)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "iris" && e.Name() != IrisManifestFile {
			t.Errorf("WriteIrisManifest dejó un archivo temporal: %s", e.Name())
		}
	}

	cases := []struct {
		name     string
		task     func(t *testing.T) string
		head     string
		required []bfcore.IrisScreen // pantallas exigidas; nil = screens
		want     error
		quote    string
	}{
		{name: "falta el archivo", head: head, want: ErrIrisManifestMissing, task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			if err := os.Remove(filepath.Join(task, IrisManifestFile)); err != nil {
				t.Fatal(err)
			}
			return task
		}},
		{name: "otro commit", head: other, want: ErrIrisManifestCommit, task: func(t *testing.T) string {
			return setup(t, "inicio", "panel")
		}},
		{name: "falta una pantalla", head: head, want: ErrIrisManifestScreen, quote: "panel", task: func(t *testing.T) string {
			return setup(t, "inicio")
		}},
		{name: "un byte de screen.png", head: head, want: ErrIrisManifestHash, quote: "screen.png", task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			path := filepath.Join(task, "iris", "panel", "screen.png")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			data[len(data)-1] ^= 0x01
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			return task
		}},
		// Solo se exige inicio, pero panel está en iris.json: su huella también
		// se comprueba, porque el paquete la mide y la muestra.
		{name: "pantalla no exigida alterada", head: head, required: screens[:1], want: ErrIrisManifestHash, quote: `"panel", tree.json`, task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			path := filepath.Join(task, "iris", "panel", "tree.json")
			if err := os.WriteFile(path, []byte(`{"contract":"iris-capture/1","nodes":[]}`), 0o644); err != nil {
				t.Fatal(err)
			}
			return task
		}},
		{name: "pantalla no exigida sin archivos", head: head, required: screens[:1], want: ErrIrisManifestHash, quote: "panel", task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			if err := os.Remove(filepath.Join(task, "iris", "panel", "meta.json")); err != nil {
				t.Fatal(err)
			}
			return task
		}},
		// Solo se exige inicio, iris.json solo la nombra y iris/panel existe.
		{name: "carpeta no nombrada", head: head, required: screens[:1], want: ErrIrisManifestUnnamed, quote: `"panel"`, task: func(t *testing.T) string {
			return setup(t, "inicio")
		}},
		{name: "carpeta extra no nombrada", head: head, want: ErrIrisManifestUnnamed, quote: `"extra"`, task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			writeIrisCapture(t, filepath.Join(task, "iris", "extra"))
			return task
		}},
		{name: "carpeta vacía no nombrada", head: head, want: ErrIrisManifestUnnamed, quote: `"vacia"`, task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			if err := os.Mkdir(filepath.Join(task, "iris", "vacia"), 0o755); err != nil {
				t.Fatal(err)
			}
			return task
		}},
		{name: "captura directa no nombrada", head: head, want: ErrIrisManifestUnnamed, quote: "captura directa", task: func(t *testing.T) string {
			task := setup(t, "inicio", "panel")
			writeIrisCapture(t, filepath.Join(task, "iris"))
			return task
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			required := screens
			if tc.required != nil {
				required = tc.required
			}
			_, err := VerifyIrisManifest(tc.task(t), tc.head, required)
			if err == nil {
				t.Fatal("VerifyIrisManifest aceptó el manifiesto")
			}
			for _, s := range sentinels {
				if errors.Is(err, s) != (s == tc.want) {
					t.Fatalf("error %q: errors.Is(%q) = %v", err, s, errors.Is(err, s))
				}
			}
			if !strings.Contains(err.Error(), tc.quote) {
				t.Fatalf("error %q sin %q", err, tc.quote)
			}
		})
	}

	// Sin pantallas exigidas no se comprueban capturas, como antes: ni una
	// alterada ni una carpeta que iris.json no nombra detienen nada.
	loose := setup(t, "inicio")
	writeIrisCapture(t, filepath.Join(loose, "iris", "extra"))
	if err := os.WriteFile(filepath.Join(loose, "iris", "inicio", "tree.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, none := range [][]bfcore.IrisScreen{nil, {}} {
		if m, err := VerifyIrisManifest(loose, head, none); err != nil || m.Commit != head {
			t.Fatalf("sin pantallas exigidas: %+v, %v", m, err)
		}
	}
	if _, err := VerifyIrisManifest(loose, other, nil); !errors.Is(err, ErrIrisManifestCommit) {
		t.Fatalf("sin pantallas exigidas el commit se sigue comprobando: %v", err)
	}

	// Un manifiesto mal formado no se escribe.
	bad := t.TempDir()
	if err := WriteIrisManifest(bad, IrisManifest{Commit: "HEAD"}); !errors.Is(err, ErrIrisManifestInvalid) {
		t.Fatalf("commit inválido: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bad, IrisManifestFile)); !os.IsNotExist(err) {
		t.Fatalf("se escribió un manifiesto inválido: %v", err)
	}
}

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

func TestIrisScreenSHA256ChangesPacketID(t *testing.T) {
	t.Parallel()
	task, _ := fixture(t, nil)
	vault := emptyVault(t)
	dir := filepath.Join(task, "iris", "inicio")
	writeIrisCapture(t, dir)
	screenPath := filepath.Join(dir, "screen.png")
	treePath := filepath.Join(dir, "tree.json")
	treeBefore, err := os.ReadFile(treePath)
	if err != nil {
		t.Fatal(err)
	}

	first, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Iris) != 1 || first.Iris[0].ScreenSHA256 != irisTestSHA256(t, screenPath) {
		t.Fatalf("screen_sha256 ausente o incorrecto: %+v", first.Iris)
	}

	// Mismos píxeles con otra compresión: los bytes cambian, las medidas no.
	raw, err := os.ReadFile(screenPath)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var reencoded bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&reencoded, img); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(reencoded.Bytes(), raw) {
		t.Fatal("la recodificación no cambió los bytes de screen.png")
	}
	if err := os.WriteFile(screenPath, reencoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	second, err := Packet(task, vault, now)
	if err != nil {
		t.Fatal(err)
	}
	if treeAfter, err := os.ReadFile(treePath); err != nil || !bytes.Equal(treeAfter, treeBefore) {
		t.Fatalf("tree.json no debe cambiar: %v", err)
	}
	if len(second.Iris) != 1 {
		t.Fatalf("capturas %+v", second.Iris)
	}
	a, b := first.Iris[0], second.Iris[0]
	if a.ScreenSHA256 == b.ScreenSHA256 || b.ScreenSHA256 != irisTestSHA256(t, screenPath) {
		t.Fatalf("screen_sha256 no sigue a los bytes: %s → %s", a.ScreenSHA256, b.ScreenSHA256)
	}
	a.ScreenSHA256, b.ScreenSHA256 = "", ""
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("las medidas deben ser iguales:\n%+v\n%+v", a, b)
	}
	if first.ID == second.ID {
		t.Fatalf("cambiar solo screen.png debe cambiar el identificador del paquete: %s", first.ID)
	}
	saved, err := readPacket(task)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Iris) != 1 || saved.Iris[0].ScreenSHA256 != second.Iris[0].ScreenSHA256 {
		t.Fatalf("packet.json sin screen_sha256: %+v", saved.Iris)
	}
}

func irisTestSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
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

// irisBaseConfig es un .blackfactory.json de la base con dos pantallas y una
// exención; el servidor nunca se arranca en estas pruebas.
const irisBaseConfig = `{"iris": {"server": ["node", "serve.js"], "ready": "/salud",
  "screens": [
    {"name": "inicio", "path": "/", "files": ["web/index.html"]},
    {"name": "panel", "path": "/panel", "files": ["web/panel/**"]}
  ],
  "no_screen": [{"files": ["web/email/*.html"], "reason": "plantillas de correo, no se sirven"}]
}}
`

// writeIrisTask escribe las capturas de las dos pantallas en <tarea>/iris y un
// iris.json del commit dado con las huellas de las pantallas listadas.
func writeIrisTask(t *testing.T, task, commit string, names ...string) {
	t.Helper()
	m := IrisManifest{Commit: commit}
	for _, name := range []string{"inicio", "panel"} {
		dir := filepath.Join(task, "iris", name)
		writeIrisCapture(t, dir)
		if !slices.Contains(names, name) {
			continue
		}
		h, err := IrisFileHashes(name, dir)
		if err != nil {
			t.Fatal(err)
		}
		m.Screens = append(m.Screens, h)
	}
	if err := WriteIrisManifest(task, m); err != nil {
		t.Fatal(err)
	}
}

func TestComputeIrisRequiresManifest(t *testing.T) {
	t.Parallel()
	changed := map[string]string{
		"web/index.html":       "<h1>inicio</h1>\n",
		"web/panel/tabla.html": "<table></table>\n",
		"web/email/alta.html":  "<p>alta</p>\n",
		"main.go":              "package main\n",
	}
	withFiles := func(extra map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range changed {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	const other = "fedcba9876543210fedcba9876543210fedcba98"

	// Con el manifiesto correcto, el paquete se genera y guarda el commit y la exención.
	t.Run("manifiesto correcto", func(t *testing.T) {
		task, wt := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig}, changed)
		head := revParse(t, wt, "HEAD")
		writeIrisTask(t, task, head, "inicio", "panel")
		p, err := Packet(task, emptyVault(t), now)
		if err != nil {
			t.Fatalf("con iris.json del HEAD el paquete debe generarse: %v", err)
		}
		want := []IrisExemption{{File: "web/email/alta.html", Reason: "plantillas de correo, no se sirven"}}
		if p.IrisCommit != head || p.IrisCommit != p.Head || !reflect.DeepEqual(p.IrisExempt, want) {
			t.Fatalf("IrisCommit=%q (HEAD %q), IrisExempt=%+v", p.IrisCommit, head, p.IrisExempt)
		}
		if len(p.Iris) != 2 {
			t.Fatalf("measureIris debe seguir midiendo las capturas: %+v", p.Iris)
		}
		saved, err := readPacket(task)
		if err != nil || saved.IrisCommit != head || !reflect.DeepEqual(saved.IrisExempt, want) {
			t.Fatalf("packet.json sin iris_commit o iris_exempt: %+v, %v", saved, err)
		}
		recomputed, err := Compute(task, emptyVault(t), now)
		if err != nil || recomputed.IrisCommit != head || !reflect.DeepEqual(recomputed.IrisExempt, want) {
			t.Fatalf("Compute: %+v, %v", recomputed, err)
		}
	})

	cases := []struct {
		name  string
		extra map[string]string
		setup func(t *testing.T, task, head string)
		want  error  // centinela de VerifyIrisManifest; nil si es por interfaz sin pantalla
		quote string // texto que debe aparecer en el error
	}{
		{name: "sin iris.json", want: ErrIrisManifestMissing, quote: "iris.json",
			setup: func(t *testing.T, task, head string) {
				for _, name := range []string{"inicio", "panel"} {
					writeIrisCapture(t, filepath.Join(task, "iris", name))
				}
			}},
		{name: "iris.json de otro commit", want: ErrIrisManifestCommit, quote: "otro commit",
			setup: func(t *testing.T, task, head string) { writeIrisTask(t, task, other, "inicio", "panel") }},
		{name: "iris.json incompleto", want: ErrIrisManifestScreen, quote: "panel",
			setup: func(t *testing.T, task, head string) { writeIrisTask(t, task, head, "inicio") }},
		{name: "huella distinta", want: ErrIrisManifestHash, quote: "screen.png",
			setup: func(t *testing.T, task, head string) {
				writeIrisTask(t, task, head, "inicio", "panel")
				path := filepath.Join(task, "iris", "inicio", "screen.png")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data[len(data)-1] ^= 0x01
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "html sin pantalla con manifiesto válido", extra: map[string]string{"web/otro.html": "<p>x</p>\n"},
			quote: "IRIS: interfaz sin pantalla declarada: web/otro.html",
			setup: func(t *testing.T, task, head string) { writeIrisTask(t, task, head, "inicio", "panel") }},
		{name: "html sin pantalla sin capturas", extra: map[string]string{"web/otro.html": "<p>x</p>\n"},
			quote: "IRIS: interfaz sin pantalla declarada: web/otro.html",
			setup: func(t *testing.T, task, head string) {}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task, wt := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig}, withFiles(tc.extra))
			tc.setup(t, task, revParse(t, wt, "HEAD"))
			vault := emptyVault(t)
			_, err := Compute(task, vault, now)
			if err == nil {
				t.Fatal("Compute aceptó el paquete")
			}
			if !strings.HasPrefix(err.Error(), "IRIS: ") || !strings.Contains(err.Error(), tc.quote) {
				t.Fatalf("error %q sin el prefijo «IRIS: » o sin %q", err, tc.quote)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error %q: quiero %v", err, tc.want)
			}
			// Generado a mano (review packet), también falla y no escribe nada.
			if _, err := Packet(task, vault, now); err == nil || !strings.Contains(err.Error(), tc.quote) {
				t.Fatalf("Packet: %v", err)
			}
			if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); !os.IsNotExist(err) {
				t.Fatalf("no debe escribirse un paquete: %v", err)
			}
		})
	}

	// Huellas completas: con pantallas exigidas, una pantalla de iris.json no
	// exigida y alterada, o una carpeta que iris.json no nombra, detienen el
	// paquete aunque las exigidas estén bien.
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, task, head string)
		want  error
		quote string
	}{
		{name: "pantalla no exigida alterada", want: ErrIrisManifestHash, quote: `"panel", screen.png`,
			setup: func(t *testing.T, task, head string) {
				writeIrisTask(t, task, head, "inicio", "panel")
				path := filepath.Join(task, "iris", "panel", "screen.png")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data[len(data)-1] ^= 0x01
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "carpeta no nombrada", want: ErrIrisManifestUnnamed, quote: `"panel"`,
			setup: func(t *testing.T, task, head string) { writeIrisTask(t, task, head, "inicio") }},
	} {
		t.Run("solo inicio exigida: "+tc.name, func(t *testing.T) {
			task, wt := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig},
				map[string]string{"web/index.html": "<h1>inicio</h1>\n", "main.go": "package main\n"})
			tc.setup(t, task, revParse(t, wt, "HEAD"))
			vault := emptyVault(t)
			_, err := Compute(task, vault, now)
			if !errors.Is(err, tc.want) || !strings.HasPrefix(err.Error(), "IRIS: ") || !strings.Contains(err.Error(), tc.quote) {
				t.Fatalf("Compute: %v; quiero %v con %q", err, tc.want, tc.quote)
			}
			if _, err := Packet(task, vault, now); !errors.Is(err, tc.want) {
				t.Fatalf("Packet: %v; quiero %v", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(task, "review", "packet.json")); !os.IsNotExist(err) {
				t.Fatalf("no debe escribirse un paquete: %v", err)
			}
		})
	}

	// Sin pantallas exigidas (con bloque iris), las capturas puestas a mano se
	// siguen midiendo como hoy: sin iris.json y con carpetas que nada nombra.
	t.Run("sin pantallas exigidas con capturas a mano", func(t *testing.T) {
		task, _ := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig}, map[string]string{"main.go": "package main\n"})
		for _, name := range []string{"a-mano", "otra"} {
			writeIrisCapture(t, filepath.Join(task, "iris", name))
		}
		p, err := Packet(task, emptyVault(t), now)
		if err != nil || p.IrisCommit != "" || len(p.Iris) != 2 || p.Iris[0].Name != "a-mano" || p.Iris[1].Name != "otra" {
			t.Fatalf("capturas a mano sin pantallas exigidas: %+v, %v", p.Iris, err)
		}
	})

	// Un cambio sin archivos de pantalla ni interfaz no exige iris.json.
	t.Run("sin pantallas exigidas", func(t *testing.T) {
		task, _ := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig}, map[string]string{"main.go": "package main\n"})
		p, err := Compute(task, emptyVault(t), now)
		if err != nil || p.IrisCommit != "" || p.IrisExempt != nil {
			t.Fatalf("sin pantallas exigidas: %+v, %v", p, err)
		}
	})

	// Sin el bloque iris en la base nada cambia: ni un .html sin pantalla ni la
	// falta de iris.json detienen el paquete, y packet.json no gana campos.
	t.Run("sin bloque iris", func(t *testing.T) {
		task, _ := fixtureWithBase(t, nil, withFiles(map[string]string{"web/otro.html": "<p>x</p>\n"}))
		p, err := Packet(task, emptyVault(t), now)
		if err != nil || p.IrisCommit != "" || p.IrisExempt != nil {
			t.Fatalf("sin bloque iris: %+v, %v", p, err)
		}
		raw, err := os.ReadFile(filepath.Join(task, "review", "packet.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"iris_commit"`, `"iris_exempt"`} {
			if bytes.Contains(raw, []byte(key)) {
				t.Errorf("packet.json sin bloque iris contiene %s", key)
			}
		}
	})
}

// La sección IRIS de packet.md da a los revisores la ruta absoluta de cada
// screen.png, el commit capturado completo y cada exención con su motivo literal.
func TestPacketMDIrisSection(t *testing.T) {
	t.Parallel()
	changed := map[string]string{
		"web/index.html":       "<h1>inicio</h1>\n",
		"web/panel/tabla.html": "<table></table>\n",
		"web/email/alta.html":  "<p>alta</p>\n",
	}
	task, wt := fixtureWithBase(t, map[string]string{".blackfactory.json": irisBaseConfig}, changed)
	head := revParse(t, wt, "HEAD")
	writeIrisTask(t, task, head, "inicio", "panel")
	if _, err := Packet(task, emptyVault(t), now); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(task, "review", "packet.md"))
	if err != nil {
		t.Fatal(err)
	}
	md := string(raw)
	absTask, err := filepath.Abs(task)
	if err != nil {
		t.Fatal(err)
	}
	screen := filepath.Join(absTask, "iris", "inicio", "screen.png")
	if !filepath.IsAbs(screen) {
		t.Fatalf("ruta no absoluta %q", screen)
	}
	if len(head) != 40 {
		t.Fatalf("HEAD %q no es un commit completo", head)
	}
	start := strings.Index(md, "## Medición óptica IRIS")
	if start < 0 {
		t.Fatalf("packet.md sin sección IRIS:\n%s", md)
	}
	section, _, _ := strings.Cut(md[start+1:], "\n## ")
	for _, want := range []string{
		"- Imagen: " + screen + "\n",
		"- Imagen: " + filepath.Join(absTask, "iris", "panel", "screen.png") + "\n",
		"- Commit capturado: " + head + " ",
		"- Eximido por no_screen: web/email/alta.html — motivo: plantillas de correo, no se sirven\n",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("falta %q en la sección IRIS de packet.md:\n%s", want, section)
		}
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
