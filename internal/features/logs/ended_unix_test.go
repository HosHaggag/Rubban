//go:build !windows

package logs

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/coder/websocket"
)

// A stream that ends by itself has nothing left to kill: its kubectl's process number can belong to
// another program. A process that kubectl leaves in its group stands in for that program here, since it
// too is reached through the number and is not kubectl.
func TestAPodsLogStreamThatEndedSignalsNobody(t *testing.T) {
	dir := t.TempDir()
	pidFile, kubectl := filepath.Join(dir, "pid"), filepath.Join(dir, "kubectl")
	if err := os.WriteFile(kubectl, []byte("#!/bin/sh\nsleep 30 >/dev/null 2>&1 &\necho $! > '"+pidFile+"'\necho 'job done'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	lb := &logBackend{t: t, b: server.New(server.Options{DataDir: filepath.Join(dir, "data"), KubectlPath: kubectl, DisableLive: true})}
	t.Cleanup(func() { lb.b.Close() })
	conn, err := lb.b.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	lb.conn = conn
	lc := lb.dial(url.Values{"context": {"dev"}, "namespace": {"apps"}, "pod": {"job-1"}})
	fwdWaitFor(t, "the end of the stream", func() bool { closed, _ := lc.isClosed(); return closed })
	if _, status := lc.isClosed(); status != websocket.StatusNormalClosure || lc.all() != "job done\n" {
		t.Fatalf("status %d %q", status, lc.all())
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for i := 0; i < 30; i++ {
		stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if syscall.Kill(pid, 0) != nil || strings.Contains(string(stat), ") Z ") {
			t.Fatal("the end of the stream signalled the process number of a kubectl that had exited")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
