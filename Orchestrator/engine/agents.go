// Package orchestrator implementa `bf`, el orquestador de Black Factory:
// encadena los motores deterministas (1_Intake → 6_Filtro_de_Riesgo y
// GengiSWAP) e invoca agentes de distintos proveedores en cada rol. Los
// agentes solo producen texto (roles de solo lectura) o editan su worktree
// (chef); todas las compuertas siguen siendo los motores.
package orchestrator

import (
	bfcore "blackfactory/pkg/bfcore"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Familias de proveedor (para exigir que el revisor no sea de la familia del constructor).
const (
	FamilyAnthropic = "anthropic"
	FamilyOpenAI    = "openai"
	FamilyGoogle    = "google"
	FamilyXAI       = "xai"
	FamilyOpenCode  = "opencode"
	FamilyMock      = "mock"
)

// FreeProviders son los proveedores gratuitos (sin coste, calidad inferior):
// solo pueden ocupar los roles de FreeProviderRoles, y solo en repositorios
// cuyo .blackfactory.json (commit base) declara "free_providers": true. En los
// roles de FreeReviewerRoles, models.json los admite como último respaldo.
var FreeProviders = map[string]bool{"opencode": true, "grok": true}

// FreeProviderRoles son los únicos roles que admiten un proveedor gratuito en
// cualquier posición de su cadena.
var FreeProviderRoles = map[string]bool{"intake": true, "retro": true}

// FreeReviewerRoles son los roles revisores que admiten un proveedor gratuito,
// solo como respaldo y sin ninguno que no sea gratuito detrás.
var FreeReviewerRoles = map[string]bool{"reviewer:security": true, "reviewer:quality": true}

// IsFreeAgent indica si el agente usa un proveedor gratuito.
func IsFreeAgent(a Agent) bool {
	c, ok := a.(CLIAgent)
	return ok && FreeProviders[c.Provider]
}

// FreeProvidersAllowed indica si el repositorio permite proveedores gratuitos:
// lo decide su .blackfactory.json en el commit indicado (fallo cerrado: sin
// repositorio, sin archivo o con un error, no se permiten).
func FreeProvidersAllowed(repo, ref string) bool {
	if strings.TrimSpace(repo) == "" {
		return false
	}
	cfg, err := bfcore.LoadProjectConfigFromGit(repo, ref)
	return err == nil && cfg.FreeProviders
}

// BCSX-R29: Revisor gratuito solo con permiso y firma humana

// FreeReviewersAllowed indica si el repositorio permite un revisor gratuito de
// respaldo: lo decide su .blackfactory.json en el commit base de la tarea, con
// free_providers y free_reviewers (fallo cerrado: sin repositorio, sin commit
// base o con un error, no se permite).
func FreeReviewersAllowed(repo, base string) bool {
	if strings.TrimSpace(repo) == "" || strings.TrimSpace(base) == "" {
		return false
	}
	cfg, err := bfcore.LoadProjectConfigFromGit(repo, base)
	return err == nil && cfg.FreeProviders && cfg.FreeReviewers
}

// WithoutFreeAgents quita de la lista los agentes de proveedores gratuitos.
func WithoutFreeAgents(list []Agent) []Agent {
	var out []Agent
	for _, a := range list {
		if a != nil && !IsFreeAgent(a) {
			out = append(out, a)
		}
	}
	return out
}

// ChainAgent prueba sus agentes en orden: si uno falla (cuota, red, tiempo
// límite o cualquier error del proveedor), pasa al siguiente. Lo usa la retro,
// que no recorre las cadenas de respaldo del pipeline.
type ChainAgent struct {
	Agents []Agent
	Log    io.Writer // opcional: avisa de cada cambio de agente
}

// Family devuelve la familia del primer agente.
func (c ChainAgent) Family() string {
	if len(c.Agents) == 0 {
		return ""
	}
	return c.Agents[0].Family()
}

// Name enumera la cadena.
func (c ChainAgent) Name() string {
	names := make([]string, 0, len(c.Agents))
	for _, a := range c.Agents {
		names = append(names, a.Name())
	}
	return strings.Join(names, " → ")
}

// Run devuelve la primera respuesta sin error; si todos fallan, el último error.
func (c ChainAgent) Run(ctx context.Context, req AgentRequest) (AgentResult, error) {
	if len(c.Agents) == 0 {
		return AgentResult{}, fmt.Errorf("%s: cadena de agentes vacía", req.Role)
	}
	var res AgentResult
	var err error
	for i, a := range c.Agents {
		if i > 0 && c.Log != nil {
			fmt.Fprintf(c.Log, "[bf] %s: %s falló (%v); uso %s\n", req.Role, c.Agents[i-1].Name(), err, a.Name())
		}
		res, err = a.Run(ctx, req)
		if err == nil || ctx.Err() != nil {
			return res, err
		}
	}
	return res, err
}

// OpenCodeReadOnlyConfig es la configuración que recibe opencode por
// OPENCODE_CONFIG_CONTENT: sin edición, shell, red ni lectura fuera del
// directorio de trabajo (en modo sin terminal, lo denegado ni se ofrece).
const OpenCodeReadOnlyConfig = `{"permission":{"edit":"deny","bash":"deny","webfetch":"deny","websearch":"deny","external_directory":"deny"}}`

// GrokReadOnlyArgs limita grok a herramientas de lectura, sin memoria,
// subagentes, plan ni búsqueda web.
var GrokReadOnlyArgs = []string{"--tools", "Read,Grep,Glob", "--no-memory", "--no-subagents", "--no-plan", "--disable-web-search", "--max-turns", "30"}

// AgentRequest es una tarea para un agente.
type AgentRequest struct {
	Role    string   // intake | spec | prep | chef | reviewer:<rol>
	WorkDir string   // directorio de trabajo (el único escribible si Edit)
	AddDirs []string // directorios de contexto (solo para roles de solo lectura)
	Prompt  string
	// Images son imágenes que el agente debe ver (opcional): rutas absolutas
	// dentro de WorkDir o de AddDirs. Solo en modo de solo lectura.
	Images  []string
	Edit    bool          // puede editar archivos en WorkDir (solo el chef)
	Timeout time.Duration // 0 = 30 min
	// Meta va solo a la telemetría (p. ej. chunk e intento del chef), nunca al agente.
	Meta map[string]any
	// seen dice si una respuesta demuestra que el agente vio las imágenes. Solo
	// lo usa la telemetría (campo «seen»); nunca llega al agente.
	seen func(out string) bool
	// freeReview es la revisión que recibiría un candidato gratuito en lugar de
	// este prompt y estas carpetas; nil si el rol no admite uno. Nunca llega al
	// agente.
	freeReview *freeReviewRequest
}

// Usage es el consumo de una invocación, según lo informa cada CLI.
type Usage struct {
	Model      string  `json:"model,omitempty"`
	Input      int     `json:"tokens_in"`
	Output     int     `json:"tokens_out"`
	CacheRead  int     `json:"tokens_cache_read,omitempty"`
	CacheWrite int     `json:"tokens_cache_write,omitempty"`
	Reasoning  int     `json:"tokens_reasoning,omitempty"`
	CostUSD    float64 `json:"cost_usd,omitempty"` // solo si la CLI lo informa (claude)
}

// AgentResult es la respuesta de un agente.
type AgentResult struct {
	Output   string
	Duration time.Duration
	Usage    Usage
}

// ErrQuota indica que el proveedor rechazó la petición por cuota o límite de uso.
var ErrQuota = errors.New("cuota o límite de uso agotado")

// ErrNetwork indica que el proveedor informó de un fallo de conexión.
var ErrNetwork = errors.New("red caída")

// ErrTimeout indica que la invocación del agente superó el tiempo límite configurado.
var ErrTimeout = errors.New("tiempo límite de agente agotado")

// No incluye «overloaded» (529): una sobrecarga es pasajera y no debe pausar
// la ejecución ni gastar el respaldo. Un 429 suelto tampoco basta (puede ser un
// número de línea o un ID): debe ir precedido de status/http/error/code.
var reQuota = regexp.MustCompile(`(?i)(quota|rate.?limit|usage limit|limit reached|too many requests|\b(?:status|http|error|code)\b[ :=]*429\b|credit balance|insufficient.?credit|resets? in|resets? \d|hit your .{0,30}limit|out of credits)`)

// quotaErr envuelve un mensaje de error del proveedor como ErrQuota si lo es.
func quotaErr(name, role, msg string) error {
	if reQuota.MatchString(msg) {
		return fmt.Errorf("%s (%s): %w: %s", name, role, ErrQuota, strings.TrimSpace(msg))
	}
	return nil
}

var reNetwork = regexp.MustCompile(`(?i)(waiting for network|can't reach the api server|enotfound|econnreset|econnrefused|eai_again|connection failed|connection reset|request timed out|network is unreachable|no such host)`)

// providerErr da prioridad a la cuota si el mensaje también menciona la red.
func providerErr(name, role, msg string) error {
	if err := quotaErr(name, role, msg); err != nil {
		return err
	}
	if reNetwork.MatchString(msg) {
		return fmt.Errorf("%s (%s): %w: %s", name, role, ErrNetwork, strings.TrimSpace(msg))
	}
	return nil
}

// Agent ejecuta una petición.
type Agent interface {
	Family() string
	Name() string
	Run(ctx context.Context, req AgentRequest) (AgentResult, error)
}

// CLIAgent invoca una CLI de agente instalada (claude, codex o agy).
type CLIAgent struct {
	Provider string // claude | codex | agy | opencode | grok
	Binary   string // ruta o nombre del ejecutable
	Model    string // opcional
	Effort   string // opcional: nivel de razonamiento (codex y agy)
	Swarm    bool
	Timeout  time.Duration // opcional: 0 usa el valor por defecto del rol
}

// Family devuelve la familia del MODELO: un proveedor puede servir modelos de
// otra familia (agy ofrece Claude), y lo que cuenta para la independencia del
// revisor es el modelo.
func (a CLIAgent) Family() string {
	m := strings.ToLower(a.Model)
	if a.Provider == "opencode" {
		// opencode nombra los modelos «proveedor/modelo»: cuenta el modelo.
		m = m[strings.LastIndex(m, "/")+1:]
	}
	switch {
	case strings.HasPrefix(m, "claude") || m == "opus" || m == "sonnet" || m == "haiku" || m == "fable":
		return FamilyAnthropic
	case strings.HasPrefix(m, "gpt") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "codex"):
		return FamilyOpenAI
	case strings.HasPrefix(m, "gemini"):
		return FamilyGoogle
	case strings.HasPrefix(m, "grok"):
		return FamilyXAI
	}
	switch a.Provider {
	case "claude":
		return FamilyAnthropic
	case "codex":
		return FamilyOpenAI
	case "agy":
		return FamilyGoogle
	case "grok":
		return FamilyXAI
	case "opencode":
		return FamilyOpenCode
	}
	return a.Provider
}

