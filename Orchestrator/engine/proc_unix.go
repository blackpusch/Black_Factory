//go:build !windows

package orchestrator

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// commandContext crea un exec.Cmd aislado en su propio grupo de procesos para
// poder terminar el árbol completo al vencer el contexto y evitar bloqueos de pipes.
func commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}
