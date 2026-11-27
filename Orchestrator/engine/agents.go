// Package orchestrator implementa `bf`, el orquestador de Black Factory:
// encadena los motores deterministas (1_Intake → 6_Filtro_de_Riesgo y
// GengiSWAP) e invoca agentes de distintos proveedores en cada rol. Los
// agentes solo producen texto (roles de solo lectura) o editan su worktree
// (chef); todas las compuertas siguen siendo los motores.
package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
}

// AgentResult es la respuesta de un agente.
type AgentResult struct {
	Output   string
	Duration time.Duration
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
}

// Family devuelve la familia del proveedor.
func (a CLIAgent) Family() string {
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
		args = []string{"-p", "--output-format", "text", "--setting-sources", "user", "--no-session-persistence"}
		if req.Edit {
			args = append(args, "--permission-mode", "acceptEdits", "--allowedTools", "Read,Edit,Write,Grep,Glob",
				"--disallowedTools", "Bash,WebFetch,WebSearch,NotebookEdit")
		} else {
			args = append(args, "--allowedTools", "Read,Grep,Glob", "--disallowedTools", "Bash,Edit,Write,NotebookEdit,WebFetch,WebSearch")
		}
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if a.Model != "" {
			args = append(args, "--model", a.Model)
		}
	case "codex":
		sandbox := "read-only"
		if req.Edit {
			sandbox = "workspace-write" // escritura solo en -C (el worktree)
		}
		args = []string{"exec", "--skip-git-repo-check", "--sandbox", sandbox, "-C", req.WorkDir}
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if a.Model != "" {
			args = append(args, "-m", a.Model)
		}
		args = append(args, "-")
	case "agy":
		mode := "plan"
		if req.Edit {
			mode = "accept-edits"
		}
		args = []string{"-p", req.Prompt, "--mode", mode}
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
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = req.WorkDir
	return cmd, stdin, nil
}

// Run ejecuta la CLI y devuelve su salida estándar.
func (a CLIAgent) Run(ctx context.Context, req AgentRequest) (AgentResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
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
	err = cmd.Run()
	res := AgentResult{Output: out.String(), Duration: time.Since(start)}
	if err != nil {
		msg := strings.TrimSpace(errOut.String())
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		return res, fmt.Errorf("%s (%s): %w: %s", a.Name(), req.Role, err, msg)
	}
	return res, nil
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