// Name identifica al agente en los registros.
func (a CLIAgent) Name() string {
	name := a.Provider
	// La cuenta (un envoltorio del binario con otro HOME, por ejemplo) se
	// distingue por la base del binario cuando no coincide con el proveedor.
	if a.Binary != "" {
		if base := filepath.Base(a.Binary); base != "" && base != a.Provider {
			name += "[" + base + "]"
		}
	}
	if a.Model != "" {
		return name + ":" + a.Model
	}
	return name
}

// BCSX-R28: Los revisores de interfaz ven la captura

// checkImages valida las imágenes de una petición: solo en modo de solo lectura
// y dentro de los directorios que el agente ya recibe (no se amplía ningún
// permiso para leerlas).
func checkImages(req AgentRequest) error {
	if len(req.Images) == 0 {
		return nil
	}
	if req.Edit {
		return fmt.Errorf("%s: un rol de edición no recibe imágenes", req.Role)
	}
	dirs := append([]string{req.WorkDir}, req.AddDirs...)
	for _, img := range req.Images {
		if !filepath.IsAbs(img) {
			return fmt.Errorf("%s: la ruta de la imagen %q debe ser absoluta", req.Role, img)
		}
		inside := false
		for _, d := range dirs {
			if d == "" {
				continue
			}
			if rel, err := filepath.Rel(d, img); err == nil && filepath.IsLocal(rel) {
				inside = true
				break
			}
		}
		if !inside {
			return fmt.Errorf("%s: la imagen %q está fuera de los directorios que recibe el agente", req.Role, img)
		}
	}
	return nil
}

