package ring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Evidence es la salida literal de un comando de verificación. La captura el
// motor, nunca un modelo: así "pasó" es un hecho y no una afirmación.
type Evidence struct {
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"` // Venció el límite propio de ShellRunner.
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"duration_ms"`
	// Failures son las líneas de fallo (pruebas que fallan, pánicos, errores no
	// capturados) extraídas de la salida COMPLETA, no solo de lo que se conserva.
	Failures []string `json:"failures,omitempty"`
	// FailuresTruncated: hubo más líneas de fallo de las que se conservan; puede
	// faltar alguna (un diagnóstico por comparación no puede descartarla).
	FailuresTruncated bool `json:"failures_truncated,omitempty"`
}

type CommandRunner interface {
	// Run devuelve error solo si no pudo ejecutar el comando (o el contexto padre
	// se canceló). Un código de salida distinto de 0 es evidencia, no un error.
	Run(ctx context.Context, command string) (Evidence, error)
}

// QATimeout limita la duración de cada comando de QA del ejecutor predeterminado.
const QATimeout = 15 * time.Minute

// TimeoutMarker es el prefijo del aviso que ShellRunner añade a Evidence.Output
// cuando el comando supera su límite de tiempo.
const TimeoutMarker = "[interrumpido por tiempo límite"

// ShellRunner ejecuta comandos con el intérprete del sistema (cmd en Windows, sh en el resto).
type ShellRunner struct {
	Dir       string
	Timeout   time.Duration // 0 = sin límite
	MaxOutput int           // bytes conservados (mitad inicio, mitad final); 0 = 8000
}

func (r ShellRunner) Run(ctx context.Context, command string) (Evidence, error) {
	// Defensa en profundidad: aunque el plan ya se validó, nada destructivo se ejecuta.
	if err := CheckCommand(command); err != nil {
		return Evidence{Command: command}, err
	}
	cctx := ctx
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	cmd := shellCommand(cctx, command)
	cmd.Dir = r.Dir
	cmd.Env = withUTF8PythonEnv(SanitizedEnv(os.Environ()))
	cmd.WaitDelay = 3 * time.Second

	max := r.MaxOutput
	if max <= 0 {
		max = 8000
	}
	// Solo se retienen el principio y el final mientras se ejecuta: una suite
	// verbosa no ocupa más memoria que la evidencia que se conserva.
	buf := &headTail{half: max / 2}
	fails := &failureLines{}
	out := &captureOutput{buf: buf, fails: fails}
	cmd.Stdout, cmd.Stderr = out, out
	start := time.Now()
	err := cmd.Run()
	ev := Evidence{Command: command, DurationMs: time.Since(start).Milliseconds()}
	ev.Output, ev.Truncated = buf.text()
	ev.Failures, ev.FailuresTruncated = fails.lines()

	if ctx.Err() != nil {
		return ev, ctx.Err() // pausa o cancelación del anillo: no es evidencia
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case cctx.Err() != nil: // venció el Timeout propio
		ev.TimedOut = true
		ev.ExitCode = -1
		ev.Output += "\n" + TimeoutMarker + ": " + cctx.Err().Error() + "]"
	case errors.As(err, &ee):
		ev.ExitCode = ee.ExitCode()
	default:
		return ev, err
	}
	return ev, nil
}

func withUTF8PythonEnv(base []string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (strings.EqualFold(k, "PYTHONUTF8") || strings.EqualFold(k, "PYTHONIOENCODING")) {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
}

// ---------------------------------------------------------------- workspace

// Workspace abstrae el repositorio de destino. Nunca destruye historial:
// la reversión se hace con commits de reversión, no con reset --hard ni clean.
type Workspace interface {
	// Head devuelve la referencia actual ("" si no hay repositorio).
	Head(ctx context.Context) (string, error)
	// ChangedSince lista los archivos cambiados desde base: commits posteriores
	// y cambios aún sin commitear.
	ChangedSince(ctx context.Context, base string) ([]string, error)
	// Commit crea UN commit con los cambios pendientes de exactamente esos archivos
	// (si no hay cambios pendientes no crea nada) y devuelve la referencia resultante.
	Commit(ctx context.Context, msg string, files []string) (string, error)
	// Revert deshace todo lo posterior a base sin borrar historial.
	Revert(ctx context.Context, base string) error
}

// NopWorkspace sirve para tareas de solo lectura o sin repositorio.
type NopWorkspace struct{}

func (NopWorkspace) Head(context.Context) (string, error)                     { return "", nil }
func (NopWorkspace) ChangedSince(context.Context, string) ([]string, error)   { return nil, nil }
func (NopWorkspace) Commit(context.Context, string, []string) (string, error) { return "", nil }
func (NopWorkspace) Revert(context.Context, string) error                     { return nil }

// GitWorkspace usa git.
//   - Commit prepara las rutas versionadas con git add -u y las nuevas con git add -A.
//     Tanto add como commit reciben solo las rutas pendientes solicitadas.
//   - Revert: los cambios sin commitear se guardan con git stash (recuperables) y los
//     commits posteriores a base se deshacen con git revert --no-edit. Nunca reset --hard ni clean.
type GitWorkspace struct{ Dir string }

func (g GitWorkspace) git(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.Dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func parsePorcelainZ(b []byte) []string {
	parts := strings.Split(string(b), "\x00")
	var files []string
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		files = append(files, p[3:])
		if strings.ContainsAny(p[:2], "RC") && i+1 < len(parts) { // renombrado/copia: sigue la ruta de origen
			i++
			if parts[i] != "" {
				files = append(files, parts[i])
			}
		}
	}
	return files
}

func (g GitWorkspace) dirty(ctx context.Context) ([]string, error) {
	out, err := g.git(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	return parsePorcelainZ(out), nil
}

func (g GitWorkspace) Head(ctx context.Context) (string, error) {
	out, err := g.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (g GitWorkspace) ChangedSince(ctx context.Context, base string) ([]string, error) {
	seen := map[string]bool{}
	var files []string
	add := func(f string) {
		if f != "" && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	d, err := g.dirty(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range d {
		add(f)
	}
	if base != "" {
		out, err := g.git(ctx, "diff", "--name-only", "-z", base, "HEAD")
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(string(out), "\x00") {
			add(f)
		}
	}
	return files, nil
}

func (g GitWorkspace) Commit(ctx context.Context, msg string, files []string) (string, error) {
	d, err := g.dirty(ctx)
	if err != nil {
		return "", err
	}
	pending := map[string]bool{}
	for _, f := range d {
		pending[f] = true
	}
	var todo []string
	for _, f := range files {
		if pending[f] {
			todo = append(todo, f)
		}
	}
	if len(todo) > 0 {
		if err := g.stageForCommit(ctx, todo); err != nil {
			return "", err
		}
		staged, err := g.git(ctx, append([]string{"diff", "--cached", "--name-only", "--"}, todo...)...)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(staged)) != "" {
			if _, err := g.git(ctx, append([]string{"commit", "-m", msg, "--"}, todo...)...); err != nil {
				return "", err
			}
		}
	}
	return g.Head(ctx)
}

func (g GitWorkspace) stageForCommit(ctx context.Context, todo []string) error {
	out, err := g.git(ctx, append([]string{"ls-files", "-z", "--"}, todo...)...)
	if err != nil {
		return err
	}
	inIndex := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			inIndex[f] = true
		}
	}
	var tracked, untracked []string
	for _, f := range todo {
		if inIndex[f] {
			tracked = append(tracked, f)
			continue
		}
		// Un borrado ya preparado no está en el índice ni en el árbol.
		// Se conserva en todo para el commit, pero add -A lo rechazaría.
		if _, err := os.Lstat(filepath.Join(g.Dir, f)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		untracked = append(untracked, f)
	}

	// add -A puede rechazar rutas versionadas dentro de carpetas ignoradas.
	// Sin rutas, cualquiera de los dos comandos prepararía todo el árbol.
	if len(tracked) > 0 {
		if _, err := g.git(ctx, append([]string{"add", "-u", "--"}, tracked...)...); err != nil {
			return err
		}
	}
	if len(untracked) > 0 {
		if _, err := g.git(ctx, append([]string{"add", "-A", "--"}, untracked...)...); err != nil {
			return err
		}
	}
	return nil
}

func (g GitWorkspace) Revert(ctx context.Context, base string) error {
	if base == "" {
		return nil
	}
	d, err := g.dirty(ctx)
	if err != nil {
		return err
	}
	if len(d) > 0 {
		if _, err := g.git(ctx, "stash", "push", "--include-untracked", "-m", "gengiswap: cambios sin commitear descartados"); err != nil {
			return err
		}
	}
	cnt, err := g.git(ctx, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(cnt)) == "0" {
		return nil
	}
	if _, err := g.git(ctx, "revert", "--no-edit", base+"..HEAD"); err != nil {
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = g.git(abortCtx, "revert", "--abort")
		return err
	}
	return nil
}

// captureOutput reparte la salida entre la evidencia acotada y el extractor de
// fallos. Es un puntero comparable: exec serializa las escrituras de stdout y
// stderr cuando ambos son el mismo writer.
type captureOutput struct {
	buf   *headTail
	fails *failureLines
}

func (c *captureOutput) Write(p []byte) (int, error) {
	c.buf.Write(p)
	c.fails.Write(p)
	return len(p), nil
}

const (
	maxFailureLines = 20
	maxFailureLen   = 300
)

var (
	reANSI = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// Formatos habituales de fallo: Go (--- FAIL, FAIL pkg, panic:), vitest y jest
	// (FAIL archivo > prueba, ×/✗/✕, Error: …), pytest (FAILED), TAP (not ok) y
	// errores de aserción o no capturados.
	reFailureLine = regexp.MustCompile(`^(--- FAIL\b|FAIL\b|FAILED\b|not ok\b|panic:|[×✗✕] |Error: |AssertionError)|AssertionError|Unhandled (Rejection|Error)`)
)

// failureLines recorre toda la salida y conserva las líneas de fallo (únicas y
// acotadas), aunque la evidencia guarde solo el principio y el final.
type failureLines struct {
	mu        sync.Mutex
	partial   []byte
	found     []string
	seen      map[string]bool
	truncated bool // se descartaron líneas de fallo por el tope
}

func (f *failureLines) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := append(f.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		f.consider(data[:i])
		data = data[i+1:]
	}
	if len(data) > 4096 { // una línea gigantesca sin salto no crece sin límite
		data = data[len(data)-4096:]
	}
	f.partial = append([]byte{}, data...)
	return len(p), nil
}

func (f *failureLines) consider(raw []byte) {
	line := strings.TrimSpace(reANSI.ReplaceAllString(strings.ToValidUTF8(string(raw), ""), ""))
	if line == "" || !reFailureLine.MatchString(line) {
		return
	}
	if r := []rune(line); len(r) > maxFailureLen {
		line = string(r[:maxFailureLen]) + "…"
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[line] {
		return
	}
	if len(f.found) >= maxFailureLines {
		f.truncated = true // una línea de fallo nueva que ya no cabe
		return
	}
	f.seen[line] = true
	f.found = append(f.found, line)
}

// lines devuelve las líneas de fallo conservadas e indica si se descartó alguna.
func (f *failureLines) lines() ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.partial) > 0 {
		f.consider(f.partial)
		f.partial = nil
	}
	return append([]string(nil), f.found...), f.truncated
}

// headTail es un io.Writer acotado: guarda los primeros half bytes y los
// últimos half bytes de todo lo escrito.
type headTail struct {
	half  int
	head  []byte
	tail  []byte // búfer circular de tamaño half
	pos   int
	total int
	mu    sync.Mutex
}

func (h *headTail) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(p)
	h.total += n
	if room := h.half - len(h.head); room > 0 {
		k := min(room, len(p))
		h.head = append(h.head, p[:k]...)
		p = p[k:]
	}
	for len(p) > 0 && h.half > 0 {
		if len(h.tail) < h.half {
			k := min(h.half-len(h.tail), len(p))
			h.tail = append(h.tail, p[:k]...)
			p = p[k:]
			continue
		}
		k := min(h.half-h.pos, len(p))
		copy(h.tail[h.pos:], p[:k])
		h.pos = (h.pos + k) % h.half
		p = p[k:]
	}
	return n, nil
}

// text devuelve la salida retenida (UTF-8 válido) e indica si se recortó.
func (h *headTail) text() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tail := append(append([]byte{}, h.tail[h.pos:]...), h.tail[:h.pos]...)
	if h.total <= len(h.head)+len(h.tail) {
		return strings.ToValidUTF8(string(h.head)+string(tail), ""), false
	}
	return strings.ToValidUTF8(string(h.head), "") + "\n…[truncado]…\n" + strings.ToValidUTF8(string(tail), ""), true
}

// Entorno de los comandos de verificación: solo variables de sistema y de
// toolchains; nunca credenciales del operador (tokens, claves, sockets SSH).
var (
	envAllowExact = map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "USERNAME": true, "LOGNAME": true, "SHELL": true,
		"TMPDIR": true, "TEMP": true, "TMP": true, "LANG": true, "LANGUAGE": true, "TERM": true, "TZ": true, "PWD": true,
		"CI": true, "NO_COLOR": true, "CC": true, "CXX": true, "CGO_ENABLED": true, "JAVA_HOME": true,
		"VIRTUAL_ENV": true, "CONDA_PREFIX": true, "SDKROOT": true, "DEVELOPER_DIR": true,
		// Windows
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "COMSPEC": true, "PATHEXT": true, "WINDIR": true, "OS": true,
		"APPDATA": true, "LOCALAPPDATA": true, "USERPROFILE": true, "PROGRAMDATA": true, "PROGRAMFILES": true,
		"PROGRAMFILES(X86)": true, "PROGRAMW6432": true, "COMMONPROGRAMFILES": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true, "PSMODULEPATH": true,
	}
	envAllowPrefix = []string{"LC_", "PYTHON", "PIP_", "NODE_", "NPM_CONFIG_", "YARN_", "PNPM_", "CARGO_", "RUSTUP_",
		"XDG_", "MAVEN_", "GRADLE_", "DOTNET_", "NUGET_", "JAVA_", "HOMEBREW_",
		"DYLD_", "PYENV_", "NVM_", "ASDF_", "VOLTA_", "MISE_", "BUNDLE_", "GEM_", "RBENV_", "CONDA_"}
	envDeny = regexp.MustCompile(`(?i)(token|secret|passw|api_?key|private_?key|_key$|^key$|credential|auth|cookie|session|^aws_|^ssh_auth_sock$|^gpg_|^gh_|^github_|^sonar_|^anthropic_|^openai_|^gemini_|^google|^goreleaser)`)
	// Un valor con credenciales en una URL (https://usuario:clave@host) no se hereda nunca.
	envCredURL = regexp.MustCompile(`://[^/@\s:]+:[^/@\s]+@`)
)

