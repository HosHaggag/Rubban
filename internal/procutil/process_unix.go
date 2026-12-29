//go:build !windows

package procutil

import (
	"os"
	"os/exec"
	"syscall"
)

// Configure puts the child in its own process group, so Kill can end everything it starts.
func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// EndWithUs is for Windows: elsewhere nothing ties a child to the life of the process that started it.
func EndWithUs(*os.Process) {}

// Kill terminates the child's process group, falling back to the process itself.
func Kill(p *os.Process) {
	if p == nil {
		return
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGTERM); err == nil {
		return
	}
	_ = p.Kill()
}