// promptWithImages añade al prompt las rutas de las imágenes, para las CLI que
// las abren con su herramienta de lectura (claude y agy). Sin imágenes devuelve
// el prompt tal cual.
func promptWithImages(prompt string, images []string) string {
	if len(images) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\nImágenes de esta tarea (abre cada una por su ruta con tu herramienta de lectura):\n")
	for _, img := range images {
		b.WriteString("- " + img + "\n")
	}
	return b.String()
}

// command construye la invocación no interactiva de cada CLI. El prompt va
// por stdin en claude y codex, y como argumento en agy.
func (a CLIAgent) command(ctx context.Context, req AgentRequest) (*exec.Cmd, string, error) {
	if err := checkImages(req); err != nil {
		return nil, "", err
	}
	bin := a.Binary
	if bin == "" {
		bin = a.Provider
	}
	var args []string
	stdin := req.Prompt
	switch a.Provider {
	case "claude":
		stdin = promptWithImages(req.Prompt, req.Images)
		// Nunca Bash ni red; solo la configuración del usuario (no la del
		// proyecto o el directorio, que un agente anterior podría haber plantado).
		args = []string{"-p", "--output-format", "json", "--setting-sources", "user", "--no-session-persistence"}
		if req.Edit {
			args = append(args, "--permission-mode", "acceptEdits", "--allowedTools", "Read,Edit,Write,Grep,Glob",
				"--disallowedTools", "Bash,WebFetch,WebSearch,NotebookEdit,Agent,Task")
		} else {
			args = append(args, "--allowedTools", "Read,Grep,Glob", "--disallowedTools", "Bash,Edit,Write,NotebookEdit,WebFetch,WebSearch,Agent,Task")
		}
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if a.Model != "" {
			args = append(args, "--model", a.Model)
		}
		// Aislamiento de la configuración del usuario sin perder el OAuth de la
		// suscripción (--bare lo perdería): sin MCP, sin hooks (de settings ni de
		// plugins) y sin skills ni comandos de plugins.
		args = append(args, ClaudeIsolationFlags...)
	case "codex":
		sandbox := "read-only"
		if req.Edit {
			sandbox = "workspace-write" // escritura solo en -C (el worktree)
		}
		args = []string{"exec", "--json", "--skip-git-repo-check", "--sandbox", sandbox, "-C", req.WorkDir}
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		// -i admite varios valores seguidos y separados por comas: va siempre
		// antes de otra opción (nunca justo antes del «-» de stdin) y una ruta
		// con coma se partiría en dos.
		for _, img := range req.Images {
			if strings.Contains(img, ",") {
				return nil, "", fmt.Errorf("%s: codex no admite comas en la ruta de una imagen: %q", req.Role, img)
			}
			args = append(args, "-i", img)
		}
		if a.Model != "" {
			args = append(args, "-m", a.Model)
		}
		if a.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+a.Effort)
		}
		// Sin $CODEX_HOME/config.toml (MCP, notify, perfiles); la autenticación se mantiene.
		args = append(args, "--ignore-user-config", "-")
	case "agy":
		// Sin --mode, el modo sin terminal deniega automáticamente cualquier
		// escritura: es el modo de solo lectura. (--mode plan no responde: escribe
		// un plan en un archivo aparte.)
		// agy no lee el prompt de stdin: va como argumento, con un tope por debajo
		// del límite del sistema (Linux: 128 KiB por argumento; Windows: ~32 K
		// caracteres para toda la línea de comandos).
		prompt := promptWithImages(req.Prompt, req.Images)
		if a.Swarm {
			if req.Edit {
				return nil, "", fmt.Errorf("%s: el análisis con /swarm requiere solo lectura", req.Role)
			}
			prompt = "/swarm Distribuye el análisis entre trabajadores de solo lectura del mismo modelo. Espera sus hallazgos y la comprobación del verificador. Devuelve un único informe final en el formato solicitado.\n\n" + prompt
		}
		if n, max := len(prompt), agyMaxPrompt(runtime.GOOS); n > max {
			return nil, "", fmt.Errorf("%s: el prompt (%d bytes) supera el máximo que agy admite como argumento en %s (%d bytes); usa claude o codex para este rol", req.Role, n, runtime.GOOS, max)
		}
		if req.Edit {
			args = []string{"-p", prompt, "--output-format", "json", "--mode", "accept-edits", "--sandbox", "--settings", AgyEditSettings}
		} else {
			args = []string{"-p", prompt, "--output-format", "json", "--settings", AgyIsolationSettings}
		}
		if a.Effort != "" {
			args = append(args, "--effort", a.Effort)
		}
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if a.Model != "" {
			args = append(args, "--model", a.Model)
		}
		stdin = ""
	case "opencode", "grok":
		// Proveedores gratuitos: siempre solo lectura y sin directorios extra
		// (opencode rechaza leer fuera de su directorio en modo sin terminal).
		if req.Edit {
			return nil, "", fmt.Errorf("%s: %s solo se usa en modo de solo lectura", req.Role, a.Provider)
		}
		if len(req.AddDirs) > 0 {
			return nil, "", fmt.Errorf("%s: %s no admite directorios adicionales", req.Role, a.Provider)
		}
		if len(req.Images) > 0 {
			return nil, "", fmt.Errorf("%s: %s no admite imágenes", req.Role, a.Provider)
		}
		if a.Provider == "opencode" {
			// --print-logs: el único sitio donde opencode dice que se acabó
			// el uso gratuito es su registro (ver openCodeStderr).
			args = []string{"run", "--pure", "--print-logs", "--format", "json"}
			if req.WorkDir != "" {
				args = append(args, "--dir", req.WorkDir)
			}
			if a.Model != "" {
				args = append(args, "-m", a.Model)
			}
		} else {
			args = append([]string{"--output-format", "json"}, GrokReadOnlyArgs...)
			if a.Model != "" {
				args = append(args, "-m", a.Model)
			}
		}
	default:
		return nil, "", fmt.Errorf("proveedor desconocido %q (claude | codex | agy | opencode | grok)", a.Provider)
	}
	if req.Edit && len(req.AddDirs) > 0 {
		// En modo edición los directorios adicionales serían escribibles.
		return nil, "", fmt.Errorf("%s: un rol de edición no recibe directorios adicionales", req.Role)
	}
	cmd := commandContext(ctx, bin, args...)
	cmd.Dir = req.WorkDir
	if a.Provider == "opencode" {
		cmd.Env = append(os.Environ(), "OPENCODE_CONFIG_CONTENT="+OpenCodeReadOnlyConfig)
	}
	return cmd, stdin, nil
}