func init() {
	for _, k := range []string{
		// Go (explícitas: el prefijo GO dejaría pasar GOOGLE_*, GORELEASER_KEY…)
		"GOPATH", "GOROOT", "GOCACHE", "GOMODCACHE", "GOFLAGS", "GOOS", "GOARCH", "GOAMD64", "GOARM", "GOPROXY",
		"GONOPROXY", "GONOSUMDB", "GONOSUMCHECK", "GOPRIVATE", "GOSUMDB", "GOINSECURE", "GOTOOLCHAIN", "GOTMPDIR",
		"GOENV", "GOBIN", "GOEXPERIMENT", "GOWORK", "GODEBUG", "GOMAXPROCS", "GOTELEMETRY",
		// Proxy y certificados
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE",
		// Compilación nativa
		"LD_LIBRARY_PATH", "PKG_CONFIG_PATH", "CPATH", "LIBRARY_PATH", "CFLAGS", "CXXFLAGS", "CPPFLAGS", "LDFLAGS",
		// Windows
		"COMPUTERNAME", "ALLUSERSPROFILE",
	} {
		envAllowExact[k] = true
	}
}

// SanitizedEnv filtra el entorno heredado: conserva la allowlist de sistema y
// toolchains, descarta lo que parezca un secreto aunque esté en ella, y añade
// las variables nombradas en GENGIS_ENV_ALLOW (lista separada por comas), que
// tienen prioridad.
func SanitizedEnv(base []string) []string {
	extra := map[string]bool{}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "GENGIS_ENV_ALLOW") {
			for _, n := range strings.Split(v, ",") {
				if n = strings.ToUpper(strings.TrimSpace(n)); n != "" {
					extra[n] = true
				}
			}
		}
	}
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		up := strings.ToUpper(k)
		if extra[up] {
			out = append(out, kv)
			continue
		}
		if envDeny.MatchString(k) || envCredURL.MatchString(kv) {
			continue
		}
		allowed := envAllowExact[up]
		for _, p := range envAllowPrefix {
			if strings.HasPrefix(up, p) {
				allowed = true
				break
			}
		}
		if allowed {
			out = append(out, kv)
		}
	}
	return out
}

