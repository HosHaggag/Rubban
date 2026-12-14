//go:build !windows

package server

import (
	"os/exec"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/procutil"
)

// A child that starts while Close runs (a port forward or a log reader asked for at that moment) is
// registered after killAll: it must be ended too, not kept in a fresh set nobody kills.
func TestAChildRegisteredAfterCloseIsKilled(t *testing.T) {
	var p processes
	p.killAll()
	cmd := exec.Command("sleep", "30")
	procutil.Configure(cmd)
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep binary:", err)
	}
	p.add(cmd.Process)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the child registered after killAll is still running")
	}
}