// agyMaxPrompt es el tamaño máximo del prompt que se pasa a agy como argumento.
func agyMaxPrompt(goos string) int {
	if goos == "windows" {
		return 30_000 // deja margen para el resto de argumentos
	}
	return 120 * 1024
}

// ClaudeIsolationFlags aísla a claude -p de los MCP, hooks y skills del usuario.
var ClaudeIsolationFlags = []string{"--strict-mcp-config", "--settings", `{"disableAllHooks":true}`, "--disable-slash-commands"}

// agyPromptWithSwarm construye el prompt efectivo que recibiría agy.
func (a CLIAgent) agyPromptWithSwarm(prompt string) string {
	if a.Swarm {
		return "/swarm Distribuye el análisis entre trabajadores de solo lectura del mismo modelo. Espera sus hallazgos y la comprobación del verificador. Devuelve un único informe final en el formato solicitado.\n\n" + prompt
	}
	return prompt
}

// Run ejecuta la CLI y devuelve la respuesta del agente y su consumo.
func (a CLIAgent) Run(ctx context.Context, req AgentRequest) (AgentResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = a.Timeout
	}
	if timeout <= 0 {
		if req.Edit || req.Role == "chef" {
			timeout = 25 * time.Minute
		} else {
			timeout = 15 * time.Minute
		}
	}
	cmdReq := req
	// El archivo temporal lleva solo req.Prompt; command añade las rutas de las
	// imágenes al prompt corto que lo cita.
	if a.Provider == "agy" && (!a.Swarm || !req.Edit) && len(a.agyPromptWithSwarm(promptWithImages(req.Prompt, req.Images))) > agyMaxPrompt(runtime.GOOS) {
		workDir := req.WorkDir
		if strings.TrimSpace(workDir) == "" {
			tmpDir, terr := os.MkdirTemp("", "bf-agy-workdir-")
			if terr != nil {
				return AgentResult{}, terr
			}
			defer os.RemoveAll(tmpDir)
			workDir = tmpDir
			cmdReq.WorkDir = workDir
		}
		// Un SIGKILL puede dejar temporales de una invocación anterior.
		orphans, _ := filepath.Glob(filepath.Join(workDir, ".bf-prompt-*.tmp"))
		for _, path := range orphans {
			// Si workDir contiene comodines, nunca borrar en otro directorio.
			if filepath.Dir(path) != filepath.Clean(workDir) {
				continue
			}
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				_ = os.Remove(path)
			}
		}
		pf, perr := os.CreateTemp(workDir, ".bf-prompt-*.tmp")
		if perr != nil {
			return AgentResult{}, fmt.Errorf("%s (%s): creando archivo temporal de prompt: %w", a.Name(), req.Role, perr)
		}
		promptPath := pf.Name()
		defer os.Remove(promptPath)
		if _, werr := pf.WriteString(req.Prompt); werr != nil {
			_ = pf.Close()
			return AgentResult{}, fmt.Errorf("%s (%s): escribiendo prompt temporal: %w", a.Name(), req.Role, werr)
		}
		if cerr := pf.Close(); cerr != nil {
			return AgentResult{}, fmt.Errorf("%s (%s): cerrando prompt temporal: %w", a.Name(), req.Role, cerr)
		}
		cmdReq.Prompt = "Lee íntegramente las instrucciones y datos de tu tarea en el archivo " + filepath.Base(promptPath) + " de tu directorio de trabajo actual y síguelas exactamente. No modifiques, commitees ni menciones ese archivo temporal; considéralo únicamente como tu prompt de entrada."
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, stdin, err := a.command(cctx, cmdReq)
	if err != nil {
		return AgentResult{}, err
	}
	var out, errOut bytes.Buffer
	var ocErr *openCodeStderr
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if a.Provider == "opencode" {
		// El registro de opencode se lee mientras llega: si el agente
		// principal informa de que se acabó el uso gratuito, se cancela cctx
		// (commandContext mata el proceso con su grupo) sin esperar al tiempo
		// límite. El registro no se guarda: solo un resto acotado.
		ocErr = &openCodeStderr{onQuota: cancel}
		cmd.Stderr = ocErr
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	start := time.Now()
	runErr := cmd.Run()
	res := AgentResult{Duration: time.Since(start)}
	text, usage, provErr := parseOutput(a.Provider, out.String())
	if usage.Model == "" && a.Model != "" {
		usage.Model = a.Model
	}
	res.Output, res.Usage = text, usage
	if ocErr != nil && ctx.Err() == nil && ocErr.quotaHit() {
		return res, fmt.Errorf("%s (%s): %w: opencode informó «%s» en su registro", a.Name(), req.Role, ErrQuota, openCodeFreeQuotaMsg)
	}
	if ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return res, fmt.Errorf("%s (%s): %w tras %s", a.Name(), req.Role, ErrTimeout, timeout)
	}
	errText := errOut.String()
	if ocErr != nil {
		errText = ocErr.String()
	}
	stderr := tailStr(strings.TrimSpace(errText), 2000)
	if provErr != "" {
		if err := providerErr(a.Name(), req.Role, provErr); err != nil {
			return res, err
		}
		return res, fmt.Errorf("%s (%s): %s", a.Name(), req.Role, provErr)
	}
	if runErr != nil {
		if err := providerErr(a.Name(), req.Role, stderr+" "+tailStr(out.String(), 1000)); err != nil {
			return res, err
		}
		return res, fmt.Errorf("%s (%s): %w: %s", a.Name(), req.Role, runErr, stderr)
	}
	if strings.TrimSpace(res.Output) == "" && !req.Edit {
		if err := providerErr(a.Name(), req.Role, stderr); err != nil {
			return res, err
		}
		return res, fmt.Errorf("%s (%s): respuesta vacía: %s", a.Name(), req.Role, tailStr(stderr, 500))
	}
	return res, nil
}

