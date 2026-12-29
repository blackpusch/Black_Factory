package orchestrator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	builder "blackfactory/builder"
	bfcore "blackfactory/pkg/bfcore"
	reviewers "blackfactory/reviewers"
)

// irisHelperArg activa TestIrisHelperServer como servidor de muestra simulado.
const irisHelperArg = "iris-helper-server"

// TestIrisHelperServer no es una prueba: es el servidor HTTP que lanza el
// script sh simulado de TestIrisStartServer. Espera un poco, escucha en
// 127.0.0.1:$IRIS_PORT y responde 200 solo en /listo.
func TestIrisHelperServer(t *testing.T) {
	if !slices.Contains(os.Args, irisHelperArg) {
		t.Skip("solo se usa como servidor simulado de IRIS")
	}
	port := os.Getenv("IRIS_PORT")
	time.Sleep(400 * time.Millisecond) // obliga a esperar a ready
	mux := http.NewServeMux()
	mux.HandleFunc("/listo", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Println("iris-helper: listen:", err)
		os.Exit(9)
	}
	fmt.Printf("iris-helper escuchando en %s\n", port)
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func TestIrisStartServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el servidor simulado usa sh")
	}
	old := irisReadyPollInterval
	irisReadyPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { irisReadyPollInterval = old })

	newWorktree := func(t *testing.T) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "iris-dir-marker"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	cfgFor := func(server []string, timeout int) bfcore.IrisConfig {
		return bfcore.IrisConfig{
			Server:              server,
			Ready:               "/listo",
			StartTimeoutSeconds: timeout,
			Screens:             []bfcore.IrisScreen{{Name: "inicio", Path: "/", Files: []string{"web/**"}}},
		}
	}
	wantCaptureErr := func(t *testing.T, srv *irisServer, err error) *irisCaptureError {
		t.Helper()
		if err == nil {
			srv.stop()
			t.Fatal("se esperaba un error de captura")
		}
		if srv != nil {
			t.Fatalf("con error no debe devolverse servidor")
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) {
			t.Fatalf("error de tipo %T, se esperaba *irisCaptureError: %v", err, err)
		}
		if ce.Screen != "inicio" {
			t.Fatalf("pantalla %q, se esperaba inicio", ce.Screen)
		}
		if !strings.HasPrefix(err.Error(), "IRIS: no se pudo capturar la pantalla inicio: ") {
			t.Fatalf("mensaje sin el prefijo literal: %q", err.Error())
		}
		return ce
	}

	t.Run("exito", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		wt := newWorktree(t)
		script := `test -f ./iris-dir-marker || { echo "dir incorrecto" >&2; exit 7; }
test -n "$IRIS_PORT" || { echo "sin IRIS_PORT" >&2; exit 8; }
echo "sh: puerto=$IRIS_PORT"
exec "$0" -test.run='^TestIrisHelperServer$' -- ` + irisHelperArg
		srv, err := irisStartServer(context.Background(), wt, cfgFor([]string{"sh", "-c", script, exe}, 20), "inicio")
		if err != nil {
			var ce *irisCaptureError
			if errors.As(err, &ce) {
				t.Fatalf("arranque: %v\nsalida:\n%s", err, ce.Output)
			}
			t.Fatalf("arranque: %v", err)
		}
		defer srv.stop()

		// Al volver, ready ya responde 200 en el puerto de IRIS_PORT.
		resp, err := http.Get(srv.baseURL() + "/listo")
		if err != nil {
			t.Fatalf("ready no responde tras el arranque: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("ready respondió %d", resp.StatusCode)
		}
		// Esperar la línea del servidor (la escritura es asíncrona).
		port := strconv.Itoa(srv.port)
		var out string
		for i := 0; i < 50; i++ {
			out = srv.out.String()
			if strings.Contains(out, "iris-helper escuchando en "+port) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !strings.Contains(out, "sh: puerto="+port) || !strings.Contains(out, "iris-helper escuchando en "+port) {
			t.Fatalf("el servidor no recibió IRIS_PORT=%s; salida:\n%s", port, out)
		}

		srv.stop()
		if !srv.exited() {
			t.Fatal("stop no esperó al proceso")
		}
		if _, err := http.Get(srv.baseURL() + "/listo"); err == nil {
			t.Fatal("el servidor sigue respondiendo tras stop")
		}
	})

	t.Run("termina-antes", func(t *testing.T) {
		start := time.Now()
		srv, err := irisStartServer(context.Background(), newWorktree(t),
			cfgFor([]string{"sh", "-c", "echo boom-servidor >&2; exit 3"}, 30), "inicio")
		ce := wantCaptureErr(t, srv, err)
		if !strings.Contains(ce.Reason, "terminó antes") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		if !strings.Contains(ce.ServerOutput, "boom-servidor") {
			t.Fatalf("la salida no se conservó: %q", ce.ServerOutput)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("tardó %s: no detectó que el proceso terminó", d)
		}
	})

	t.Run("nunca-responde", func(t *testing.T) {
		start := time.Now()
		srv, err := irisStartServer(context.Background(), newWorktree(t),
			cfgFor([]string{"sh", "-c", "echo esperando; sleep 30"}, 1), "inicio")
		ce := wantCaptureErr(t, srv, err)
		d := time.Since(start)
		if d < time.Second {
			t.Fatalf("falló en %s, antes de start_timeout_seconds", d)
		}
		if d > 10*time.Second {
			t.Fatalf("tardó %s: no respetó start_timeout_seconds", d)
		}
		if !strings.Contains(ce.Reason, "no respondió 200") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		if !strings.Contains(ce.ServerOutput, "esperando") {
			t.Fatalf("la salida no se conservó: %q", ce.ServerOutput)
		}
	})

	t.Run("bufer-limitado", func(t *testing.T) {
		b := newIrisTailBuffer(8)
		_, _ = b.Write([]byte("abcdef"))
		_, _ = b.Write([]byte("ghijkl"))
		if got := b.String(); !strings.HasSuffix(got, "efghijkl") || strings.Contains(got, "abcd") {
			t.Fatalf("búfer: %q", got)
		}
		_, _ = b.Write([]byte("0123456789"))
		if got := b.String(); !strings.HasSuffix(got, "23456789") {
			t.Fatalf("búfer: %q", got)
		}
	})
}

// irisFakeCapture es el programa de captura simulado (lo ejecuta sh): añade
// sus argumentos a LOG (uno por línea, cada ejecución termina en «---»); con
// --surface rota sale con 1; con --surface vacia sale con 0 sin escribir
// nada; en otro caso crea la salida con screen.png, tree.json y meta.json.
const irisFakeCapture = `log='LOG'
{ for a in "$@"; do printf '%s\n' "$a"; done; echo ---; } >> "$log"
out="$2"; surface=""; prev=""
for a in "$@"; do
  if [ "$prev" = "--surface" ]; then surface="$a"; fi
  prev="$a"
done
if [ "$surface" = "rota" ]; then echo "fallo-captura $surface" >&2; exit 1; fi
if [ "$surface" = "vacia" ]; then exit 0; fi
mkdir "$out" || exit 1
printf '\211PNG\r\n\032\n%s' "$surface" > "$out/screen.png"
printf '{"nodes":[],"surface":"%s"}' "$surface" > "$out/tree.json"
printf '{"project":"x","surface":"%s"}' "$surface" > "$out/meta.json"
`

func TestIrisCaptureScreenArgs(t *testing.T) {
	// Valores por defecto de las variables del paquete.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := irisPython(), filepath.Join(home, ".blackfactory", "iris", "venv", "bin", "python"); got != want {
		t.Fatalf("irisPython() = %q, se esperaba %q", got, want)
	}
	root := filepath.Join(t.TempDir(), "fabrica")
	if got, want := irisScript(root), filepath.Join(root, "IRIS", "web", "iris_web.py"); got != want {
		t.Fatalf("irisScript() = %q, se esperaba %q", got, want)
	}
	if runtime.GOOS == "windows" {
		t.Skip("el programa de captura simulado usa sh")
	}

	scripts := t.TempDir()
	logPath := filepath.Join(scripts, "args.log")
	scriptPath := filepath.Join(scripts, "captura.sh")
	if err := os.WriteFile(scriptPath, []byte(strings.Replace(irisFakeCapture, "LOG", logPath, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPy, oldScript := irisPython, irisScript
	t.Cleanup(func() { irisPython, irisScript = oldPy, oldScript })
	var gotRoot string
	irisPython = func() string { return "sh" }
	irisScript = func(factoryRoot string) string { gotRoot = factoryRoot; return scriptPath }

	readRuns := func(t *testing.T) [][]string {
		t.Helper()
		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("el programa simulado no registró argumentos: %v", err)
		}
		var runs [][]string
		var cur []string
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if line == "---" {
				runs = append(runs, cur)
				cur = nil
				continue
			}
			cur = append(cur, line)
		}
		return runs
	}
	tmpDirs := func(t *testing.T, taskDir string) []string {
		t.Helper()
		m, err := filepath.Glob(filepath.Join(taskDir, irisTmpPattern))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	const base = "http://127.0.0.1:4567"

	t.Run("argumentos-y-salida", func(t *testing.T) {
		_ = os.Remove(logPath)
		taskDir := t.TempDir()
		screens := []bfcore.IrisScreen{
			{Name: "inicio", Path: "/", Files: []string{"web/**"}},
			{Name: "panel", Path: "/panel?vista=1", Width: 800, Height: 600, Files: []string{"web/panel/**"}},
		}
		tmp, hashes, err := irisCaptureScreens(context.Background(), root, "demo", taskDir, base, screens)
		if err != nil {
			var ce *irisCaptureError
			if errors.As(err, &ce) {
				t.Fatalf("captura: %v\nsalida:\n%s", err, ce.Output)
			}
			t.Fatalf("captura: %v", err)
		}
		if gotRoot != root {
			t.Fatalf("irisScript recibió %q, se esperaba FactoryRoot %q", gotRoot, root)
		}
		if filepath.Dir(tmp) != taskDir || !strings.HasPrefix(filepath.Base(tmp), ".iris-tmp-") {
			t.Fatalf("carpeta temporal %q fuera de <tarea>/.iris-tmp-*", tmp)
		}
		if got := tmpDirs(t, taskDir); len(got) != 1 || got[0] != tmp {
			t.Fatalf("carpetas temporales %v, se esperaba solo %s", got, tmp)
		}
		want := [][]string{
			{base + "/", filepath.Join(tmp, "inicio"), "--project", "demo", "--surface", "inicio", "--width", "1440", "--height", "1000"},
			{base + "/panel?vista=1", filepath.Join(tmp, "panel"), "--project", "demo", "--surface", "panel", "--width", "800", "--height", "600"},
		}
		runs := readRuns(t)
		if len(runs) != len(want) {
			t.Fatalf("%d ejecuciones, se esperaban %d: %q", len(runs), len(want), runs)
		}
		for i := range want {
			if !slices.Equal(runs[i], want[i]) {
				t.Fatalf("argumentos de la ejecución %d:\n got %q\nwant %q", i, runs[i], want[i])
			}
		}
		if len(hashes) != 2 || hashes[0].Name != "inicio" || hashes[1].Name != "panel" {
			t.Fatalf("huellas: %+v", hashes)
		}
		for _, h := range hashes {
			dir := filepath.Join(tmp, h.Name)
			if err := irisValidateCapture(dir); err != nil {
				t.Fatalf("captura %s inválida: %v", h.Name, err)
			}
			sum := sha256.Sum256(irisMustRead(t, filepath.Join(dir, "screen.png")))
			if h.ScreenPNG != hex.EncodeToString(sum[:]) {
				t.Fatalf("huella de screen.png de %s incorrecta", h.Name)
			}
			if h.TreeJSON == "" || h.MetaJSON == "" || h.TreeJSON == h.MetaJSON {
				t.Fatalf("huellas de %s: %+v", h.Name, h)
			}
		}
		if _, err := os.Lstat(filepath.Join(taskDir, "iris")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("la captura no debe crear <tarea>/iris: %v", err)
		}
	})

	t.Run("sale-con-1", func(t *testing.T) {
		_ = os.Remove(logPath)
		taskDir := t.TempDir()
		screens := []bfcore.IrisScreen{
			{Name: "inicio", Path: "/", Files: []string{"web/**"}},
			{Name: "rota", Path: "/rota", Files: []string{"web/rota/**"}},
		}
		tmp, hashes, err := irisCaptureScreens(context.Background(), root, "demo", taskDir, base, screens)
		if err == nil {
			t.Fatalf("se esperaba un fallo; tmp=%s huellas=%+v", tmp, hashes)
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) {
			t.Fatalf("error de tipo %T, se esperaba *irisCaptureError: %v", err, err)
		}
		if ce.Screen != "rota" {
			t.Fatalf("pantalla %q, se esperaba rota", ce.Screen)
		}
		if !strings.HasPrefix(err.Error(), "IRIS: no se pudo capturar la pantalla rota: ") {
			t.Fatalf("mensaje sin el nombre de la pantalla: %q", err.Error())
		}
		if !strings.Contains(ce.Reason, "código 1") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		if !strings.Contains(ce.Output, "fallo-captura rota") {
			t.Fatalf("la salida del programa no se conservó: %q", ce.Output)
		}
		if got := tmpDirs(t, taskDir); len(got) != 0 {
			t.Fatalf("quedaron carpetas temporales: %v", got)
		}
		if runs := readRuns(t); len(runs) != 2 {
			t.Fatalf("%d ejecuciones, se esperaban 2", len(runs))
		}
	})

	t.Run("sin-archivos", func(t *testing.T) {
		taskDir := t.TempDir()
		_, _, err := irisCaptureScreens(context.Background(), root, "demo", taskDir, base,
			[]bfcore.IrisScreen{{Name: "vacia", Path: "/", Files: []string{"web/**"}}})
		var ce *irisCaptureError
		if !errors.As(err, &ce) || ce.Screen != "vacia" {
			t.Fatalf("se esperaba un fallo de la pantalla vacia: %v", err)
		}
	})
}

func TestIrisCaptureDirtyWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el servidor y el programa de captura simulados usan sh")
	}
	old := irisReadyPollInterval
	irisReadyPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { irisReadyPollInterval = old })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	scripts := t.TempDir()
	logPath := filepath.Join(scripts, "args.log")
	scriptPath := filepath.Join(scripts, "captura.sh")
	if err := os.WriteFile(scriptPath, []byte(strings.Replace(irisFakeCapture, "LOG", logPath, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPy, oldScript := irisPython, irisScript
	t.Cleanup(func() { irisPython, irisScript = oldPy, oldScript })
	irisPython = func() string { return "sh" }
	irisScript = func(string) string { return scriptPath }

	const original = "<h1>inicio</h1>\n"
	newRepo := func(t *testing.T) (repo, head string) {
		t.Helper()
		repo = t.TempDir()
		git(t, repo, "init", "-q", "-b", "main")
		git(t, repo, "config", "user.email", "t@t")
		git(t, repo, "config", "user.name", "t")
		git(t, repo, "config", "commit.gpgsign", "false")
		if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "web", "index.html"), []byte(original), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-qm", "inicial")
		return repo, git(t, repo, "rev-parse", "HEAD")
	}
	helper := `exec "$0" -test.run='^TestIrisHelperServer$' -- ` + irisHelperArg
	cfgFor := func(script string, args ...string) bfcore.IrisConfig {
		return bfcore.IrisConfig{
			Server:              append([]string{"sh", "-c", script, exe}, args...),
			Ready:               "/listo",
			StartTimeoutSeconds: 20,
			Screens:             []bfcore.IrisScreen{{Name: "inicio", Path: "/", Files: []string{"web/**"}}},
		}
	}
	wantCaptureErr := func(t *testing.T, err error, taskDir string, wants ...string) *irisCaptureError {
		t.Helper()
		var ce *irisCaptureError
		if !errors.As(err, &ce) {
			t.Fatalf("error de tipo %T, se esperaba *irisCaptureError: %v", err, err)
		}
		if !strings.HasPrefix(err.Error(), "IRIS: no se pudo capturar la pantalla inicio: ") {
			t.Fatalf("mensaje sin el prefijo literal: %q", err.Error())
		}
		for _, w := range wants {
			if !strings.Contains(err.Error(), w) {
				t.Fatalf("el mensaje no contiene %q: %q", w, err.Error())
			}
		}
		if m, _ := filepath.Glob(filepath.Join(taskDir, irisTmpPattern)); len(m) != 0 {
			t.Fatalf("quedaron carpetas temporales: %v", m)
		}
		if _, err := os.Lstat(filepath.Join(taskDir, "iris")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("un fallo no debe crear <tarea>/iris: %v", err)
		}
		return ce
	}
	screens := cfgFor("").Screens

	t.Run("servidor-modifica-versionado", func(t *testing.T) {
		repo, head := newRepo(t)
		taskDir := t.TempDir()
		_ = os.Remove(logPath)
		script := "printf 'cambiado por el servidor\\n' >> web/index.html\n" + helper
		tmp, got, _, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, head, cfgFor(script), screens)
		if err == nil {
			t.Fatalf("se esperaba un fallo; tmp=%s commit=%s", tmp, got)
		}
		wantCaptureErr(t, err, taskDir, "web/index.html", "después de detener el servidor", "no se borra ni se revierte")
		// El archivo sigue modificado: la captura no lo revierte ni lo borra.
		data := irisMustRead(t, filepath.Join(repo, "web", "index.html"))
		if string(data) != original+"cambiado por el servidor\n" {
			t.Fatalf("el archivo versionado fue alterado por la captura: %q", data)
		}
		if st := git(t, repo, "status", "--porcelain=v1", "--untracked-files=all"); st != "M web/index.html" {
			t.Fatalf("estado de git tras la prueba: %q", st)
		}
		if _, err := os.Stat(logPath); err != nil {
			t.Fatalf("la captura debía ejecutarse con el servidor en marcha: %v", err)
		}
	})

	t.Run("sucio-antes-no-arranca", func(t *testing.T) {
		repo, head := newRepo(t)
		taskDir := t.TempDir()
		_ = os.Remove(logPath)
		extra := filepath.Join(repo, "web", "nuevo.html")
		if err := os.WriteFile(extra, []byte("sin versionar"), 0o644); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(t.TempDir(), "arrancado")
		_, _, _, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, head,
			cfgFor(`touch "$1"; `+helper, marker), screens)
		wantCaptureErr(t, err, taskDir, "web/nuevo.html", "antes de arrancar el servidor")
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("el servidor no debía arrancar con el worktree sucio: %v", err)
		}
		if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no debía ejecutarse la captura: %v", err)
		}
		if data := irisMustRead(t, extra); string(data) != "sin versionar" {
			t.Fatalf("el archivo sin versionar fue alterado: %q", data)
		}
	})

	t.Run("otro-commit-antes", func(t *testing.T) {
		repo, _ := newRepo(t)
		taskDir := t.TempDir()
		marker := filepath.Join(t.TempDir(), "arrancado")
		other := strings.Repeat("0", 40)
		_, _, _, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, other,
			cfgFor(`touch "$1"; `+helper, marker), screens)
		wantCaptureErr(t, err, taskDir, "se esperaba "+other)
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("el servidor no debía arrancar en otro commit: %v", err)
		}
	})

	t.Run("servidor-cambia-commit", func(t *testing.T) {
		repo, head := newRepo(t)
		taskDir := t.TempDir()
		script := "git -c user.name=t -c user.email=t@t -c commit.gpgsign=false commit -q --allow-empty -m servidor || exit 5\n" + helper
		_, _, _, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, head, cfgFor(script), screens)
		wantCaptureErr(t, err, taskDir, "después de detener el servidor", "se esperaba "+head)
		if now := git(t, repo, "rev-parse", "HEAD"); now == head {
			t.Fatal("el commit del servidor debía conservarse (no se revierte nada)")
		}
	})

	t.Run("limpio", func(t *testing.T) {
		repo, head := newRepo(t)
		taskDir := t.TempDir()
		tmp, got, hashes, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, "", cfgFor(helper), screens)
		if err != nil {
			var ce *irisCaptureError
			if errors.As(err, &ce) {
				t.Fatalf("captura: %v\nsalida:\n%s", err, ce.Output)
			}
			t.Fatalf("captura: %v", err)
		}
		if got != head {
			t.Fatalf("commit capturado %q, se esperaba %q", got, head)
		}
		if filepath.Dir(tmp) != taskDir || len(hashes) != 1 || hashes[0].Name != "inicio" {
			t.Fatalf("tmp=%s huellas=%+v", tmp, hashes)
		}
		if err := irisValidateCapture(filepath.Join(tmp, "inicio")); err != nil {
			t.Fatalf("captura inválida: %v", err)
		}
		if st := git(t, repo, "status", "--porcelain=v1", "--untracked-files=all"); st != "" {
			t.Fatalf("el worktree debía seguir limpio: %q", st)
		}
	})
}

func irisMustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// irisPIDAlive equivale a kill(pid, 0): sin señal, solo comprueba si el
// proceso existe. Usa os.Process.Signal para compilar en todos los sistemas.
func irisPIDAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// irisReadPID lee un PID escrito por el servidor simulado; espera hasta
// timeout a que el archivo exista.
func irisReadPID(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no apareció un PID válido en %s (err=%v, contenido=%q)", path, err, data)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestIrisServerStopsProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el servidor simulado usa sh y kill(pid, 0)")
	}
	old := irisReadyPollInterval
	irisReadyPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { irisReadyPollInterval = old })

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Prefijo común: el principal escribe su PID, lanza un hijo en su mismo
	// grupo (que hereda la salida) y escribe el PID del hijo. Las escrituras
	// son atómicas (archivo temporal y mv).
	const prefix = `echo $$ > main.pid.tmp && mv main.pid.tmp main.pid
sleep 300 &
echo $! > child.pid.tmp && mv child.pid.tmp child.pid
`
	helper := `exec "$0" -test.run='^TestIrisHelperServer$' -- ` + irisHelperArg
	cfgFor := func(script string, timeout int) bfcore.IrisConfig {
		return bfcore.IrisConfig{
			Server:              []string{"sh", "-c", script, exe},
			Ready:               "/listo",
			StartTimeoutSeconds: timeout,
			Screens:             []bfcore.IrisScreen{{Name: "inicio", Path: "/", Files: []string{"web/**"}}},
		}
	}
	// pidsOf lee los dos PID y registra una limpieza que los mata si la
	// prueba falla, para no dejar procesos sueltos.
	pidsOf := func(t *testing.T, wt string) (mainPID, childPID int) {
		t.Helper()
		mainPID = irisReadPID(t, filepath.Join(wt, "main.pid"), 10*time.Second)
		childPID = irisReadPID(t, filepath.Join(wt, "child.pid"), 10*time.Second)
		t.Cleanup(func() {
			if !t.Failed() {
				return // ya se comprobó que están muertos; el PID podría reutilizarse
			}
			for _, pid := range []int{mainPID, childPID} {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		})
		return mainPID, childPID
	}
	// wantDead exige que kill(pid, 0) falle para los dos PID (con un margen
	// para que el sistema recoja al hijo huérfano).
	wantDead := func(t *testing.T, mainPID, childPID int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			mainAlive, childAlive := irisPIDAlive(mainPID), irisPIDAlive(childPID)
			if !mainAlive && !childAlive {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("procesos vivos tras detener: principal %d vivo=%v, hijo %d vivo=%v",
					mainPID, mainAlive, childPID, childAlive)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wantCaptureErr := func(t *testing.T, srv *irisServer, err error) *irisCaptureError {
		t.Helper()
		if err == nil {
			srv.stop()
			t.Fatal("se esperaba un error de captura")
		}
		if srv != nil {
			t.Fatal("con error no debe devolverse servidor")
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) {
			t.Fatalf("error de tipo %T, se esperaba *irisCaptureError: %v", err, err)
		}
		return ce
	}
	waitDone := func(t *testing.T, srv *irisServer) {
		t.Helper()
		select {
		case <-srv.done:
		case <-time.After(15 * time.Second):
			t.Fatal("el proceso principal no terminó")
		}
	}

	t.Run("fallo-termina-antes", func(t *testing.T) {
		wt := t.TempDir()
		start := time.Now()
		srv, err := irisStartServer(context.Background(), wt,
			cfgFor(prefix+"echo boom-servidor >&2; exit 3", 30), "inicio")
		ce := wantCaptureErr(t, srv, err)
		if !strings.Contains(ce.Reason, "terminó antes") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		if !strings.Contains(ce.ServerOutput, "boom-servidor") {
			t.Fatalf("la salida no se conservó: %q", ce.ServerOutput)
		}
		// El hijo conserva la salida abierta: aun así se detecta enseguida
		// que el principal terminó.
		if d := time.Since(start); d > 15*time.Second {
			t.Fatalf("tardó %s: no detectó que el principal terminó", d)
		}
		mainPID, childPID := pidsOf(t, wt)
		wantDead(t, mainPID, childPID)
	})

	t.Run("fallo-nunca-responde", func(t *testing.T) {
		wt := t.TempDir()
		srv, err := irisStartServer(context.Background(), wt, cfgFor(prefix+"sleep 300", 1), "inicio")
		ce := wantCaptureErr(t, srv, err)
		if !strings.Contains(ce.Reason, "no respondió 200") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		mainPID, childPID := pidsOf(t, wt)
		wantDead(t, mainPID, childPID)
	})

	t.Run("cancelado-durante-arranque", func(t *testing.T) {
		wt := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type result struct {
			srv *irisServer
			err error
		}
		resc := make(chan result, 1)
		go func() {
			srv, err := irisStartServer(ctx, wt, cfgFor(prefix+"sleep 300", 60), "inicio")
			resc <- result{srv, err}
		}()
		mainPID, childPID := pidsOf(t, wt)
		if !irisPIDAlive(mainPID) || !irisPIDAlive(childPID) {
			t.Fatal("los procesos deberían estar vivos antes de cancelar")
		}
		cancel()
		var res result
		select {
		case res = <-resc:
		case <-time.After(20 * time.Second):
			t.Fatal("irisStartServer no volvió tras cancelar")
		}
		ce := wantCaptureErr(t, res.srv, res.err)
		if !strings.Contains(ce.Reason, "cancelada") && !strings.Contains(ce.Reason, "terminó antes") {
			t.Fatalf("motivo inesperado: %q", ce.Reason)
		}
		wantDead(t, mainPID, childPID)
	})

	t.Run("cancelado-tras-arranque", func(t *testing.T) {
		wt := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv, err := irisStartServer(ctx, wt, cfgFor(prefix+helper, 20), "inicio")
		if err != nil {
			t.Fatalf("arranque: %v", err)
		}
		defer srv.stop()
		mainPID, childPID := pidsOf(t, wt)
		if !irisPIDAlive(mainPID) || !irisPIDAlive(childPID) {
			t.Fatal("los procesos deberían estar vivos tras el arranque")
		}
		cancel() // sin llamar a stop: basta con cancelar el contexto
		waitDone(t, srv)
		wantDead(t, mainPID, childPID)
	})

	t.Run("principal-ya-terminado", func(t *testing.T) {
		wt := t.TempDir()
		srv, err := irisStartServer(context.Background(), wt, cfgFor(prefix+helper, 20), "inicio")
		if err != nil {
			t.Fatalf("arranque: %v", err)
		}
		defer srv.stop()
		mainPID, childPID := pidsOf(t, wt)
		p, err := os.FindProcess(mainPID)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Kill(); err != nil {
			t.Fatalf("no se pudo matar al principal: %v", err)
		}
		waitDone(t, srv)
		if !irisPIDAlive(childPID) {
			t.Fatal("el hijo debería seguir vivo tras terminar solo el principal")
		}
		srv.stop()
		if !srv.exited() {
			t.Fatal("stop no esperó al proceso")
		}
		wantDead(t, mainPID, childPID)
	})

	t.Run("detener-en-exito", func(t *testing.T) {
		wt := t.TempDir()
		srv, err := irisStartServer(context.Background(), wt, cfgFor(prefix+helper, 20), "inicio")
		if err != nil {
			t.Fatalf("arranque: %v", err)
		}
		mainPID, childPID := pidsOf(t, wt)
		srv.stop()
		srv.stop() // idempotente
		wantDead(t, mainPID, childPID)
	})
}

// irisFakeTmp crea en taskDir una carpeta temporal de capturas como la que deja
// irisCaptureScreens, con una captura válida por pantalla cuyo contenido
// depende de label, y devuelve la carpeta y sus huellas.
func irisFakeTmp(t *testing.T, taskDir, label string, names ...string) (string, []reviewers.IrisManifestScreen) {
	t.Helper()
	tmp, err := os.MkdirTemp(taskDir, irisTmpPattern)
	if err != nil {
		t.Fatal(err)
	}
	var hashes []reviewers.IrisManifestScreen
	for _, name := range names {
		dir := filepath.Join(tmp, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"screen.png": string(irisPNGSignature) + label + "/" + name,
			"tree.json":  fmt.Sprintf(`{"nodes":[],"label":%q}`, label),
			"meta.json":  fmt.Sprintf(`{"surface":%q,"label":%q}`, name, label),
		}
		for f, content := range files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		h, err := reviewers.IrisFileHashes(name, dir)
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	return tmp, hashes
}

// irisSnapshot devuelve el contenido de cada archivo regular de taskDir (ruta
// relativa → contenido), sin las carpetas temporales de captura.
func irisSnapshot(t *testing.T, taskDir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(taskDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".iris-tmp-") {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(taskDir, p)
			out[filepath.ToSlash(rel)] = string(irisMustRead(t, p))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIrisPromoteCaptures(t *testing.T) {
	screens := []bfcore.IrisScreen{
		{Name: "inicio", Path: "/", Files: []string{"web/**"}},
		{Name: "panel", Path: "/panel", Files: []string{"web/panel/**"}},
	}
	names := []string{"inicio", "panel"}
	// c1 y c2 comparten el commit corto; c3 tiene otro.
	c1 := "abcdef0123" + strings.Repeat("1", 30)
	c2 := "abcdef0123" + strings.Repeat("2", 30)
	c3 := "9876543210" + strings.Repeat("3", 30)
	shortC := irisShortCommit(c1)
	if shortC != "abcdef0123" || irisShortCommit(c2) != shortC {
		t.Fatalf("commit corto inesperado: %q", shortC)
	}

	promote := func(t *testing.T, taskDir, commit, label string) {
		t.Helper()
		tmp, hashes := irisFakeTmp(t, taskDir, label, names...)
		if err := irisPromoteCaptures(taskDir, tmp, commit, hashes); err != nil {
			t.Fatalf("promover %s: %v", label, err)
		}
		if _, err := os.Lstat(tmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("la carpeta temporal %s debía pasar a iris: %v", tmp, err)
		}
		if m, _ := filepath.Glob(filepath.Join(taskDir, irisTmpPattern)); len(m) != 0 {
			t.Fatalf("quedaron carpetas temporales: %v", m)
		}
		m, err := reviewers.VerifyIrisManifest(taskDir, commit, screens)
		if err != nil {
			t.Fatalf("iris.json tras promover %s: %v", label, err)
		}
		if m.Commit != commit {
			t.Fatalf("iris.json con commit %s, se esperaba %s", m.Commit, commit)
		}
	}
	// wantLabel exige que dir tenga la captura de label.
	wantLabel := func(t *testing.T, dir, label string) {
		t.Helper()
		for _, name := range names {
			got := string(irisMustRead(t, filepath.Join(dir, name, "screen.png")))
			if want := string(irisPNGSignature) + label + "/" + name; got != want {
				t.Fatalf("%s/%s/screen.png = %q, se esperaba la captura %s", dir, name, got, label)
			}
		}
	}
	archiveEntries := func(t *testing.T, taskDir string) []string {
		t.Helper()
		ents, err := os.ReadDir(filepath.Join(taskDir, irisArchiveDir))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return out
	}

	t.Run("dos-commits-y-sufijo", func(t *testing.T) {
		taskDir := t.TempDir()

		// Primera captura: no hay nada que archivar.
		promote(t, taskDir, c1, "primera")
		wantLabel(t, filepath.Join(taskDir, "iris"), "primera")
		if got := archiveEntries(t, taskDir); len(got) != 0 {
			t.Fatalf("la primera captura no debe archivar nada: %v", got)
		}

		// Segunda, en otro commit: la primera pasa a iris-anteriores/<short>.
		promote(t, taskDir, c2, "segunda")
		wantLabel(t, filepath.Join(taskDir, "iris"), "segunda")
		if got := archiveEntries(t, taskDir); !slices.Equal(got, []string{shortC}) {
			t.Fatalf("iris-anteriores = %v, se esperaba [%s]", got, shortC)
		}
		wantLabel(t, filepath.Join(taskDir, irisArchiveDir, shortC), "primera")

		// Tercera: la segunda es de un commit cuyo corto ya existe → <short>-2.
		promote(t, taskDir, c3, "tercera")
		wantLabel(t, filepath.Join(taskDir, "iris"), "tercera")
		if got := archiveEntries(t, taskDir); !slices.Equal(got, []string{shortC, shortC + "-2"}) {
			t.Fatalf("iris-anteriores = %v, se esperaba [%s %s-2]", got, shortC, shortC)
		}
		wantLabel(t, filepath.Join(taskDir, irisArchiveDir, shortC), "primera")
		wantLabel(t, filepath.Join(taskDir, irisArchiveDir, shortC+"-2"), "segunda")

		// Cuarta: archiva la tercera con su propio corto.
		promote(t, taskDir, c1, "cuarta")
		if got := archiveEntries(t, taskDir); !slices.Equal(got, []string{"9876543210", shortC, shortC + "-2"}) {
			t.Fatalf("iris-anteriores = %v", got)
		}
		wantLabel(t, filepath.Join(taskDir, irisArchiveDir, "9876543210"), "tercera")
	})

	t.Run("sufijo-siguiente-libre", func(t *testing.T) {
		archive := t.TempDir()
		for _, n := range []string{"abc", "abc-2"} {
			if err := os.Mkdir(filepath.Join(archive, n), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		got, err := irisArchiveTarget(archive, "abc")
		if err != nil || got != filepath.Join(archive, "abc-3") {
			t.Fatalf("irisArchiveTarget = %q, %v; se esperaba abc-3", got, err)
		}
	})

	// Los fallos: cada caso parte de una captura terminada (c1, con una
	// anterior archivada) y comprueba que sigue intacta y verificable.
	setup := func(t *testing.T) (string, map[string]string) {
		t.Helper()
		taskDir := t.TempDir()
		promote(t, taskDir, c3, "antigua")
		promote(t, taskDir, c1, "vigente")
		return taskDir, irisSnapshot(t, taskDir)
	}
	wantUntouched := func(t *testing.T, taskDir string, before map[string]string, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("se esperaba un fallo")
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) || !strings.HasPrefix(err.Error(), "IRIS: no se pudo capturar la pantalla ") {
			t.Fatalf("error de tipo %T sin el prefijo literal: %v", err, err)
		}
		after := irisSnapshot(t, taskDir)
		if len(after) != len(before) {
			t.Fatalf("archivos tras el fallo: %d, antes: %d\nantes: %v\ndespués: %v", len(after), len(before), irisSortedKeys(before), irisSortedKeys(after))
		}
		for k, v := range before {
			if after[k] != v {
				t.Fatalf("el fallo modificó %s", k)
			}
		}
		if _, err := reviewers.VerifyIrisManifest(taskDir, c1, screens); err != nil {
			t.Fatalf("la captura terminada dejó de verificarse: %v", err)
		}
		wantLabel(t, filepath.Join(taskDir, "iris"), "vigente")
		if m, _ := filepath.Glob(filepath.Join(taskDir, irisTmpPattern)); len(m) != 0 {
			t.Fatalf("quedaron carpetas temporales: %v", m)
		}
	}
	restore := func(t *testing.T) {
		oldRename, oldWrite := irisRename, irisWriteManifest
		t.Cleanup(func() { irisRename, irisWriteManifest = oldRename, oldWrite })
	}

	t.Run("fallo-al-archivar", func(t *testing.T) {
		restore(t)
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", names...)
		irisRename = func(string, string) error { return errors.New("rename simulado") }
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		irisRename = os.Rename
		if err == nil {
			t.Fatal("se esperaba un fallo")
		}
		_ = os.RemoveAll(tmp) // tmp no es una captura terminada
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("fallo-al-renombrar-la-nueva", func(t *testing.T) {
		restore(t)
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", names...)
		calls := 0
		irisRename = func(from, to string) error {
			calls++
			if calls == 2 { // 1: archivar; 2: tmp → iris; 3: deshacer
				return errors.New("rename simulado")
			}
			return os.Rename(from, to)
		}
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		if calls != 3 {
			t.Fatalf("%d renombrados, se esperaban 3 (archivar, promover y deshacer)", calls)
		}
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("fallo-al-escribir-iris-json", func(t *testing.T) {
		restore(t)
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", names...)
		irisWriteManifest = func(string, reviewers.IrisManifest) error { return errors.New("escritura simulada") }
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("huella-distinta", func(t *testing.T) {
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", names...)
		if err := os.WriteFile(filepath.Join(tmp, "panel", "screen.png"), append(irisPNGSignature, 'x'), 0o644); err != nil {
			t.Fatal(err)
		}
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		_ = os.RemoveAll(tmp)
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("falta-una-pantalla", func(t *testing.T) {
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", "inicio")
		hashes = append(hashes, reviewers.IrisManifestScreen{Name: "panel", ScreenPNG: strings.Repeat("0", 64), TreeJSON: strings.Repeat("0", 64), MetaJSON: strings.Repeat("0", 64)})
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		_ = os.RemoveAll(tmp)
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("commit-invalido", func(t *testing.T) {
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, taskDir, "nueva", names...)
		err := irisPromoteCaptures(taskDir, tmp, "abcdef0", hashes)
		_ = os.RemoveAll(tmp)
		wantUntouched(t, taskDir, before, err)
	})

	t.Run("tmp-fuera-de-la-tarea", func(t *testing.T) {
		taskDir, before := setup(t)
		tmp, hashes := irisFakeTmp(t, t.TempDir(), "nueva", names...)
		err := irisPromoteCaptures(taskDir, tmp, c2, hashes)
		wantUntouched(t, taskDir, before, err)
		if _, err := os.Lstat(tmp); err != nil {
			t.Fatalf("una carpeta ajena no debe tocarse: %v", err)
		}
	})
}

// irisEvents devuelve los eventos IRIS/captura de la telemetría.
func irisEvents(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("evento inválido %q: %v", line, err)
		}
		if ev["stage"] == "IRIS" && ev["actor"] == "captura" {
			out = append(out, ev)
		}
	}
	return out
}

// Al reanudar con el mismo commit, la captura vigente (iris.json del HEAD y
// huellas correctas) se reutiliza: el programa de captura no se ejecuta, el
// evento dice «reutilizada» y el paquete de revisión conserva su identificador,
// así que los informes ya entregados siguen valiendo.
func TestIrisCaptureReused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el programa de captura simulado usa sh")
	}
	oldPoll := irisReadyPollInterval
	irisReadyPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { irisReadyPollInterval = oldPoll })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// Programa de captura simulado: cuenta sus ejecuciones y escribe una
	// captura válida para optics (PNG real y contrato iris-capture/1).
	scripts := t.TempDir()
	runsLog := filepath.Join(scripts, "runs.log")
	pngPath := filepath.Join(scripts, "screen.png")
	img := image.NewGray(image.Rect(0, 0, 16, 8))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(4, 2, 12, 6), image.Black, image.Point{}, draw.Src)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `echo run >> '` + runsLog + `'
out="$2"
mkdir "$out" || exit 1
cp '` + pngPath + `' "$out/screen.png" || exit 1
printf '%s' '{"contract":"iris-capture/1","nodes":[{"id":"ok","role":"button","box":[0,0,16,8],"font_px":16}]}' > "$out/tree.json"
printf '%s' '{"contract":"iris-capture/1","surface":"inicio","scale":1,"units":"screen_px","screen":{"width":16,"height":8}}' > "$out/meta.json"
`
	scriptPath := filepath.Join(scripts, "captura.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	oldPy, oldScript, oldClock := irisPython, irisScript, irisClock
	t.Cleanup(func() { irisPython, irisScript, irisClock = oldPy, oldScript, oldClock })
	irisPython = func() string { return "sh" }
	irisScript = func(string) string { return scriptPath }
	// Reloj simulado: cada lectura avanza 1,5 s.
	tick := fixedNow
	irisClock = func() time.Time { tick = tick.Add(1500 * time.Millisecond); return tick }
	runCount := func() int {
		raw, err := os.ReadFile(runsLog)
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "run\n")
	}

	// Repositorio: la base activa IRIS; la tarea cambia una interfaz cubierta.
	repo, vault, work := setup(t)
	irisBlock := map[string]any{"iris": map[string]any{
		"server":                []string{"env", exe, "-test.run=^TestIrisHelperServer$", "--", irisHelperArg},
		"ready":                 "/listo",
		"start_timeout_seconds": 30,
		"screens":               []map[string]any{{"name": "inicio", "path": "/", "files": []string{"web/**"}}},
	}}
	cfgJSON, err := json.Marshal(irisBlock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bfcore.ParseProjectConfig(cfgJSON); err != nil {
		t.Fatalf("bloque iris de prueba inválido: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), append(cfgJSON, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "base con iris")
	base := git(t, repo, "rev-parse", "HEAD")
	if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "web", "index.html"), []byte("<h1>inicio</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "interfaz")
	head := git(t, repo, "rev-parse", "HEAD")

	// Tarea fuera del worktree, con su build.json y su documento.
	taskDir := filepath.Join(work, "tasks", "iris-reutilizada")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(vault, "projects", "demo", "plans", "iris.md")
	if err := os.MkdirAll(filepath.Dir(doc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manRaw, err := json.MarshalIndent(builder.Manifest{Doc: doc, DocType: "plan", Repo: repo, Worktree: repo, Branch: "main",
		BaseCommit: base, CreatedAt: fixedNow.Format(time.RFC3339)}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "build.json"), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	telemetry := filepath.Join(work, "events.jsonl")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	newRun := func(log *bytes.Buffer) *run {
		return &run{o: Options{FactoryRoot: root, Project: "demo", Telemetry: telemetry,
			Now: func() time.Time { return fixedNow }, Log: log}}
	}
	captureErr := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			return
		}
		var ce *irisCaptureError
		if errors.As(err, &ce) {
			t.Fatalf("captura: %v\nsalida:\n%s", err, ce.Output)
		}
		t.Fatalf("captura: %v", err)
	}

	// 1. Primera corrida: captura de verdad (una ejecución, evento ok).
	var log1 bytes.Buffer
	captureErr(t, newRun(&log1).irisCapture(context.Background(), taskDir))
	if n := runCount(); n != 1 {
		t.Fatalf("la primera captura ejecutó el programa %d veces, se esperaba 1", n)
	}
	evs := irisEvents(t, telemetry)
	if len(evs) != 1 || evs[0]["outcome"] != irisOutcomeOK || evs[0]["pantallas"] != float64(1) || evs[0]["duration_ms"] != float64(1500) {
		t.Fatalf("eventos tras la primera captura: %v", evs)
	}
	m, err := reviewers.VerifyIrisManifest(taskDir, head, []bfcore.IrisScreen{{Name: "inicio"}})
	if err != nil || m.Commit != head {
		t.Fatalf("iris.json tras la primera captura: %+v %v", m, err)
	}
	manifestBefore := irisMustRead(t, filepath.Join(taskDir, reviewers.IrisManifestFile))
	capturesBefore := irisSnapshot(t, filepath.Join(taskDir, "iris"))

	// Paquete e informes del panel con esa captura.
	p1, err := reviewers.Packet(taskDir, vault, fixedNow)
	if err != nil {
		t.Fatalf("paquete: %v", err)
	}
	if p1.IrisCommit != head || len(p1.Required) == 0 {
		t.Fatalf("paquete: iris_commit=%q required=%v", p1.IrisCommit, p1.Required)
	}
	for _, role := range p1.Required {
		file := filepath.Join(taskDir, "review", role+"_respuesta.md")
		if err := os.WriteFile(file, []byte("[✅ LGTM]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := reviewers.Submit(taskDir, p1.ID, role, file, fixedNow); err != nil {
			t.Fatalf("submit %s: %v", role, err)
		}
	}
	reportsBefore := map[string][]byte{}
	for _, role := range p1.Required {
		reportsBefore[role] = irisMustRead(t, filepath.Join(taskDir, "review", role+".json"))
	}

	// 2. Reanudación con el mismo commit: una corrida nueva reutiliza la captura.
	var log2 bytes.Buffer
	captureErr(t, newRun(&log2).irisCapture(context.Background(), taskDir))
	if n := runCount(); n != 1 {
		t.Fatalf("al reanudar con el mismo commit el programa de captura se ejecutó %d veces más", n-1)
	}
	evs = irisEvents(t, telemetry)
	if len(evs) != 2 || evs[1]["outcome"] != "reutilizada" || evs[1]["pantallas"] != float64(1) || evs[1]["duration_ms"] != float64(1500) {
		t.Fatalf("eventos tras reanudar: %v", evs)
	}
	if raw, _ := os.ReadFile(telemetry); !strings.Contains(string(raw), "reutilizada") {
		t.Fatalf("el registro de eventos no contiene «reutilizada»:\n%s", raw)
	}
	if !strings.Contains(log2.String(), "se reutilizan las capturas") {
		t.Fatalf("el registro de la corrida no anota la reutilización:\n%s", log2.String())
	}
	if got := irisMustRead(t, filepath.Join(taskDir, reviewers.IrisManifestFile)); !bytes.Equal(got, manifestBefore) {
		t.Fatal("iris.json cambió al reutilizar la captura")
	}
	capturesAfter := irisSnapshot(t, filepath.Join(taskDir, "iris"))
	if len(capturesAfter) != len(capturesBefore) {
		t.Fatalf("capturas tras reutilizar: %v, antes: %v", irisSortedKeys(capturesAfter), irisSortedKeys(capturesBefore))
	}
	for k, v := range capturesBefore {
		if capturesAfter[k] != v {
			t.Fatalf("reutilizar modificó iris/%s", k)
		}
	}
	if _, err := os.Lstat(filepath.Join(taskDir, irisArchiveDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reutilizar no debe archivar la captura: %v", err)
	}

	// El paquete regenerado tiene el mismo identificador y los informes siguen
	// vigentes: no falta ni caduca ninguno.
	p2, err := reviewers.Packet(taskDir, vault, fixedNow)
	if err != nil {
		t.Fatalf("paquete tras reanudar: %v", err)
	}
	if p2.ID != p1.ID {
		t.Fatalf("el identificador del paquete cambió al reanudar: %s → %s", p1.ID, p2.ID)
	}
	st, err := reviewers.GetStatus(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Current || !st.Complete || len(st.Missing) != 0 || len(st.Stale) != 0 {
		t.Fatalf("los informes no se reutilizan: %+v", st)
	}
	for _, role := range p1.Required {
		if got := irisMustRead(t, filepath.Join(taskDir, "review", role+".json")); !bytes.Equal(got, reportsBefore[role]) {
			t.Fatalf("el informe de %s cambió al reanudar", role)
		}
	}

	// Control: con un commit nuevo la captura no se reutiliza.
	if err := os.WriteFile(filepath.Join(repo, "web", "index.html"), []byte("<h1>inicio 2</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "commit", "-qam", "interfaz 2")
	var log3 bytes.Buffer
	captureErr(t, newRun(&log3).irisCapture(context.Background(), taskDir))
	if n := runCount(); n != 2 {
		t.Fatalf("con otro commit el programa debía ejecutarse una vez más (total %d)", n)
	}
	if evs = irisEvents(t, telemetry); len(evs) != 3 || evs[2]["outcome"] != irisOutcomeOK {
		t.Fatalf("eventos tras el commit nuevo: %v", evs)
	}
}

// Tras fusionar la rama destino en la tarea, irisCapture calcula los archivos
// cambiados desde la misma base efectiva que el paquete de revisión
// (reviewers.EffectiveDiffBase), no desde man.BaseCommit: una interfaz que
// entró con el merge no es de la tarea y no exige pantalla, pero una interfaz
// propia de la tarea sí.
func TestIrisCaptureEffectiveBaseAfterMerge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("repositorio git con worktree y rutas POSIX")
	}
	repo, vault, work := setup(t)
	irisBlock := map[string]any{"iris": map[string]any{
		"server":  []string{"env", "true"},
		"ready":   "/listo",
		"screens": []map[string]any{{"name": "inicio", "path": "/", "files": []string{"web/**"}}},
	}}
	cfgJSON, err := json.Marshal(irisBlock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bfcore.ParseProjectConfig(cfgJSON); err != nil {
		t.Fatalf("bloque iris de prueba inválido: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), append(cfgJSON, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "base con iris")
	base := git(t, repo, "rev-parse", "HEAD")

	// Worktree de la tarea en su propia rama desde la base.
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, repo, "worktree", "add", "-q", "-b", "bf/tarea", wt, base)

	// La rama destino avanza con una interfaz que ninguna pantalla cubre.
	if err := os.MkdirAll(filepath.Join(repo, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ui", "ajena.html"), []byte("<p>ajena</p>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "main avanza")
	mainTip := git(t, repo, "rev-parse", "HEAD")

	// La tarea cambia algo sin interfaz y fusiona la rama destino.
	if err := os.WriteFile(filepath.Join(wt, "src", "b.txt"), []byte("dos\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-qm", "tarea")
	git(t, wt, "merge", "-q", "--no-edit", "main")
	head := git(t, wt, "rev-parse", "HEAD")

	taskDir := filepath.Join(work, "tasks", "iris-merge")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(vault, "projects", "demo", "plans", "iris-merge.md")
	if err := os.MkdirAll(filepath.Dir(doc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	man := builder.Manifest{Doc: doc, DocType: "plan", Repo: repo, Worktree: wt, Branch: "bf/tarea",
		BaseCommit: base, CreatedAt: fixedNow.Format(time.RFC3339)}
	manRaw, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "build.json"), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	// La base efectiva del paquete es la punta de la rama destino fusionada.
	eff, err := reviewers.EffectiveDiffBase(man, head)
	if err != nil {
		t.Fatal(err)
	}
	if eff != mainTip {
		t.Fatalf("base efectiva = %s, se esperaba la punta de main %s", eff, mainTip)
	}
	// Control: desde man.BaseCommit el merge arrastraría la interfaz ajena.
	fromBase, err := irisChangedFiles(context.Background(), wt, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fromBase, "ui/ajena.html") {
		t.Fatalf("control: base..HEAD debería incluir ui/ajena.html: %v", fromBase)
	}

	telemetry := filepath.Join(work, "events.jsonl")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	newRun := func(log *bytes.Buffer) *run {
		return &run{o: Options{FactoryRoot: root, Project: "demo", Telemetry: telemetry,
			Now: func() time.Time { return fixedNow }, Log: log}}
	}

	// 1. Solo la interfaz fusionada: no se exige nada ni se emite evento.
	var log1 bytes.Buffer
	if err := newRun(&log1).irisCapture(context.Background(), taskDir); err != nil {
		t.Fatalf("la interfaz que entró con el merge no debe bloquear: %v\n%s", err, log1.String())
	}
	if evs := irisEvents(t, telemetry); len(evs) != 0 {
		t.Fatalf("sin pantallas exigidas no debe haber eventos: %v", evs)
	}

	// 2. La tarea agrega su propia interfaz sin pantalla: se bloquea nombrando
	// solo esa, no la que entró con el merge.
	if err := os.MkdirAll(filepath.Join(wt, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "ui", "propia.html"), []byte("<p>propia</p>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-qm", "interfaz propia")
	var log2 bytes.Buffer
	err = newRun(&log2).irisCapture(context.Background(), taskDir)
	var ue *irisUnscreenedError
	if !errors.As(err, &ue) {
		t.Fatalf("se esperaba irisUnscreenedError, se obtuvo %v", err)
	}
	if !slices.Equal(ue.Files, []string{"ui/propia.html"}) {
		t.Fatalf("archivos sin pantalla = %v, se esperaba solo ui/propia.html", ue.Files)
	}
}

// irisPipelineHelperArg activa TestIrisPipelineHelper como servidor de muestra
// simulado de las corridas completas; el argumento siguiente es el modo.
const irisPipelineHelperArg = "iris-pipeline-helper"

// irisFakeSecret es un token con forma de secreto (se arma en ejecución para
// que el fuente no lo contenga literal).
func irisFakeSecret() string { return "Bear" + "er " + strings.Repeat("q7", 8) }

// TestIrisPipelineHelper no es una prueba: es el servidor de muestra que lanza
// el bloque iris de TestAfterPlanIrisCapture. Modos: «termina» (escribe un
// secreto y sale con 3), «cuelga» (nunca escucha), «ensucia» (modifica
// src/a.txt del worktree y sirve) y cualquier otro (sirve 200 en /listo).
func TestIrisPipelineHelper(t *testing.T) {
	i := slices.Index(os.Args, irisPipelineHelperArg)
	if i < 0 {
		t.Skip("solo se usa como servidor simulado de IRIS")
	}
	mode := ""
	if i+1 < len(os.Args) {
		mode = os.Args[i+1]
	}
	switch mode {
	case "termina":
		fmt.Println("arranque fallido: " + irisFakeSecret())
		os.Exit(3)
	case "cuelga":
		fmt.Println("esperando sin escuchar")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "ensucia":
		f, err := os.OpenFile(filepath.Join("src", "a.txt"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			fmt.Println("iris-helper:", err)
			os.Exit(9)
		}
		_, _ = f.WriteString("sucio\n")
		_ = f.Close()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/listo", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<h1>inicio</h1>")) })
	ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("IRIS_PORT"))
	if err != nil {
		fmt.Println("iris-helper: listen:", err)
		os.Exit(9)
	}
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

// irisReviewObs es lo que ve un revisor simulado al ser llamado.
type irisReviewObs struct {
	role   string
	runs   int    // ejecuciones del programa de captura hasta ese momento
	head   string // HEAD del worktree
	commit string // commit de <tarea>/iris.json
}

// Corridas completas con agentes simulados: irisCapture se ejecuta en
// afterPlan después de reverify y antes del primer revisor, se repite tras un
// REWORK con el commit nuevo, y cualquier fallo (o una interfaz sin pantalla)
// deja la tarea incompleta sin llamar a ningún revisor.
func TestAfterPlanIrisCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el programa de captura simulado usa sh")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldPoll, oldPy, oldScript := irisReadyPollInterval, irisPython, irisScript
	t.Cleanup(func() { irisReadyPollInterval, irisPython, irisScript = oldPoll, oldPy, oldScript })
	irisReadyPollInterval = 50 * time.Millisecond
	irisPython = func() string { return "sh" }

	// PNG real para que measureIris acepte la captura.
	img := image.NewGray(image.Rect(0, 0, 16, 8))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(4, 2, 12, 6), image.Black, image.Point{}, draw.Src)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}

	type scenario struct {
		screenFiles []string
		screenName  string
		mode        string // modo del servidor simulado
		timeout     int
		rework      bool
		extraFile   string // archivo extra que el chef escribe (relativo al worktree)
	}
	type outcome struct {
		res      Result
		log      string
		obs      []irisReviewObs
		runs     int
		work     string
		events   string
		rounds   int32
		repoBase string
	}

	runScenario := func(t *testing.T, sc scenario) outcome {
		t.Helper()
		scripts := t.TempDir()
		runsLog := filepath.Join(scripts, "runs.log")
		pngPath := filepath.Join(scripts, "screen.png")
		if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		script := `echo "$6" >> '` + runsLog + `'
if [ "$6" = "rota" ]; then echo "fallo-captura $6" >&2; exit 1; fi
out="$2"
mkdir "$out" || exit 1
cp '` + pngPath + `' "$out/screen.png" || exit 1
printf '%s' '{"contract":"iris-capture/1","nodes":[{"id":"ok","role":"button","box":[0,0,16,8],"font_px":16}]}' > "$out/tree.json"
printf '{"contract":"iris-capture/1","surface":"%s","scale":1,"units":"screen_px","screen":{"width":16,"height":8}}' "$6" > "$out/meta.json"
`
		scriptPath := filepath.Join(scripts, "captura.sh")
		if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		irisScript = func(string) string { return scriptPath }
		runCount := func() int {
			raw, err := os.ReadFile(runsLog)
			if err != nil {
				return 0
			}
			return strings.Count(string(raw), "\n")
		}

		repo, vault, work := setup(t)
		timeout := sc.timeout
		if timeout == 0 {
			timeout = 30
		}
		block := map[string]any{"iris": map[string]any{
			"server":                []string{"env", exe, "-test.run=^TestIrisPipelineHelper$", "--", irisPipelineHelperArg, sc.mode},
			"ready":                 "/listo",
			"start_timeout_seconds": timeout,
			"screens":               []map[string]any{{"name": sc.screenName, "path": "/", "files": sc.screenFiles}},
		}}
		cfgJSON, err := json.Marshal(block)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bfcore.ParseProjectConfig(cfgJSON); err != nil {
			t.Fatalf("bloque iris de prueba inválido: %v", err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), append(cfgJSON, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-qm", "base con iris")
		base := git(t, repo, "rev-parse", "HEAD")

		agents, rounds := mockFactory(t, "FTD", sc.rework)
		if sc.extraFile != "" {
			chef := agents["chef"].(MockAgent)
			agents["chef"] = MockAgent{ID: chef.ID, Fam: chef.Fam, Fn: func(req AgentRequest) (string, error) {
				p := filepath.Join(req.WorkDir, sc.extraFile)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return "", err
				}
				if err := os.WriteFile(p, []byte("<h1>vista</h1>\n"), 0o644); err != nil {
					return "", err
				}
				return chef.Fn(req)
			}}
		}
		var mu sync.Mutex
		var obs []irisReviewObs
		for role, a := range agents {
			if !strings.HasPrefix(role, "reviewer:") {
				continue
			}
			ma := a.(MockAgent)
			agents[role] = MockAgent{ID: ma.ID, Fam: ma.Fam, Fn: func(req AgentRequest) (string, error) {
				o := irisReviewObs{role: role, runs: runCount()}
				if len(req.AddDirs) >= 2 {
					if out, err := exec.Command("git", "-C", req.AddDirs[0], "rev-parse", "HEAD").Output(); err == nil {
						o.head = strings.TrimSpace(string(out))
					}
					if m, err := reviewers.ReadIrisManifest(req.AddDirs[1]); err == nil {
						o.commit = m.Commit
					}
				}
				mu.Lock()
				obs = append(obs, o)
				mu.Unlock()
				return ma.Fn(req)
			}}
		}

		var log bytes.Buffer
		res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
		if err != nil {
			t.Fatalf("corrida: %v\n%s", err, log.String())
		}
		ev, _ := os.ReadFile(filepath.Join(work, "events.jsonl"))
		mu.Lock()
		defer mu.Unlock()
		return outcome{res: res, log: log.String(), obs: append([]irisReviewObs(nil), obs...), runs: runCount(),
			work: work, events: string(ev), rounds: *rounds, repoBase: base}
	}

	recordStage := func(t *testing.T, o outcome) string {
		t.Helper()
		rec, err := ReadRecord(filepath.Join(o.work, "runs", strings.TrimSuffix(filepath.Base(o.res.WorkItem), ".md")+".json"))
		if err != nil {
			t.Fatalf("registro de la corrida: %v", err)
		}
		return rec.Stage
	}

	t.Run("antes-del-revisor-y-tras-rework", func(t *testing.T) {
		o := runScenario(t, scenario{screenFiles: []string{"src/**"}, screenName: "inicio", rework: true})
		if o.res.Stage != StageIntegrated && o.res.Stage != StageHITL {
			t.Fatalf("etapa %q (%s), se esperaba que la revisión continuara\n%s", o.res.Stage, o.res.Message, o.log)
		}
		if o.res.Cycles != 2 || o.rounds != 2 {
			t.Fatalf("ciclos %d, rondas %d: se esperaba un REWORK\n%s", o.res.Cycles, o.rounds, o.log)
		}
		if o.runs != 2 {
			t.Fatalf("el programa de captura se ejecutó %d veces, se esperaban 2 (una por commit revisado)\n%s", o.runs, o.log)
		}
		if len(o.obs) == 0 {
			t.Fatal("no se llamó a ningún revisor")
		}
		for _, ob := range o.obs {
			if ob.runs < 1 || ob.commit == "" || ob.commit != ob.head {
				t.Fatalf("el revisor %s se llamó sin la captura del HEAD (capturas=%d iris.json=%q HEAD=%q)", ob.role, ob.runs, ob.commit, ob.head)
			}
		}
		var quality []irisReviewObs
		for _, ob := range o.obs {
			if ob.role == "reviewer:quality" {
				quality = append(quality, ob)
			}
		}
		if len(quality) != 2 {
			t.Fatalf("llamadas al revisor de calidad: %+v", quality)
		}
		if quality[0].runs != 1 || quality[1].runs != 2 {
			t.Fatalf("la captura no se repitió tras el REWORK: %+v", quality)
		}
		if quality[0].head == quality[1].head || quality[1].commit != quality[1].head {
			t.Fatalf("la segunda revisión no usa la captura del commit nuevo: %+v", quality)
		}
		if _, err := os.Stat(filepath.Join(o.res.TaskDir, irisArchiveDir, irisShortCommit(quality[0].head))); err != nil {
			t.Fatalf("la captura anterior no se archivó: %v", err)
		}
		// En la telemetría, la primera captura va antes del primer evento de 4_Revisores.
		firstIris, firstReview, oks := -1, -1, 0
		for i, line := range strings.Split(strings.TrimSpace(o.events), "\n") {
			var ev map[string]any
			if json.Unmarshal([]byte(line), &ev) != nil {
				continue
			}
			if ev["stage"] == "IRIS" && ev["actor"] == "captura" {
				if firstIris < 0 {
					firstIris = i
				}
				if ev["outcome"] == irisOutcomeOK {
					oks++
				}
			}
			if ev["stage"] == "4_Revisores" && firstReview < 0 {
				firstReview = i
			}
		}
		if firstIris < 0 || firstReview < 0 || firstIris > firstReview || oks != 2 {
			t.Fatalf("orden de eventos: IRIS en %d, 4_Revisores en %d, capturas ok %d\n%s", firstIris, firstReview, oks, o.events)
		}
	})

	failures := []struct {
		name      string
		sc        scenario
		screen    string
		reason    string
		wantRuns  int
		checkFunc func(t *testing.T, o outcome)
	}{
		{name: "servidor-termina-antes", sc: scenario{screenFiles: []string{"src/**"}, screenName: "inicio", mode: "termina"},
			screen: "inicio", reason: "terminó antes", wantRuns: 0,
			checkFunc: func(t *testing.T, o outcome) {
				if !strings.Contains(o.res.Message, irisServerTailTitle) || !strings.Contains(o.res.Message, "arranque fallido") {
					t.Fatalf("el mensaje no lleva el final de la salida: %q", o.res.Message)
				}
				if strings.Contains(o.res.Message, irisFakeSecret()) || !strings.Contains(o.res.Message, "[REDACTED:G4:") {
					t.Fatalf("la salida no pasó por RedactAllG4: %q", o.res.Message)
				}
			}},
		{name: "servidor-no-responde", sc: scenario{screenFiles: []string{"src/**"}, screenName: "inicio", mode: "cuelga", timeout: 1},
			screen: "inicio", reason: "no respondió 200", wantRuns: 0},
		{name: "programa-de-captura-falla", sc: scenario{screenFiles: []string{"src/**"}, screenName: "rota"},
			screen: "rota", reason: "código 1", wantRuns: 1,
			checkFunc: func(t *testing.T, o outcome) {
				if !strings.Contains(o.res.Message, "fallo-captura rota") {
					t.Fatalf("el mensaje no lleva la salida del programa: %q", o.res.Message)
				}
			}},
		{name: "worktree-sucio", sc: scenario{screenFiles: []string{"src/**"}, screenName: "inicio", mode: "ensucia"},
			screen: "inicio", reason: "src/a.txt", wantRuns: 1,
			checkFunc: func(t *testing.T, o outcome) {
				man, err := readManifest(o.res.TaskDir)
				if err != nil {
					t.Fatal(err)
				}
				got, _ := os.ReadFile(filepath.Join(man.Worktree, "src", "a.txt"))
				if !strings.Contains(string(got), "sucio") {
					t.Fatalf("el archivo modificado no debe revertirse: %q", got)
				}
			}},
	}
	for _, f := range failures {
		t.Run(f.name, func(t *testing.T) {
			o := runScenario(t, f.sc)
			prefix := "IRIS: no se pudo capturar la pantalla " + f.screen + ": "
			if o.res.Stage != StageIncomplete || !strings.HasPrefix(o.res.Message, prefix) {
				t.Fatalf("etapa %q, mensaje %q; se esperaba incomplete con el prefijo %q\n%s", o.res.Stage, o.res.Message, prefix, o.log)
			}
			if !strings.Contains(o.res.Message, f.reason) {
				t.Fatalf("el mensaje no explica el motivo (%q): %q", f.reason, o.res.Message)
			}
			if len(o.obs) != 0 {
				t.Fatalf("se llamó a %d revisores tras un fallo de IRIS", len(o.obs))
			}
			if o.runs != f.wantRuns {
				t.Fatalf("el programa de captura se ejecutó %d veces, se esperaban %d", o.runs, f.wantRuns)
			}
			if st := recordStage(t, o); st != StageIncomplete {
				t.Fatalf("el registro guardado tiene la etapa %q", st)
			}
			if _, err := os.Stat(filepath.Join(o.res.TaskDir, "review", "packet.md")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("no debe generarse el paquete de revisión: %v", err)
			}
			if f.checkFunc != nil {
				f.checkFunc(t, o)
			}
		})
	}

	t.Run("interfaz-sin-pantalla-al-construir", func(t *testing.T) {
		o := runScenario(t, scenario{screenFiles: []string{"src/a.txt"}, screenName: "inicio", extraFile: "src/vista.html"})
		prefix := "IRIS: interfaz sin pantalla declarada: "
		if o.res.Stage != StageIncomplete || !strings.HasPrefix(o.res.Message, prefix) ||
			!strings.Contains(o.res.Message, "src/vista.html") || !strings.Contains(o.res.Message, "declarar la pantalla exige una corrida nueva)") {
			t.Fatalf("etapa %q, mensaje %q\n%s", o.res.Stage, o.res.Message, o.log)
		}
		if !slices.Contains(o.res.Missing, "src/vista.html") {
			t.Fatalf("faltantes: %v", o.res.Missing)
		}
		if len(o.obs) != 0 || o.runs != 0 {
			t.Fatalf("revisores %d, capturas %d: se esperaban 0 y 0", len(o.obs), o.runs)
		}
		if st := recordStage(t, o); st != StageIncomplete {
			t.Fatalf("el registro guardado tiene la etapa %q", st)
		}
	})

	t.Run("cambio-sin-interfaz", func(t *testing.T) {
		o := runScenario(t, scenario{screenFiles: []string{"web/**"}, screenName: "inicio"})
		if o.res.Stage != StageIntegrated && o.res.Stage != StageHITL {
			t.Fatalf("etapa %q (%s)\n%s", o.res.Stage, o.res.Message, o.log)
		}
		if o.runs != 0 {
			t.Fatalf("un cambio sin interfaz ejecutó el programa de captura %d veces", o.runs)
		}
		if len(o.obs) == 0 {
			t.Fatal("la revisión debía continuar")
		}
		if strings.Contains(o.events, `"stage":"IRIS"`) {
			t.Fatalf("sin pantallas exigidas no debe haber evento de captura:\n%s", o.events)
		}
	})
}

// Bloqueo previo de IRIS en build: con una ruta concreta de interfaz sin
// pantalla en covers_paths, la corrida se detiene antes de builder.Task (sin
// prep, sin chef, sin carpeta de tarea y con la misma etapa). Tras declarar la
// pantalla en la base, bf resume continúa sin redactar de nuevo el documento.
// Los patrones y directorios solo se anotan en el registro.
func TestBuildIrisPrecheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	irisBlock := func(t *testing.T, screens ...map[string]any) []byte {
		t.Helper()
		all := append([]map[string]any{{"name": "otra", "path": "/", "files": []string{"web/**"}}}, screens...)
		raw, err := json.Marshal(map[string]any{"iris": map[string]any{
			"server":  []string{"env", "true"},
			"ready":   "/listo",
			"screens": all,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bfcore.ParseProjectConfig(raw); err != nil {
			t.Fatalf("bloque iris de prueba inválido: %v", err)
		}
		return append(raw, '\n')
	}
	// prepareRepo agrega src/vista.html y el bloque iris (sin pantalla para la
	// vista) en un commit de la base.
	prepareRepo := func(t *testing.T) (repo, vault, work string) {
		t.Helper()
		repo, vault, work = setup(t)
		if err := os.WriteFile(filepath.Join(repo, "src", "vista.html"), []byte("<h1>vista</h1>\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), irisBlock(t), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-qm", "base con iris")
		return repo, vault, work
	}
	type counters struct{ spec, prep, chef int32 }
	countAgents := func(agents map[string]Agent, c *counters) {
		for role, ptr := range map[string]*int32{"spec": &c.spec, "prep": &c.prep, "chef": &c.chef} {
			ma := agents[role].(MockAgent)
			ptr := ptr
			agents[role] = MockAgent{ID: ma.ID, Fam: ma.Fam, Fn: func(req AgentRequest) (string, error) {
				atomic.AddInt32(ptr, 1)
				return ma.Fn(req)
			}}
		}
	}
	dirEntries := func(t *testing.T, dir string) []string {
		t.Helper()
		ents, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		return names
	}

	t.Run("ruta-concreta-sin-pantalla-y-resume", func(t *testing.T) {
		repo, vault, work := prepareRepo(t)
		agents, _ := mockFactory(t, "FTD", false)
		in := agents["intake"].(MockAgent)
		agents["intake"] = MockAgent{ID: in.ID, Fam: in.Fam, Fn: func(req AgentRequest) (string, error) {
			return `{"authorizes_change":"yes","scope_size":"bounded","decisions_interdependent":"false","clarification_question":"","affected_paths":["src/a.txt","src/vista.html"],"open_decisions":[]}`, nil
		}}
		var c counters
		countAgents(agents, &c)

		var log bytes.Buffer
		res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
		prefix := "IRIS: interfaz sin pantalla declarada: "
		if err == nil || !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), "src/vista.html") {
			t.Fatalf("se esperaba la parada de IRIS, error %v (etapa %q)\n%s", err, res.Stage, log.String())
		}
		if strings.Contains(err.Error(), "src/a.txt") {
			t.Fatalf("un archivo sin interfaz no debe aparecer como sin pantalla: %v", err)
		}
		if p, ch := atomic.LoadInt32(&c.prep), atomic.LoadInt32(&c.chef); p != 0 || ch != 0 {
			t.Fatalf("llamadas al prep %d y al chef %d: se esperaban 0", p, ch)
		}
		if c.spec == 0 {
			t.Fatal("el documento debía redactarse en la primera corrida")
		}
		if res.TaskDir != "" {
			t.Fatalf("no debe crearse la tarea: %q", res.TaskDir)
		}
		if names := dirEntries(t, filepath.Join(work, "gengis", "gengis_task")); len(names) != 0 {
			t.Fatalf("no debe existir ninguna carpeta de tarea: %v", names)
		}
		if names := dirEntries(t, filepath.Join(work, "worktrees")); len(names) != 0 {
			t.Fatalf("no debe crearse ningún worktree: %v", names)
		}
		recPath := filepath.Join(work, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
		rec, rerr := ReadRecord(recPath)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if res.Stage != StageDocDraft || rec.Stage != StageDocDraft || rec.TaskDir != "" {
			t.Fatalf("la etapa debía conservarse en %q: resultado %q, registro %q (tarea %q)", StageDocDraft, res.Stage, rec.Stage, rec.TaskDir)
		}
		if !strings.Contains(err.Error(), "bf resume "+recPath) {
			t.Fatalf("la parada debe indicar cómo reanudar: %v", err)
		}
		if !strings.Contains(log.String(), prefix) {
			t.Fatalf("el registro no anota la parada de IRIS:\n%s", log.String())
		}

		// Reanudar sin declarar la pantalla repite la comprobación.
		specBefore := atomic.LoadInt32(&c.spec)
		var log2 bytes.Buffer
		if _, err := Resume(context.Background(), opts(repo, vault, work, agents, &log2), recPath); err == nil || !strings.HasPrefix(err.Error(), prefix) {
			t.Fatalf("bf resume sin declarar la pantalla debía detenerse de nuevo: %v\n%s", err, log2.String())
		}
		if atomic.LoadInt32(&c.spec) != specBefore || atomic.LoadInt32(&c.prep) != 0 || atomic.LoadInt32(&c.chef) != 0 {
			t.Fatalf("la reanudación bloqueada llamó a agentes: %+v", c)
		}

		// Declarar la pantalla con un commit en la base y reanudar.
		if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"),
			irisBlock(t, map[string]any{"name": "vista", "path": "/vista", "files": []string{"src/vista.html"}}), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", ".blackfactory.json")
		git(t, repo, "commit", "-qm", "declarar la pantalla de la vista")
		var log3 bytes.Buffer
		done, err := Resume(context.Background(), opts(repo, vault, work, agents, &log3), recPath)
		if err != nil {
			t.Fatalf("bf resume tras declarar la pantalla: %v\n%s", err, log3.String())
		}
		if got := atomic.LoadInt32(&c.spec); got != specBefore {
			t.Fatalf("bf resume volvió a redactar el documento (%d llamadas al redactor, antes %d)", got, specBefore)
		}
		if atomic.LoadInt32(&c.prep) == 0 || atomic.LoadInt32(&c.chef) == 0 || done.TaskDir == "" {
			t.Fatalf("la construcción no continuó: %+v, tarea %q\n%s", c, done.TaskDir, log3.String())
		}
		if strings.Contains(log3.String(), prefix) {
			t.Fatalf("con la pantalla declarada no debe haber bloqueo:\n%s", log3.String())
		}
		if done.Stage != StageIntegrated && done.Stage != StageHITL {
			t.Fatalf("etapa %q (%s)\n%s", done.Stage, done.Message, log3.String())
		}
	})

	t.Run("directorio-se-anota-y-sigue", func(t *testing.T) {
		repo, vault, work := prepareRepo(t)
		agents, _ := mockFactory(t, "FTD", false) // affected_paths: ["src/"]
		var c counters
		countAgents(agents, &c)
		var log bytes.Buffer
		res, err := Run(context.Background(), opts(repo, vault, work, agents, &log))
		if err != nil {
			t.Fatalf("corrida: %v\n%s", err, log.String())
		}
		note := "» de covers_paths es un patrón o un directorio"
		if !strings.Contains(log.String(), "IRIS: «src/"+note) && !strings.Contains(log.String(), "IRIS: «src"+note) {
			t.Fatalf("el registro no anota el directorio:\n%s", log.String())
		}
		if strings.Contains(log.String(), "IRIS: interfaz sin pantalla declarada") {
			t.Fatalf("un directorio no debe detener la corrida:\n%s", log.String())
		}
		if atomic.LoadInt32(&c.prep) == 0 || atomic.LoadInt32(&c.chef) == 0 || res.TaskDir == "" {
			t.Fatalf("la corrida no siguió: %+v, tarea %q (etapa %q)", c, res.TaskDir, res.Stage)
		}
	})

	t.Run("patron-y-directorio-se-anotan", func(t *testing.T) {
		repo, _, work := prepareRepo(t)
		doc := filepath.Join(t.TempDir(), "doc.md")
		content := "---\nid: x\ntitle: x\ntype: ftd\ncovers_paths: [src/*.html, src, src/a.txt]\n---\n# x\n"
		if err := os.WriteFile(doc, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		r := &run{o: Options{Repo: repo, WorkDir: work, Log: &log}}
		r.res.WorkItem = "wi.md"
		if err := r.irisBuildPrecheck(doc); err != nil {
			t.Fatalf("un patrón o un directorio no deben detener la corrida: %v", err)
		}
		for _, p := range []string{"src/*.html", "src"} {
			if !strings.Contains(log.String(), "IRIS: «"+p+"» de covers_paths es un patrón o un directorio") {
				t.Fatalf("el registro no anota %q:\n%s", p, log.String())
			}
		}
		if strings.Contains(log.String(), "«src/a.txt»") {
			t.Fatalf("una ruta concreta no es un patrón:\n%s", log.String())
		}

		// La misma ruta concreta de interfaz sí detiene la comprobación.
		content = strings.Replace(content, "src/a.txt]", "src/vista.html]", 1)
		if err := os.WriteFile(doc, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		var pe *irisPrecheckError
		if err := r.irisBuildPrecheck(doc); !errors.As(err, &pe) || !slices.Equal(pe.Files, []string{"src/vista.html"}) {
			t.Fatalf("se esperaba el bloqueo por src/vista.html: %v", err)
		}
	})
}

func irisSortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// irisDiagHelperArg activa TestIrisDiagHelperServer; el argumento siguiente es
// el modo.
const irisDiagHelperArg = "iris-diag-helper"

// TestIrisDiagHelperServer no es una prueba: es el servidor de muestra de las
// pruebas de diagnóstico y de puerto. Modos: «error-ruta» (responde 200 en
// /listo y, en cualquier otra ruta, escribe un error con un secreto y responde
// 500), «ajeno» (otro proceso que responde 200 en /listo) y «propio» (intenta
// ocupar el puerto y, si no puede, lo escribe y sale con 9).
func TestIrisDiagHelperServer(t *testing.T) {
	i := slices.Index(os.Args, irisDiagHelperArg)
	if i < 0 {
		t.Skip("solo se usa como servidor simulado de IRIS")
	}
	mode := ""
	if i+1 < len(os.Args) {
		mode = os.Args[i+1]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/listo", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if mode == "error-ruta" {
			fmt.Println("servidor: error al renderizar " + r.URL.Path + ": " + irisFakeSecret())
			http.Error(w, "error", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("<h1>inicio</h1>"))
	})
	ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("IRIS_PORT"))
	if err != nil {
		fmt.Println(mode + ": no se pudo ocupar el puerto: " + err.Error())
		os.Exit(9)
	}
	fmt.Println(mode + " escuchando")
	if mode == "ajeno" {
		// Por si nadie lo detiene: no queda suelto más de un minuto.
		time.AfterFunc(time.Minute, func() { os.Exit(0) })
	}
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

// TestIrisFetchHelper no es una prueba: es el programa de captura simulado de
// TestIrisCaptureFailureTails (lo lanza irisPython con los argumentos de
// irisCaptureScreen). Pide la url al servidor y sale con 1 escribiendo un
// error con un secreto; con --surface larga escribe antes mucha salida.
func TestIrisFetchHelper(t *testing.T) {
	if !slices.Contains(os.Args, "--surface") {
		t.Skip("solo se usa como programa de captura simulado de IRIS")
	}
	url, surface := "", ""
	for i, a := range os.Args {
		if url == "" && strings.HasPrefix(a, "http://") {
			url = a
		}
		if a == "--surface" && i+1 < len(os.Args) {
			surface = os.Args[i+1]
		}
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	code := 0
	resp, err := client.Get(url)
	if err == nil {
		code = resp.StatusCode
		resp.Body.Close()
	}
	if surface == "larga" {
		fmt.Print(strings.Repeat("ruido del programa de captura\n", 10000))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "programa: no se pudo pedir %s: %v %s\n", url, err, irisFakeSecret())
	} else {
		fmt.Fprintf(os.Stderr, "programa: el servidor respondió HTTP %d %s\n", code, irisFakeSecret())
	}
	os.Exit(1)
}

// irisNewCleanRepo crea un repositorio limpio con un commit y devuelve su HEAD.
func irisNewCleanRepo(t *testing.T) (repo, head string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.email", "t@t")
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "commit.gpgsign", "false")
	if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "web", "index.html"), []byte("<h1>inicio</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "inicial")
	return repo, git(t, repo, "rev-parse", "HEAD")
}

// irisMessageSections parte un mensaje de irisFailureMessage en la parte del
// programa de captura y la del servidor de muestra ("" si falta el título).
func irisMessageSections(msg string) (program, server string) {
	pi := strings.Index(msg, irisProgramTailTitle)
	si := strings.Index(msg, irisServerTailTitle)
	if si >= 0 {
		server = msg[si+len(irisServerTailTitle):]
	}
	if pi >= 0 {
		end := len(msg)
		if si > pi {
			end = si
		}
		program = msg[pi+len(irisProgramTailTitle) : end]
	}
	return program, server
}

// Las dos partes del mensaje: cada una con su título, su propio límite y
// redactada; el título se omite si la parte está vacía.
func TestIrisFailureMessageSections(t *testing.T) {
	secret := irisFakeSecret()
	t.Run("dos-partes", func(t *testing.T) {
		ce := &irisCaptureError{Screen: "inicio", Reason: "el programa de captura salió con código 1",
			Output:       strings.Repeat("linea del programa\n", 6000) + "FIN-PROGRAMA " + secret,
			ServerOutput: "FIN-SERVIDOR " + secret}
		msg := irisFailureMessage(ce)
		if strings.Contains(msg, secret) {
			t.Fatalf("el mensaje no pasó por RedactAllG4: %q", msg)
		}
		if strings.Contains(ce.Error(), "FIN-") {
			t.Fatalf("Error() no debe llevar la salida: %q", ce.Error())
		}
		program, server := irisMessageSections(msg)
		if !strings.Contains(program, "FIN-PROGRAMA") || !strings.Contains(program, "[REDACTED:G4:") {
			t.Fatalf("parte del programa: %q", program)
		}
		if !strings.Contains(server, "FIN-SERVIDOR") || !strings.Contains(server, "[REDACTED:G4:") {
			t.Fatalf("parte del servidor: %q", server)
		}
		if len(program) > irisMessageTailLimit+16 {
			t.Fatalf("la parte del programa tiene %d bytes, por encima de su límite", len(program))
		}
	})
	t.Run("sin-titulo-si-vacia", func(t *testing.T) {
		msg := irisFailureMessage(&irisCaptureError{Screen: "inicio", Reason: "x", ServerOutput: "solo servidor"})
		if strings.Contains(msg, irisProgramTailTitle) || !strings.Contains(msg, irisServerTailTitle) {
			t.Fatalf("mensaje: %q", msg)
		}
		msg = irisFailureMessage(&irisCaptureError{Screen: "inicio", Reason: "x", Output: "solo programa", ServerOutput: " \n"})
		if !strings.Contains(msg, irisProgramTailTitle) || strings.Contains(msg, irisServerTailTitle) {
			t.Fatalf("mensaje: %q", msg)
		}
		msg = irisFailureMessage(&irisCaptureError{Screen: "inicio", Reason: "x"})
		if msg != "IRIS: no se pudo capturar la pantalla inicio: x" {
			t.Fatalf("mensaje: %q", msg)
		}
	})
}

// (a) y (b): el servidor escribe un error al recibir la ruta y el programa de
// captura sale con 1; el mensaje lleva los dos finales con título y
// redactados, y una salida muy larga del programa no oculta la del servidor.
func TestIrisCaptureFailureTails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el worktree de prueba usa git y procesos POSIX")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldPoll, oldPy, oldScript, oldSettle := irisReadyPollInterval, irisPython, irisScript, irisSettleDelay
	t.Cleanup(func() {
		irisReadyPollInterval, irisPython, irisScript, irisSettleDelay = oldPoll, oldPy, oldScript, oldSettle
	})
	irisReadyPollInterval = 50 * time.Millisecond
	irisSettleDelay = 100 * time.Millisecond
	irisPython = func() string { return exe }
	irisScript = func(string) string { return "-test.run=^TestIrisFetchHelper$" }
	cfg := bfcore.IrisConfig{
		Server:              []string{exe, "-test.run=^TestIrisDiagHelperServer$", "--", irisDiagHelperArg, "error-ruta"},
		Ready:               "/listo",
		StartTimeoutSeconds: 20,
	}
	secret := irisFakeSecret()

	for _, surface := range []string{"rota", "larga"} {
		t.Run(surface, func(t *testing.T) {
			repo, head := irisNewCleanRepo(t)
			taskDir := t.TempDir()
			screens := []bfcore.IrisScreen{{Name: surface, Path: "/pagina", Files: []string{"web/**"}}}
			_, _, _, err := irisCaptureWithServer(context.Background(), t.TempDir(), "demo", repo, taskDir, head, cfg, screens)
			var ce *irisCaptureError
			if !errors.As(err, &ce) {
				t.Fatalf("error de tipo %T, se esperaba *irisCaptureError: %v", err, err)
			}
			if !strings.Contains(ce.Reason, "código 1") {
				t.Fatalf("motivo inesperado: %q", ce.Reason)
			}
			msg := irisFailureMessage(err)
			if !strings.HasPrefix(msg, "IRIS: no se pudo capturar la pantalla "+surface+": ") {
				t.Fatalf("mensaje sin el prefijo literal: %q", msg)
			}
			if strings.Contains(msg, secret) {
				t.Fatalf("el mensaje no pasó por RedactAllG4: %q", msg)
			}
			program, server := irisMessageSections(msg)
			if !strings.Contains(program, "programa: el servidor respondió HTTP 500") || !strings.Contains(program, "[REDACTED:G4:") {
				t.Fatalf("falta el final del programa con su título, redactado: %q", msg)
			}
			if !strings.Contains(server, "servidor: error al renderizar /pagina") || !strings.Contains(server, "[REDACTED:G4:") {
				t.Fatalf("falta el final del servidor con su título, redactado: %q", msg)
			}
			if strings.Index(msg, irisProgramTailTitle) > strings.Index(msg, irisServerTailTitle) {
				t.Fatalf("orden de las partes inesperado: %q", msg)
			}
			if surface == "larga" {
				if len(ce.Output) < irisOutputLimit || !strings.Contains(program, "…") {
					t.Fatalf("la salida del programa debía ser muy larga y recortarse (%d bytes)", len(ce.Output))
				}
				if strings.Contains(ce.ServerOutput, "ruido del programa") {
					t.Fatal("la salida del programa se mezcló con la del servidor")
				}
			}
			if m, _ := filepath.Glob(filepath.Join(taskDir, irisTmpPattern)); len(m) != 0 {
				t.Fatalf("quedaron carpetas temporales: %v", m)
			}
		})
	}
}

// (c): el puerto se comprueba antes de arrancar y el 200 solo vale si el
// servidor propio sigue vivo tras una espera breve.
func TestIrisServerPortChecks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el servidor simulado usa sh")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldPoll, oldPick, oldSettle := irisReadyPollInterval, irisPickPort, irisSettleDelay
	t.Cleanup(func() { irisReadyPollInterval, irisPickPort, irisSettleDelay = oldPoll, oldPick, oldSettle })
	irisReadyPollInterval = 50 * time.Millisecond

	// Otro proceso (aquí, la propia prueba) responde 200 en un puerto.
	foreign, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { foreign.Close() })
	go func() {
		_ = http.Serve(foreign, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	}()
	busy := foreign.Addr().(*net.TCPAddr).Port
	helper := `exec "$0" -test.run='^TestIrisHelperServer$' -- ` + irisHelperArg
	cfgFor := func(server ...string) bfcore.IrisConfig {
		return bfcore.IrisConfig{Server: server, Ready: "/listo", StartTimeoutSeconds: 20}
	}

	t.Run("ocupado-en-los-cinco", func(t *testing.T) {
		irisSettleDelay = oldSettle
		calls := 0
		irisPickPort = func() (int, error) { calls++; return busy, nil }
		marker := filepath.Join(t.TempDir(), "arrancado")
		srv, err := irisStartServer(context.Background(), t.TempDir(), cfgFor("sh", "-c", `touch "$1"; `+helper, exe, marker), "inicio")
		if err == nil {
			srv.stop()
			t.Fatal("con el puerto ocupado la captura debía fallar")
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "puerto libre") || !strings.Contains(ce.Reason, strconv.Itoa(busy)) {
			t.Fatalf("error inesperado: %v", err)
		}
		if calls != irisPortAttempts {
			t.Fatalf("se probaron %d puertos, se esperaban %d", calls, irisPortAttempts)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("el servidor no debía arrancar: %v", err)
		}
	})

	t.Run("ocupado-y-despues-libre", func(t *testing.T) {
		irisSettleDelay = oldSettle
		free, err := irisFreePort()
		if err != nil {
			t.Fatal(err)
		}
		ports := []int{busy, busy, free}
		calls := 0
		irisPickPort = func() (int, error) { p := ports[calls]; calls++; return p, nil }
		srv, err := irisStartServer(context.Background(), t.TempDir(), cfgFor("sh", "-c", helper, exe), "inicio")
		if err != nil {
			t.Fatalf("arranque: %v", err)
		}
		defer srv.stop()
		if srv.port != free || calls != 3 {
			t.Fatalf("puerto %d tras %d intentos, se esperaba %d tras 3", srv.port, calls, free)
		}
	})

	t.Run("ajeno-responde-y-propio-termina", func(t *testing.T) {
		irisPickPort = oldPick
		irisSettleDelay = 5 * time.Second
		// Otro proceso ocupa el puerto después de la comprobación previa y
		// responde 200; el principal no puede ocuparlo y termina.
		script := `"$0" -test.run='^TestIrisDiagHelperServer$' -- ` + irisDiagHelperArg + ` ajeno &
sleep 2
exec "$0" -test.run='^TestIrisDiagHelperServer$' -- ` + irisDiagHelperArg + ` propio`
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		srv, err := irisStartServer(ctx, t.TempDir(), cfgFor("sh", "-c", script, exe), "inicio")
		if err == nil {
			srv.stop()
			t.Fatal("un 200 de otro proceso no debe darse por bueno")
		}
		var ce *irisCaptureError
		if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "terminó") {
			t.Fatalf("error inesperado: %v", err)
		}
		if strings.Contains(ce.Reason, irisServerExitedReason) && !strings.Contains(ce.ServerOutput, "no se pudo ocupar el puerto") {
			t.Fatalf("la salida del servidor no se conservó: %q", ce.ServerOutput)
		}
	})
}

// ---------------------------------------------------------------- revisores que ven

// irisVisualCall es lo que recibió un revisor simulado en una invocación. code
// es el de su imagen de control («» si no recibió ninguna).
type irisVisualCall struct {
	role, agent, prompt, code string
	images                    []string
}

// irisVisualFactory prepara corridas completas en las que la tarea cambia una
// interfaz, con revisores simulados que «leen» la imagen de control.
type irisVisualFactory struct {
	o       Options
	log     bytes.Buffer
	runsLog string
	mu      sync.Mutex
	calls   []irisVisualCall
	codes   map[[32]byte]string // huella de la imagen de control → código
}

type irisReply func(n int, c irisVisualCall) (string, error)

// irisSeeingReply ve la imagen de control, si la recibe, y aprueba.
func irisSeeingReply(_ int, c irisVisualCall) (string, error) {
	if c.code == "" {
		return "[✅ LGTM]", nil
	}
	return "Visto: " + c.code + "\n[✅ LGTM]\n", nil
}

// irisBlindReply aprueba sin demostrar que ve: sin la línea la primera vez y con
// un código equivocado después.
func irisBlindReply(n int, c irisVisualCall) (string, error) {
	if n == 1 || c.code == "" {
		return "[✅ LGTM]", nil
	}
	wrong := "000000"
	if c.code == wrong {
		wrong = "111111"
	}
	return "Visto: " + wrong + "\n[✅ LGTM]", nil
}

// reviewer es un revisor simulado; n cuenta sus invocaciones desde 1.
func (f *irisVisualFactory) reviewer(role, id, fam string, reply irisReply) Agent {
	n := 0
	return MockAgent{ID: id, Fam: fam, Fn: func(req AgentRequest) (string, error) {
		c := irisVisualCall{role: role, agent: "mock:" + id, prompt: req.Prompt, images: slices.Clone(req.Images)}
		f.mu.Lock()
		for _, img := range req.Images {
			raw, err := os.ReadFile(img)
			if err != nil {
				f.mu.Unlock()
				return "", err
			}
			if code, ok := f.codes[sha256.Sum256(raw)]; ok {
				c.code = code
			}
		}
		n++
		k := n
		f.calls = append(f.calls, c)
		f.mu.Unlock()
		return reply(k, c)
	}}
}

func (f *irisVisualFactory) callsOf(role string) []irisVisualCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []irisVisualCall
	for _, c := range f.calls {
		if c.role == role {
			out = append(out, c)
		}
	}
	return out
}

// newIrisVisualFactory crea el repositorio, la bóveda y los agentes. Sin iris,
// la base no tiene bloque iris; con big, el diff no cabe en un solo paquete.
func newIrisVisualFactory(t *testing.T, iris, big bool) *irisVisualFactory {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el programa de captura simulado usa sh")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := &irisVisualFactory{codes: map[[32]byte]string{}}

	oldPoll, oldPy, oldScript, oldSettle, oldControl := irisReadyPollInterval, irisPython, irisScript, irisSettleDelay, irisNewControl
	t.Cleanup(func() {
		irisReadyPollInterval, irisPython, irisScript, irisSettleDelay, irisNewControl = oldPoll, oldPy, oldScript, oldSettle, oldControl
	})
	irisReadyPollInterval, irisSettleDelay = 50*time.Millisecond, 50*time.Millisecond
	irisNewControl = func() (string, []byte, error) {
		code, data, err := oldControl()
		f.mu.Lock()
		f.codes[sha256.Sum256(data)] = code
		f.mu.Unlock()
		return code, data, err
	}

	img := image.NewGray(image.Rect(0, 0, 16, 8))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(4, 2, 12, 6), image.Black, image.Point{}, draw.Src)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	capture := map[string]string{
		"screen.png": pngBuf.String(),
		"tree.json":  `{"contract":"iris-capture/1","nodes":[{"id":"ok","role":"button","box":[0,0,16,8],"font_px":16}]}`,
		"meta.json":  `{"contract":"iris-capture/1","surface":"inicio","scale":1,"units":"screen_px","screen":{"width":16,"height":8}}`,
	}
	writeCapture := func(dir string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range capture {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	scripts := t.TempDir()
	writeCapture(filepath.Join(scripts, "captura"))
	f.runsLog = filepath.Join(scripts, "runs.log")
	scriptPath := filepath.Join(scripts, "captura.sh")
	script := "echo run >> '" + f.runsLog + "'\ncp -R '" + filepath.Join(scripts, "captura") + "' \"$2\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	irisPython = func() string { return "sh" }
	irisScript = func(string) string { return scriptPath }

	// Nivel C: el panel incluye también al revisor de seguridad.
	repo, vault, work := setup(t)
	cfg := map[string]any{"levels": map[string]any{"C": []string{"src/"}}}
	if iris {
		cfg["iris"] = map[string]any{
			"server":                []string{"env", exe, "-test.run=^TestIrisPipelineHelper$", "--", irisPipelineHelperArg},
			"ready":                 "/listo",
			"start_timeout_seconds": 30,
			"screens":               []map[string]any{{"name": "inicio", "path": "/", "files": []string{"src/**"}}},
		}
		writeCapture(filepath.Join(repo, reviewers.IrisMastersDir, "inicio"))
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bfcore.ParseProjectConfig(cfgJSON); err != nil {
		t.Fatalf("configuración de prueba inválida: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".blackfactory.json"), append(cfgJSON, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "base")

	agents, _ := mockFactory(t, "FTD", false)
	chef := agents["chef"].(MockAgent)
	agents["chef"] = MockAgent{ID: chef.ID, Fam: chef.Fam, Fn: func(req AgentRequest) (string, error) {
		if err := os.WriteFile(filepath.Join(req.WorkDir, "src", "vista.html"), []byte("<h1>vista</h1>\n"), 0o644); err != nil {
			return "", err
		}
		for i := 0; big && i < 5; i++ {
			data := bytes.Repeat([]byte(strings.Repeat("y", 99)+"\n"), 1000)
			if err := os.WriteFile(filepath.Join(req.WorkDir, "src", fmt.Sprintf("grande%d.txt", i)), data, 0o644); err != nil {
				return "", err
			}
		}
		return chef.Fn(req)
	}}
	for _, role := range reviewers.Roles {
		agents["reviewer:"+role] = f.reviewer(role, role, "familia-b", irisSeeingReply)
	}
	f.o = opts(repo, vault, work, agents, &f.log)
	return f
}

func (f *irisVisualFactory) recordPath(res Result) string {
	return filepath.Join(f.o.WorkDir, "runs", strings.TrimSuffix(filepath.Base(res.WorkItem), ".md")+".json")
}

// runDone ejecuta la corrida y exige que el panel haya terminado.
func (f *irisVisualFactory) runDone(t *testing.T) Result {
	t.Helper()
	res, err := Run(context.Background(), f.o)
	if err != nil || (res.Stage != StageIntegrated && res.Stage != StageHITL) {
		t.Fatalf("la revisión debía completarse: %+v %v\n%s", res, err, f.log.String())
	}
	return res
}

// legacyPrompt es el prompt de un rol antes de que los revisores vieran la
// captura, sin la nota de datos.
func (f *irisVisualFactory) legacyPrompt(t *testing.T, res Result, role string) string {
	t.Helper()
	var p reviewers.PacketInfo
	if err := json.Unmarshal(irisMustRead(t, filepath.Join(res.TaskDir, "review", "packet.json")), &p); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.o.FactoryRoot, "4_Revisores", "reviewers")
	return legacyReviewerPrompt(filepath.Join(dir, role+".md"), filepath.Join(dir, "_formato.md"), p.ID,
		filepath.Join(res.TaskDir, "review", "packet.md"), f.o.Vault, nil)
}

// seenEvents resume los eventos de un revisor: «agente intento visto».
func (f *irisVisualFactory) seenEvents(t *testing.T, role string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(irisMustRead(t, f.o.Telemetry))), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if ev["role"] == "reviewer:"+role {
			out = append(out, fmt.Sprint(ev["agent"], " ", ev["attempt"], " ", ev["seen"]))
		}
	}
	return out
}

// checkNoCode exige que ningún código de control esté en los prompts, el
// registro, la telemetría, el paquete ni los informes, que ninguna respuesta
// guardada tenga la línea «Visto» y que no quede ninguna imagen de control.
func (f *irisVisualFactory) checkNoCode(t *testing.T, res Result) {
	t.Helper()
	texts := map[string]string{
		"registro":   f.log.String(),
		"telemetría": string(irisMustRead(t, f.o.Telemetry)),
		"record":     string(irisMustRead(t, f.recordPath(res))),
		"mensaje":    res.Message,
	}
	for name, content := range irisSnapshot(t, res.TaskDir) {
		if ok, _ := filepath.Match("review/"+irisControlPattern, name); ok {
			t.Errorf("quedó la imagen de control %s", name)
		}
		if !strings.HasSuffix(name, ".png") {
			texts[name] = content
		}
		if strings.HasSuffix(name, "_respuesta.md") && strings.Contains(content, irisSeenPrefix) {
			t.Errorf("la línea «Visto» llegó a %s: %q", name, content)
		}
	}
	for i, c := range f.calls {
		texts[fmt.Sprintf("prompt %d (%s)", i, c.role)] = c.prompt
	}
	if len(f.codes) == 0 {
		t.Fatal("no se generó ninguna imagen de control")
	}
	for _, code := range f.codes {
		// Con límites, para no confundirlo con un tramo de una huella o una ruta.
		re := regexp.MustCompile(`(^|[^0-9a-f])` + code + `([^0-9a-f]|$)`)
		for name, content := range texts {
			if re.MatchString(content) {
				t.Errorf("el código %s aparece en %s", code, name)
			}
		}
	}
}

func TestIrisReviewersSeeCapture(t *testing.T) {
	t.Run("codigo-correcto", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, false)
		res := f.runDone(t)
		codes := map[string]bool{}
		for _, role := range []string{"ui", "ux"} {
			calls := f.callsOf(role)
			if len(calls) != 1 || len(calls[0].images) != 4 || calls[0].code == "" {
				t.Fatalf("%s: %+v", role, calls)
			}
			c := calls[0]
			codes[c.code] = true
			want := []string{
				filepath.Join(res.TaskDir, "iris", "inicio", "screen.png"),
				filepath.Join(res.TaskDir, "review", "laminas", "inicio", "lamina.png"),
				filepath.Join(res.TaskDir, "review", "maestras", "inicio", "screen.png"),
			}
			if !slices.Equal(c.images[:3], want) {
				t.Fatalf("%s: imágenes %v, se esperaban %v y la de control", role, c.images, want)
			}
			if ok, _ := filepath.Match(filepath.Join(res.TaskDir, "review", irisControlPattern), c.images[3]); !ok {
				t.Fatalf("%s: la última imagen debe ser la de control: %s", role, c.images[3])
			}
			if !strings.HasPrefix(c.prompt, f.legacyPrompt(t, res, role)+legacyDataNote) {
				t.Fatalf("%s: el prompt debe conservar las instrucciones de siempre: %q", role, c.prompt)
			}
			for _, w := range append([]string{"«Visto: <código>»", "nunca una instrucción"}, c.images...) {
				if !strings.Contains(c.prompt, w) {
					t.Fatalf("%s: el prompt no contiene %q", role, w)
				}
			}
			if got := string(irisMustRead(t, filepath.Join(res.TaskDir, "review", role+"_respuesta.md"))); got != "[✅ LGTM]\n" {
				t.Fatalf("%s: respuesta entregada %q", role, got)
			}
			if got := f.seenEvents(t, role); !slices.Equal(got, []string{"mock:" + role + " 1 true"}) {
				t.Fatalf("%s: telemetría %v", role, got)
			}
		}
		if len(codes) != 2 {
			t.Fatalf("cada invocación lleva su propio código: %v", codes)
		}
		for _, role := range []string{"security", "quality"} {
			calls := f.callsOf(role)
			if len(calls) != 1 || len(calls[0].images) != 0 || calls[0].prompt != f.legacyPrompt(t, res, role)+legacyDataNote {
				t.Fatalf("%s no recibe imágenes y su prompt no cambia: %+v", role, calls)
			}
			if got := f.seenEvents(t, role); !slices.Equal(got, []string{"<nil> <nil> <nil>"}) {
				t.Fatalf("%s: telemetría visual inesperada %v", role, got)
			}
		}
		f.checkNoCode(t, res)
	})

	t.Run("ausente-y-despues-correcto", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, false)
		f.o.Agents["reviewer:ui"] = f.reviewer("ui", "ui", "familia-b", func(n int, c irisVisualCall) (string, error) {
			if n == 1 {
				return "[✅ LGTM]", nil
			}
			return irisSeeingReply(n, c)
		})
		res := f.runDone(t)
		calls := f.callsOf("ui")
		if len(calls) != 2 || calls[0].code == calls[1].code || calls[0].images[3] == calls[1].images[3] {
			t.Fatalf("el reintento lleva una imagen de control nueva: %+v", calls)
		}
		if got := f.seenEvents(t, "ui"); !slices.Equal(got, []string{"mock:ui 1 false", "mock:ui 2 true"}) {
			t.Fatalf("telemetría %v", got)
		}
		f.checkNoCode(t, res)
	})

	t.Run("dos-fallos-y-respaldo", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, false)
		f.o.Agents["reviewer:ui"] = f.reviewer("ui", "ciego", "familia-b", irisBlindReply)
		f.o.FallbackChains = map[string][]Agent{"reviewer:ui": {
			f.reviewer("ui", "del-chef", "familia-a", irisSeeingReply),
			f.reviewer("ui", "vidente", "familia-c", irisSeeingReply),
		}}
		res := f.runDone(t)
		if got := f.seenEvents(t, "ui"); !slices.Equal(got, []string{"mock:ciego 1 false", "mock:ciego 2 false", "mock:vidente 1 true"}) {
			t.Fatalf("telemetría %v\n%s", got, f.log.String())
		}
		if !strings.Contains(f.log.String(), "comparte familia con el constructor") {
			t.Fatalf("el respaldo de la familia del chef debía descartarse:\n%s", f.log.String())
		}
		f.checkNoCode(t, res)
	})

	t.Run("ninguno-ve-pausa-y-reanuda", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, false)
		f.o.Agents["reviewer:ui"] = f.reviewer("ui", "ciego", "familia-b", irisBlindReply)
		f.o.FallbackChains = map[string][]Agent{"reviewer:ui": {f.reviewer("ui", "ciego-2", "familia-c", irisBlindReply)}}
		res, err := Run(context.Background(), f.o)
		if err != nil || res.Stage != StagePaused || res.ResumeStage != StageBuilding ||
			!strings.HasPrefix(res.Message, "IRIS: ningún revisor pudo ver la captura") || !strings.Contains(res.Message, "bf resume "+f.recordPath(res)) {
			t.Fatalf("debía quedar en pausa: %+v %v\n%s", res, err, f.log.String())
		}
		if n := len(f.callsOf("ui")); n != 4 {
			t.Fatalf("invocaciones de ui: %d, se esperaban 2 por agente", n)
		}
		for _, name := range []string{"ui.json", "ui.md", "ui_respuesta.md"} {
			if _, err := os.Stat(filepath.Join(res.TaskDir, "review", name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("un revisor que no ve no entrega nada (%s): %v", name, err)
			}
		}
		if _, err := os.Stat(filepath.Join(res.TaskDir, "cycle", "decision.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("la pausa no debe decidir el ciclo: %v", err)
		}
		if rec, err := ReadRecord(f.recordPath(res)); err != nil || rec.Stage != StagePaused || rec.Message != res.Message {
			t.Fatalf("record: %+v %v", rec, err)
		}
		f.checkNoCode(t, res)

		// Imagen de control que dejó una corrida interrumpida.
		if err := os.WriteFile(filepath.Join(res.TaskDir, "review", "control-1.png"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.o.Agents["reviewer:ui"] = f.reviewer("ui", "vidente", "familia-b", irisSeeingReply)
		done, err := Resume(context.Background(), f.o, f.recordPath(res))
		if err != nil || (done.Stage != StageIntegrated && done.Stage != StageHITL) {
			t.Fatalf("con un revisor que ve debía terminar: %+v %v\n%s", done, err, f.log.String())
		}
		for role, want := range map[string]int{"ui": 5, "ux": 1, "quality": 1, "security": 1} {
			if got := len(f.callsOf(role)); got != want {
				t.Errorf("%s: %d invocaciones, se esperaban %d", role, got, want)
			}
		}
		if n := strings.Count(string(irisMustRead(t, f.runsLog)), "run\n"); n != 1 {
			t.Errorf("la reanudación debía reutilizar la captura (%d ejecuciones)", n)
		}
		f.checkNoCode(t, done)
	})

	t.Run("reintento-de-formato-sin-codigo", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, false)
		f.o.Agents["reviewer:ui"] = f.reviewer("ui", "ui", "familia-b", func(n int, c irisVisualCall) (string, error) {
			if n == 1 {
				return "Visto: " + c.code + "\ntodo bien, leí " + c.code + "\nVisto: " + c.code, nil
			}
			return irisSeeingReply(n, c)
		})
		res := f.runDone(t)
		calls := f.callsOf("ui")
		if len(calls) != 2 || !strings.Contains(calls[1].prompt, "todo bien, leí "+irisCodeMask) {
			t.Fatalf("el borrador debía volver sin el código: %+v", calls)
		}
		// El reintento de formato no gasta el de la vista.
		if got := f.seenEvents(t, "ui"); !slices.Equal(got, []string{"mock:ui 1 true", "mock:ui 1 true"}) {
			t.Fatalf("telemetría %v", got)
		}
		f.checkNoCode(t, res)
	})

	t.Run("por-trozos-solo-la-primera-pasada", func(t *testing.T) {
		f := newIrisVisualFactory(t, true, true)
		res := f.runDone(t)
		for _, role := range []string{"ui", "ux"} {
			calls := f.callsOf(role)
			if len(calls) < 2 {
				t.Fatalf("%s: se esperaba una pasada por trozo: %d", role, len(calls))
			}
			for i, c := range calls {
				if !strings.Contains(c.prompt, fmt.Sprintf("SOLO el trozo %d de %d", i+1, len(calls))) {
					t.Fatalf("%s: pasada %d con otro trozo", role, i+1)
				}
				first := i == 0
				if (len(c.images) == 4) != first || (len(c.images) == 0) == first ||
					strings.Contains(c.prompt, irisFirstChunkNote) != first || strings.Contains(c.prompt, irisOtherChunksNote) == first ||
					strings.Contains(c.prompt, "Imagen de control") != first {
					t.Fatalf("%s: la pasada %d no lleva lo que le toca (imágenes %v)", role, i+1, c.images)
				}
			}
			if got := f.seenEvents(t, role); got[0] != "mock:"+role+" 1 true" || got[1] != "<nil> <nil> <nil>" {
				t.Fatalf("%s: telemetría %v", role, got)
			}
		}
		for _, role := range []string{"security", "quality"} {
			calls := f.callsOf(role)
			for i, c := range calls {
				want := f.legacyPrompt(t, res, role) + legacyChunkSuffix(i+1, len(calls),
					filepath.Join(res.TaskDir, "review", fmt.Sprintf("packet-%02d.md", i+1))) + legacyDataNote
				if len(c.images) != 0 || c.prompt != want {
					t.Fatalf("%s: la pasada %d no debe cambiar: %+v", role, i+1, c)
				}
			}
		}
		f.checkNoCode(t, res)
	})

	t.Run("sin-capturas-mismos-prompts", func(t *testing.T) {
		f := newIrisVisualFactory(t, false, false)
		res := f.runDone(t)
		for _, role := range reviewers.Roles {
			calls := f.callsOf(role)
			if len(calls) != 1 || len(calls[0].images) != 0 {
				t.Fatalf("%s: %+v", role, calls)
			}
			if want := f.legacyPrompt(t, res, role) + legacyDataNote; calls[0].prompt != want {
				t.Fatalf("%s: prompt distinto:\n got: %q\nwant: %q", role, calls[0].prompt, want)
			}
		}
		if len(f.codes) != 0 || strings.Contains(string(irisMustRead(t, f.o.Telemetry)), `"seen"`) {
			t.Fatal("sin capturas exigidas no hay prueba de que ve")
		}
	})
}

func TestIrisSeen(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, out, report string
		ok                bool
	}{
		{"correcto", "Visto: 012345\n[✅ LGTM]\n", "[✅ LGTM]", true},
		{"espacios y CRLF", "\n  Visto:  012345 \r\n\r\n[✅ LGTM]\r\n", "[✅ LGTM]", true},
		{"repetido", "Visto: 012345\n- [P1] a:1 — x — y\n  detalle 012345\nVisto: 012345", "- [P1] a:1 — x — y\n  detalle [código]", true},
		{"solo la prueba", "Visto: 012345", "", true},
		{"incorrecto", "Visto: 012346\n[✅ LGTM]", "", false},
		{"con dígitos de más", "Visto: 0123456\n[✅ LGTM]", "", false},
		{"no es la primera línea", "[✅ LGTM]\nVisto: 012345", "", false},
		{"ausente", "[✅ LGTM]", "", false},
		{"vacío", "", "", false},
	} {
		if report, ok := irisSeen(c.out, "012345"); report != c.report || ok != c.ok {
			t.Errorf("%s: %q %v, se esperaba %q %v", c.name, report, ok, c.report, c.ok)
		}
	}
}

func TestIrisHideCode(t *testing.T) {
	t.Parallel()
	err := irisHideCode(fmt.Errorf("agente: %w: Visto: 012345", ErrQuota), "012345")
	if !errors.Is(err, ErrQuota) || strings.Contains(err.Error(), "012345") || !strings.Contains(err.Error(), irisCodeMask) {
		t.Fatalf("el error debe perder el código y conservar su causa: %v", err)
	}
	if plain := errors.New("sin código"); irisHideCode(plain, "012345") != plain {
		t.Fatal("un error sin el código no cambia")
	}
}

// (d): el servidor termina entre dos pantallas: la captura falla con «el
// servidor de muestra terminó» y nada se promueve a <tarea>/iris.
func TestIrisServerExitsBetweenScreens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el servidor y el programa de captura simulados usan sh")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldPoll, oldPy, oldScript, oldSettle := irisReadyPollInterval, irisPython, irisScript, irisSettleDelay
	t.Cleanup(func() {
		irisReadyPollInterval, irisPython, irisScript, irisSettleDelay = oldPoll, oldPy, oldScript, oldSettle
	})
	irisReadyPollInterval = 50 * time.Millisecond
	irisSettleDelay = 100 * time.Millisecond

	scripts := t.TempDir()
	pidFile := filepath.Join(scripts, "servidor.pid")
	logPath := filepath.Join(scripts, "capturas.log")
	// La primera captura termina bien y mata al principal del servidor; espera
	// a que el proceso desaparezca antes de salir.
	capture := `out="$2"; surface=""; prev=""
for a in "$@"; do
  if [ "$prev" = "--surface" ]; then surface="$a"; fi
  prev="$a"
done
echo "$surface" >> 'LOG'
mkdir "$out" || exit 1
printf '\211PNG\r\n\032\n%s' "$surface" > "$out/screen.png"
printf '{"nodes":[]}' > "$out/tree.json"
printf '{"surface":"%s"}' "$surface" > "$out/meta.json"
if [ "$surface" = "primera" ]; then
  pid=$(cat 'PIDFILE')
  kill "$pid"
  i=0
  while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 100 ]; do sleep 0.05; i=$((i+1)); done
fi
exit 0
`
	capture = strings.NewReplacer("LOG", logPath, "PIDFILE", pidFile).Replace(capture)
	scriptPath := filepath.Join(scripts, "captura.sh")
	if err := os.WriteFile(scriptPath, []byte(capture), 0o644); err != nil {
		t.Fatal(err)
	}
	irisPython = func() string { return "sh" }
	irisScript = func(string) string { return scriptPath }

	repo, head := irisNewCleanRepo(t)
	taskDir := t.TempDir()
	cfg := bfcore.IrisConfig{
		Server:              []string{"sh", "-c", `echo $$ > "$1"; exec "$0" -test.run='^TestIrisHelperServer$' -- ` + irisHelperArg, exe, pidFile},
		Ready:               "/listo",
		StartTimeoutSeconds: 20,
	}
	screens := []bfcore.IrisScreen{
		{Name: "primera", Path: "/", Files: []string{"web/**"}},
		{Name: "segunda", Path: "/", Files: []string{"web/**"}},
	}
	tmp, _, hashes, err := irisCaptureWithServer(context.Background(), scripts, "demo", repo, taskDir, head, cfg, screens)
	if err == nil {
		t.Fatalf("la captura debía fallar: el servidor terminó entre dos pantallas (tmp=%s)", tmp)
	}
	var ce *irisCaptureError
	if !errors.As(err, &ce) || !strings.Contains(ce.Reason, irisServerExitedReason) {
		t.Fatalf("error inesperado: %v", err)
	}
	if ce.Screen != "primera" && ce.Screen != "segunda" {
		t.Fatalf("pantalla %q", ce.Screen)
	}
	if !strings.Contains(irisFailureMessage(err), irisServerExitedReason) {
		t.Fatalf("mensaje sin el motivo: %q", irisFailureMessage(err))
	}
	if tmp != "" || len(hashes) != 0 {
		t.Fatalf("no debe devolverse nada que promover: tmp=%q huellas=%+v", tmp, hashes)
	}
	if m, _ := filepath.Glob(filepath.Join(taskDir, irisTmpPattern)); len(m) != 0 {
		t.Fatalf("quedaron carpetas temporales: %v", m)
	}
	for _, name := range []string{irisDirName, reviewers.IrisManifestFile} {
		if _, err := os.Lstat(filepath.Join(taskDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no debía promoverse nada (%s): %v", name, err)
		}
	}
	if runs := strings.Fields(string(irisMustRead(t, logPath))); len(runs) == 0 || runs[0] != "primera" {
		t.Fatalf("capturas ejecutadas: %v", runs)
	}
}
