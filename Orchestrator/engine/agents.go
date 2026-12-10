// Package orchestrator implementa `bf`, el orquestador de Black Factory:
// encadena los motores deterministas (1_Intake → 6_Filtro_de_Riesgo y
// GengiSWAP) e invoca agentes de distintos proveedores en cada rol. Los
// agentes solo producen texto (roles de solo lectura) o editan su worktree
// (chef); todas las compuertas siguen siendo los motores.
package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Familias de proveedor (para exigir que el revisor no sea de la familia del constructor).
const (
	FamilyAnthropic = "anthropic"
	FamilyOpenAI    = "openai"
	FamilyGoogle    = "google"
	FamilyMock      = "mock"
)

// AgentRequest es una tarea para un agente.
type AgentRequest struct {
	Role    string   // intake | spec | prep | chef | reviewer:<rol>
	WorkDir string   // directorio de trabajo (el único escribible si Edit)
	AddDirs []string // directorios de contexto (solo para roles de solo lectura)
	Prompt  string
	Edit    bool          // puede editar archivos en WorkDir (solo el chef)
	Timeout time.Duration // 0 = 30 min
	// Meta va solo a la telemetría (p. ej. chunk e intento del chef), nunca al agente.
	Meta map[string]any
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

// Agent ejecuta una petición.
type Agent interface {
	Family() string
	Name() string
	Run(ctx context.Context, req AgentRequest) (AgentResult, error)
}

// CLIAgent invoca una CLI de agente instalada (claude, codex o agy).
type CLIAgent struct {
	Provider string // claude | codex | agy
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
	switch {
	case strings.HasPrefix(m, "claude") || m == "opus" || m == "sonnet" || m == "haiku" || m == "fable":
		return FamilyAnthropic
	case strings.HasPrefix(m, "gpt") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "codex"):
		return FamilyOpenAI
	case strings.HasPrefix(m, "gemini"):
		return FamilyGoogle
	}
	switch a.Provider {
	case "claude":
		return FamilyAnthropic
	case "codex":
		return FamilyOpenAI
	case "agy":
		return FamilyGoogle
	}
	return a.Provider
}

// Name identifica al agente en los registros.
func (a CLIAgent) Name() string {
	if a.Model != "" {
		return a.Provider + ":" + a.Model
	}
	return a.Provider
}

// command construye la invocación no interactiva de cada CLI. El prompt va
// por stdin en claude y codex, y como argumento en agy.
func (a CLIAgent) command(ctx context.Context, req AgentRequest) (*exec.Cmd, string, error) {
	bin := a.Binary
	if bin == "" {
		bin = a.Provider
	}
	var args []string
	stdin := req.Prompt
	switch a.Provider {
	case "claude":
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
		prompt := req.Prompt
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
	default:
		return nil, "", fmt.Errorf("proveedor desconocido %q (claude | codex | agy)", a.Provider)
	}
	if req.Edit && len(req.AddDirs) > 0 {
		// En modo edición los directorios adicionales serían escribibles.
		return nil, "", fmt.Errorf("%s: un rol de edición no recibe directorios adicionales", req.Role)
	}
	cmd := commandContext(ctx, bin, args...)
	cmd.Dir = req.WorkDir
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
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, stdin, err := a.command(cctx, req)
	if err != nil {
		return AgentResult{}, err
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	start := time.Now()
	runErr := cmd.Run()
	res := AgentResult{Duration: time.Since(start)}
	text, usage, provErr := parseOutput(a.Provider, out.String())
	res.Output, res.Usage = text, usage
	if ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return res, fmt.Errorf("%s (%s): %w tras %s", a.Name(), req.Role, ErrTimeout, timeout)
	}
	stderr := tailStr(strings.TrimSpace(errOut.String()), 2000)
	if provErr != "" {
		if q := quotaErr(a.Name(), req.Role, provErr); q != nil {
			return res, q
		}
		return res, fmt.Errorf("%s (%s): %s", a.Name(), req.Role, provErr)
	}
	if runErr != nil {
		if q := quotaErr(a.Name(), req.Role, stderr+" "+tailStr(out.String(), 1000)); q != nil {
			return res, q
		}
		return res, fmt.Errorf("%s (%s): %w: %s", a.Name(), req.Role, runErr, stderr)
	}
	if strings.TrimSpace(res.Output) == "" && !req.Edit {
		if q := quotaErr(a.Name(), req.Role, stderr); q != nil {
			return res, q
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

// parseOutput extrae la respuesta, el consumo y el error del proveedor de la
// salida JSON de cada CLI. Si la salida no es JSON, la devuelve tal cual.
func parseOutput(provider, raw string) (text string, u Usage, provErr string) {
	switch provider {
	case "claude":
		var d struct {
			Result    string  `json:"result"`
			IsError   bool    `json:"is_error"`
			Subtype   string  `json:"subtype"`
			TotalCost float64 `json:"total_cost_usd"`
			Usage     struct {
				Input      int `json:"input_tokens"`
				Output     int `json:"output_tokens"`
				CacheRead  int `json:"cache_read_input_tokens"`
				CacheWrite int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
			ModelUsage map[string]json.RawMessage `json:"modelUsage"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(raw)), &d) != nil {
			return raw, u, ""
		}
		u = Usage{Input: d.Usage.Input, Output: d.Usage.Output, CacheRead: d.Usage.CacheRead, CacheWrite: d.Usage.CacheWrite, CostUSD: d.TotalCost}
		for m := range d.ModelUsage {
			u.Model = m
		}
		if d.IsError {
			return d.Result, u, "error del proveedor (" + d.Subtype + "): " + d.Result
		}
		return d.Result, u, ""
	case "codex":
		var last, errMsg string
		for _, line := range strings.Split(raw, "\n") {
			var ev struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Error   *struct {
					Message string `json:"message"`
				} `json:"error"`
				Item struct {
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
			if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
				continue
			}
			switch ev.Type {
			case "item.completed":
				if ev.Item.Type == "agent_message" {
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
				if ev.Error != nil {
					errMsg = ev.Error.Message
				}
			}
		}
		return last, u, errMsg
	case "agy":
		var d struct {
			Status   string `json:"status"`
			Response string `json:"response"`
			Error    string `json:"error"`
			Usage    struct {
				Input     int `json:"input_tokens"`
				Output    int `json:"output_tokens"`
				Thinking  int `json:"thinking_tokens"`
				CacheRead int `json:"cache_read_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(raw)), &d) != nil {
			return raw, u, ""
		}
		u = Usage{Input: d.Usage.Input, Output: d.Usage.Output, Reasoning: d.Usage.Thinking, CacheRead: d.Usage.CacheRead}
		if d.Status == "ERROR" || d.Error != "" {
			return d.Response, u, d.Error
		}
		return d.Response, u, ""
	}
	return raw, u, ""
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
