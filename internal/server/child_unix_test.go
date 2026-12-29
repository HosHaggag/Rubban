//go:build !windows

package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// leavesOneBehind is a command that ends at once and leaves a process of its own group running (its output
// is elsewhere, so it does not hold the command's). After the command has been waited for, that process
// stands in for the unrelated program that got the command's process number: it is reached through the
// number and is not the command.
func leavesOneBehind(pidFile string) string {
	return "sleep 30 >/dev/null 2>&1 & echo $! > '" + pidFile + "'\n"
}

func survives(t *testing.T, pidFile string) bool {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for i := 0; i < 30; i++ {
		stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if syscall.Kill(pid, 0) != nil || strings.Contains(string(stat), ") Z ") {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

func TestKillOfAChildThatHasExitedSignalsNobody(t *testing.T) {
	b := New(Options{DataDir: t.TempDir(), DisableLive: true})
	defer b.Close()
	pidFile := filepath.Join(t.TempDir(), "pid")
	exited := make(chan int, 1)
	child, err := b.SpawnChild("/bin/sh", []string{"-c", leavesOneBehind(pidFile)}, nil, ChildHooks{Output: func(string) {}, Exited: func(code int) { exited <- code }})
	if err != nil {
		t.Fatal(err)
	}
	if code := <-exited; code != 0 {
		t.Fatalf("exit code %d", code)
	}
	child.Kill() // what Stop of a forward, a closed log tab and quitting do with a kubectl that ended long ago
	if !survives(t, pidFile) {
		t.Fatal("Kill used the process number of a child that had exited")
	}
}

func TestStopOfAProxyThatHasExitedSignalsNobody(t *testing.T) {
	dir := t.TempDir()
	pidFile, kubectl := filepath.Join(dir, "pid"), filepath.Join(dir, "kubectl")
	if err := os.WriteFile(kubectl, []byte("#!/bin/sh\necho 'Starting to serve on 127.0.0.1:1'\n"+leavesOneBehind(pidFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	b := New(Options{DataDir: t.TempDir(), KubectlPath: kubectl, DisableLive: true})
	defer b.Close()
	proxy, err := kubectlProxyStarter{b}.Start(context.Background(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	<-proxy.Done()
	proxy.Stop() // what the pool does when a request finds the connection broken
	if !survives(t, pidFile) {
		t.Fatal("Stop used the process number of a proxy that had exited")
	}
}
