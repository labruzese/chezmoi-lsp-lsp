//go:build unix

package chezmoi

import (
	"os/exec"
	"syscall"
)

// detach gives cmd its own session, so that neither it nor its children can
// open the editor's terminal, and kills the whole group on cancellation.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
