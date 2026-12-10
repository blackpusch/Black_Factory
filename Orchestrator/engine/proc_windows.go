//go:build windows

package orchestrator

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

// commandContext crea un exec.Cmd que termina el árbol completo de procesos
// mediante taskkill al vencer el contexto y fija WaitDelay para cerrar pipes.
func commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}
