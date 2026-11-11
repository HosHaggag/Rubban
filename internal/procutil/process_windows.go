//go:build windows

package procutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// CreateNoWindow is the CREATE_NO_WINDOW creation flag: no console window for the child.
const CreateNoWindow = 0x08000000

// Configure hides the child's window and keeps it from opening a console.
func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: CreateNoWindow}
}

// Kill closes the whole process tree with taskkill, falling back to Process.Kill.
func Kill(p *os.Process) {
	if p == nil {
		return
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	killer := exec.Command(filepath.Join(root, "System32", "taskkill.exe"), "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	Configure(killer)
	if err := killer.Run(); err != nil {
		_ = p.Kill()
	}
}