// RedWorkspace ejecuta comprobaciones rojas: comandos que deben fallar sobre
// la base del intento con solo los archivos de test de la entrega aplicados.
type RedWorkspace interface {
	RedCheck(ctx context.Context, base, commit string, cmds []string) ([]Evidence, error)
}

// reTestFile reconoce archivos de test habituales (Go, Python, JS/TS, carpetas de tests).
// Incluye datos de prueba (testdata/, fixtures/, conftest.py, configuración
// de los runners) para que un test no falle en rojo solo porque falta un archivo.
var reTestFile = regexp.MustCompile(`(?i)(_test\.go$|(^|/)test_[^/]*\.py$|_tests?\.py$|(^|/)tests?\.py$|(^|/)conftest\.py$|(^|/)pytest\.ini$|\.(test|spec)\.[cm]?[jt]sx?$|(^|/)jest\.config\.|(^|/)vitest\.config\.|_test\.(cc|cpp|cxx|c|rs|exs?|rb|php)$|_unittest\.(cc|cpp)$|_spec\.rb$|tests?\.(cs|java|kt|swift|php)$|(^|/)[^/]*\.tests?/|(^|/)(tests?|__tests__|spec|specs|testdata|test_data|fixtures?)/)`)

// RedCheck crea un worktree temporal en base, le aplica los archivos de test
// cambiados entre base y commit, ejecuta los comandos y lo elimina.
func (g GitWorkspace) RedCheck(ctx context.Context, base, commit string, cmds []string) ([]Evidence, error) {
	tmp, err := os.MkdirTemp("", "gengis-red-")
	if err != nil {
		return nil, err
	}
	os.Remove(tmp)
	g.git(ctx, "worktree", "prune") // restos de comprobaciones interrumpidas
	cleanup := func() {
		g.git(context.Background(), "worktree", "remove", "--force", tmp)
		os.RemoveAll(tmp)
		g.git(context.Background(), "worktree", "prune")
	}
	defer cleanup()
	if out, err := g.git(ctx, "-c", "core.hooksPath=/dev/null", "worktree", "add", "-q", "--detach", tmp, base); err != nil {
		return nil, fmt.Errorf("worktree de la comprobación roja: %s", strings.TrimSpace(string(out)))
	}
	// Dependencias no versionadas (node_modules, .venv, vendor…): se enlazan
	// desde el worktree real para que el rojo no sea un «no encontrado».
	if ign, err := g.git(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"); err == nil {
		for _, e := range strings.Split(string(ign), "\x00") {
			e = strings.TrimSuffix(e, "/")
			if e == "" || strings.Contains(e, "/") {
				continue // solo entradas de primer nivel
			}
			if _, err := os.Lstat(filepath.Join(tmp, e)); err == nil {
				continue
			}
			_ = os.Symlink(filepath.Join(g.Dir, e), filepath.Join(tmp, e))
		}
	}
	names, err := g.git(ctx, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=AM", base, commit)
	if err != nil {
		return nil, err
	}
	var tests []string
	for _, f := range strings.Split(string(names), "\x00") {
		if f != "" && reTestFile.MatchString(f) {
			tests = append(tests, f)
		}
	}
	if len(tests) > 0 {
		args := append([]string{"-C", tmp, "checkout", commit, "--"}, tests...)
		if out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("aplicando los tests de la entrega: %s", strings.TrimSpace(string(out)))
		}
	}
	runner := ShellRunner{Dir: tmp, Timeout: 10 * time.Minute}
	var out []Evidence
	for _, c := range cmds {
		ev, err := runner.Run(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}