func tailStr(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Cuota agotada de opencode.
//
// Cuando se acaba el uso gratuito, `opencode run` no termina ni escribe nada
// en su salida: reintenta en silencio hasta el tiempo límite de BF. El motivo
// solo aparece en su registro (con --print-logs, por la salida de errores),
// en una línea de pares clave=valor de nivel ERROR como:
//
//	timestamp=2026-01-01T00:00:00.000Z level=ERROR run=00000000 message="stream error" providerID=opencode modelID=big-pickle session.id=ses_X small=false agent=build mode=primary error.error="AI_APICallError: Free usage limit reached. Free models work in OpenCode (https://opencode.ai); ..."
//
// También se reconoce el formato «NIVEL fecha», por si otra versión lo usa:
//
//	ERROR 2026-01-01T00:00:00 +5ms service=llm ... agent=build mode=primary small=false error=... Free usage limit reached
//
// Solo cuenta un error del agente principal de la sesión, con el aviso en el
// campo del error: no el del agente secundario que pone título a la sesión
// (agent=title, small=true), que puede fallar sin que el principal lo haga.
// La respuesta del modelo va por la salida estándar y nunca se mira aquí.
const openCodeFreeQuotaMsg = "Free usage limit reached"

// reOpenCodeLogLine reconoce una línea del registro con el formato «NIVEL fecha».
var reOpenCodeLogLine = regexp.MustCompile(`^(DEBUG|INFO|WARN|ERROR)\s+\d{4}-\d{2}-\d{2}T`)

// openCodeSecondaryAgents son los agentes internos de opencode que no son el
// principal de la sesión.
var openCodeSecondaryAgents = map[string]bool{"title": true, "summary": true, "compaction": true}

const (
	openCodeStderrKeep  = 4000     // bytes que se conservan para el mensaje de error
	openCodeMaxLine     = 64 << 10 // una línea más larga se lee solo hasta aquí
	openCodeErrLineKeep = 300      // bytes que se conservan de cada error del principal
)

// openCodeStderr lee la salida de errores de opencode línea a línea mientras
// llega. Si el agente principal informa de la cuota gratuita agotada, llama a
// onQuota una vez. No guarda el registro: conserva solo un resto acotado con
// lo que no es registro y los errores del agente principal, recortados.
type openCodeStderr struct {
	mu      sync.Mutex
	onQuota func()
	partial []byte
	tail    []byte
	quota   bool
}

func (w *openCodeStderr) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if room := openCodeMaxLine - len(w.partial); room > 0 {
			if len(chunk) > room {
				chunk = chunk[:room]
			}
			w.partial = append(w.partial, chunk...)
		}
		if i < 0 {
			break
		}
		w.lineLocked(string(w.partial))
		w.partial = w.partial[:0]
		p = p[i+1:]
	}
	return n, nil
}

// lineLocked procesa una línea completa.
func (w *openCodeStderr) lineLocked(l string) {
	l = strings.TrimRight(l, "\r")
	if level, errText, fields, ok := parseOpenCodeLogLine(l); ok {
		if level != "ERROR" || !openCodeMainAgentLine(fields) {
			return
		}
		if strings.Contains(strings.ToLower(errText), strings.ToLower(openCodeFreeQuotaMsg)) {
			if !w.quota {
				w.quota = true
				if w.onQuota != nil {
					w.onQuota()
				}
			}
			return
		}
		if len(l) > openCodeErrLineKeep {
			l = l[:openCodeErrLineKeep] + "…"
		}
	}
	w.tail = append(w.tail, l...)
	w.tail = append(w.tail, '\n')
	if len(w.tail) > openCodeStderrKeep {
		w.tail = append(w.tail[:0], w.tail[len(w.tail)-openCodeStderrKeep:]...)
	}
}

// flushLocked procesa la última línea si no terminó en salto de línea.
func (w *openCodeStderr) flushLocked() {
	if len(w.partial) > 0 {
		w.lineLocked(string(w.partial))
		w.partial = w.partial[:0]
	}
}

// quotaHit indica si el agente principal informó de la cuota gratuita agotada.
func (w *openCodeStderr) quotaHit() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked()
	return w.quota
}

// String devuelve el resto conservado (sin el registro).
func (w *openCodeStderr) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked()
	return string(w.tail)
}

// openCodeField es un par clave=valor de una línea del registro. Una palabra
// suelta tiene la clave vacía.
type openCodeField struct{ key, value string }

// openCodeFields separa una línea en campos por los espacios que están fuera
// de comillas dobles: lo que hay entre comillas (con \" como comilla
// escapada) es siempre parte del valor y nunca otra clave.
func openCodeFields(l string) []openCodeField {
	var out []openCodeField
	add := func(tok string) {
		if tok == "" {
			return
		}
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" || strings.Contains(k, `"`) {
			out = append(out, openCodeField{value: tok})
			return
		}
		out = append(out, openCodeField{key: strings.ToLower(k), value: strings.Trim(v, `"'`)})
	}
	start, quoted := 0, false
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case quoted && c == '\\':
			i++ // el carácter escapado no cierra las comillas
		case c == '"':
			quoted = !quoted
		case !quoted && (c == ' ' || c == '\t'):
			add(l[start:i])
			start = i + 1
		}
	}
	add(l[start:])
	return out
}

// parseOpenCodeLogLine lee una línea del registro en cualquiera de sus dos
// formatos y devuelve su nivel, el texto del campo del error y sus campos. ok
// es false si la línea no es del registro.
func parseOpenCodeLogLine(l string) (level, errText string, fields []openCodeField, ok bool) {
	if m := reOpenCodeLogLine.FindStringSubmatch(l); m != nil {
		fields = openCodeFields(l)
		// En este formato el error puede ir sin comillas: las palabras sueltas
		// que lo siguen son parte de su valor.
		inErr := false
		for _, f := range fields {
			if f.key != "" {
				inErr = f.key == "error"
			}
			if inErr {
				errText += f.value + " "
			}
		}
		return m[1], errText, fields, true
	}
	if !strings.HasPrefix(l, "timestamp=") {
		return "", "", nil, false
	}
	fields = openCodeFields(l)
	for _, f := range fields {
		switch f.key {
		case "level":
			if !ok {
				level, ok = strings.ToUpper(f.value), true
			}
		case "error.error":
			errText += f.value + " "
		}
	}
	return level, errText, fields, ok
}

// openCodeMainAgentLine indica si los campos de una línea del registro no son
// de un agente secundario (título, resumen, compactación o subagente).
func openCodeMainAgentLine(fields []openCodeField) bool {
	for _, f := range fields {
		v := strings.ToLower(f.value)
		switch f.key {
		case "agent":
			if openCodeSecondaryAgents[v] {
				return false
			}
		case "small":
			if v == "true" {
				return false
			}
		case "mode":
			if v == "subagent" {
				return false
			}
		}
	}
	return true
}

// extractJSONObject localiza un objeto JSON en raw (directamente o en la última
// línea JSON si la CLI imprimió avisos previos por stdout).
func extractJSONObject(raw string) ([]byte, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return []byte(trimmed), true
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		ln := strings.TrimSpace(lines[i])
		if strings.HasPrefix(ln, "{") && strings.HasSuffix(ln, "}") && json.Valid([]byte(ln)) {
			return []byte(ln), true
		}
	}
	if first, last := strings.Index(trimmed, "{"), strings.LastIndex(trimmed, "}"); first >= 0 && last > first {
		cand := []byte(trimmed[first : last+1])
		if json.Valid(cand) {
			return cand, true
		}
	}
	return nil, false
}

// decodeProviderError extrae un mensaje legible cuando "error" es string, objeto o booleano.
func decodeProviderError(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "false" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
		Code    any             `json:"code"`
		Type    string          `json:"type"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if nested := decodeProviderError(obj.Error); nested != "" && obj.Message == "" {
			return nested
		}
		if obj.Message != "" {
			if obj.Code != nil {
				return fmt.Sprintf("%v: %s", obj.Code, obj.Message)
			}
			return obj.Message
		}
	}
	return trimmed
}

// parseOutput extrae la respuesta, el consumo y el error del proveedor de la
// salida JSON de cada CLI. Si la salida no es JSON, la devuelve tal cual.
func parseOutput(provider, raw string) (text string, u Usage, provErr string) {
	switch provider {
	case "opencode":
		return parseOpenCode(raw)
	case "claude", "grok": // grok -p --output-format json emite el mismo esquema
		payload, ok := extractJSONObject(raw)
		if !ok {
			return raw, u, ""
		}
		var d struct {
			Type      string          `json:"type"`
			Result    string          `json:"result"`
			Response  string          `json:"response"`
			Message   string          `json:"message"`
			IsError   bool            `json:"is_error"`
			Subtype   string          `json:"subtype"`
			Error     json.RawMessage `json:"error"`
			Model     string          `json:"model"`
			TotalCost float64         `json:"total_cost_usd"`
			Usage     struct {
				Input      int `json:"input_tokens"`
				Output     int `json:"output_tokens"`
				CacheRead  int `json:"cache_read_input_tokens"`
				CacheWrite int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
			ModelUsage map[string]json.RawMessage `json:"modelUsage"`
		}
		if json.Unmarshal(payload, &d) != nil {
			return raw, u, ""
		}
		u = Usage{Model: d.Model, Input: d.Usage.Input, Output: d.Usage.Output, CacheRead: d.Usage.CacheRead, CacheWrite: d.Usage.CacheWrite, CostUSD: d.TotalCost}
		for m := range d.ModelUsage {
			u.Model = m
		}
		outText := d.Result
		if outText == "" {
			outText = d.Response
		}
		errField := decodeProviderError(d.Error)
		if d.IsError || strings.EqualFold(d.Type, "error") || errField != "" {
			msg := outText
			if msg == "" {
				msg = errField
			}
			if msg == "" {
				msg = d.Message
			}
			sub := d.Subtype
			if sub == "" {
				sub = "error"
			}
			return outText, u, "error del proveedor (" + sub + "): " + msg
		}
		return outText, u, ""
	case "codex":
		var last, errMsg string
		parsedEvents := 0
		for _, line := range strings.Split(raw, "\n") {
			var ev struct {
				Type    string          `json:"type"`
				Model   string          `json:"model"`
				Message string          `json:"message"`
				Error   json.RawMessage `json:"error"`
				Item    struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"item"`
				Usage struct {
					Input     int `json:"input_tokens"`
					Cached    int `json:"cached_input_tokens"`
					CacheW    int `json:"cache_write_input_tokens"`
					Output    int `json:"output_tokens"`
					Reasoning int `json:"reasoning_output_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil || ev.Type == "" {
				continue
			}
			parsedEvents++
			if ev.Model != "" {
				u.Model = ev.Model
			}
			switch ev.Type {
			case "item.completed":
				if (ev.Item.Type == "agent_message" || ev.Item.Type == "message" || ev.Item.Type == "output_text") && ev.Item.Text != "" {
					last = ev.Item.Text
				}
			case "turn.completed":
				u.Input += ev.Usage.Input
				u.CacheRead += ev.Usage.Cached
				u.CacheWrite += ev.Usage.CacheW
				u.Output += ev.Usage.Output
				u.Reasoning += ev.Usage.Reasoning
			case "error", "turn.failed":
				errMsg = ev.Message
				if dec := decodeProviderError(ev.Error); dec != "" {
					errMsg = dec
				}
			}
		}
		if parsedEvents == 0 {
			return raw, u, ""
		}
		return last, u, errMsg
	case "agy":
		payload, ok := extractJSONObject(raw)
		if !ok {
			return raw, u, ""
		}
		var d struct {
			Status   string          `json:"status"`
			Response string          `json:"response"`
			Result   string          `json:"result"`
			Error    json.RawMessage `json:"error"`
			Model    string          `json:"model"`
			Usage    struct {
				Input     int `json:"input_tokens"`
				Output    int `json:"output_tokens"`
				Thinking  int `json:"thinking_tokens"`
				CacheRead int `json:"cache_read_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(payload, &d) != nil {
			return raw, u, ""
		}
		u = Usage{Model: d.Model, Input: d.Usage.Input, Output: d.Usage.Output, Reasoning: d.Usage.Thinking, CacheRead: d.Usage.CacheRead}
		outText := d.Response
		if outText == "" {
			outText = d.Result
		}
		errField := decodeProviderError(d.Error)
		if strings.EqualFold(d.Status, "ERROR") || errField != "" {
			if errField == "" {
				errField = outText
			}
			if errField == "" {
				errField = "status=" + d.Status
			}
			return outText, u, errField
		}
		return outText, u, ""
	}
	return raw, u, ""
}

// parseOpenCode lee los eventos JSONL de opencode run --format json: la
// respuesta es el texto del último paso que produjo texto; el consumo suma
// los step_finish; un evento error es un error del proveedor.
func parseOpenCode(raw string) (text string, u Usage, provErr string) {
	var step, last strings.Builder
	parsed := 0
	for _, line := range strings.Split(raw, "\n") {
		var ev struct {
			Type  string `json:"type"`
			Error struct {
				Name string `json:"name"`
				Data struct {
					Message string `json:"message"`
				} `json:"data"`
			} `json:"error"`
			Part struct {
				Text   string  `json:"text"`
				Cost   float64 `json:"cost"`
				Tokens struct {
					Input     int `json:"input"`
					Output    int `json:"output"`
					Reasoning int `json:"reasoning"`
					Cache     struct {
						Read  int `json:"read"`
						Write int `json:"write"`
					} `json:"cache"`
				} `json:"tokens"`
			} `json:"part"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		parsed++
		switch ev.Type {
		case "step_start":
			step.Reset()
		case "text":
			step.WriteString(ev.Part.Text)
			last.Reset()
			last.WriteString(step.String())
		case "step_finish":
			t := ev.Part.Tokens
			u.Input += t.Input
			u.Output += t.Output
			u.Reasoning += t.Reasoning
			u.CacheRead += t.Cache.Read
			u.CacheWrite += t.Cache.Write
			u.CostUSD += ev.Part.Cost
		case "error":
			msg := ev.Error.Data.Message
			if msg == "" {
				msg = ev.Error.Name
			}
			if msg == "" {
				msg = "error sin detalle"
			}
			provErr = "error del proveedor (opencode): " + msg
		}
	}
	if parsed == 0 {
		return raw, u, ""
	}
	return last.String(), u, provErr
}

// MockAgent es un agente simulado para tests: Fn recibe la petición y puede
// editar archivos en WorkDir como lo haría un agente real.
type MockAgent struct {
	ID  string
	Fam string
	Fn  func(req AgentRequest) (string, error)
}

// Family devuelve la familia simulada.
func (m MockAgent) Family() string {
	if m.Fam == "" {
		return FamilyMock
	}
	return m.Fam
}

// Name identifica al agente simulado.
func (m MockAgent) Name() string { return "mock:" + m.ID }

// Run llama a Fn.
func (m MockAgent) Run(_ context.Context, req AgentRequest) (AgentResult, error) {
	if m.Fn == nil {
		return AgentResult{}, errors.New("mock sin función")
	}
	if req.Edit && len(req.AddDirs) > 0 {
		return AgentResult{}, errors.New("un rol de edición no recibe directorios adicionales")
	}
	if err := checkImages(req); err != nil {
		return AgentResult{}, err
	}
	out, err := m.Fn(req)
	return AgentResult{Output: out}, err
}

// LookPath resuelve el binario de un proveedor: PATH o ~/.local/bin.
func LookPath(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", name)
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("no se encuentra la CLI %q (instálala o indica binary en models.json)", name)
}
