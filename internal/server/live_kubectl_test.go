//go:build !windows

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/live/livetest"
)

// ---------------------------------------------------------------------------------------------
// The kubectl proxy process

// lvFakeKubectl writes a stand-in for kubectl (never the real one) that records its arguments and
// either announces a proxy port or misbehaves.
func lvFakeKubectl(t *testing.T, body string) (path, argsFile, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile, pidFile = filepath.Join(dir, "args"), filepath.Join(dir, "pid")
	path = filepath.Join(dir, "kubectl")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\necho $$ > '" + pidFile + "'\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, argsFile, pidFile
}

func lvProcessGone(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == syscall.ESRCH
}

func TestKubectlProxyStarterRunsThroughTheRegistryAndCloseKillsIt(t *testing.T) {
	api := livetest.New()
	defer api.Close()
	api.Put("ADDED", lvConfigMap("a"))
	port := strings.TrimPrefix(api.BaseURL(), "http://127.0.0.1:")
	kubectl, argsFile, pidFile := lvFakeKubectl(t, "echo 'Starting to serve on 127.0.0.1:"+port+"'\nexec sleep 300\n")
	b := New(Options{DataDir: filepath.Join(t.TempDir(), "data"), KubectlPath: kubectl,
		UI: fstest.MapFS{"index.html": {Data: []byte("x")}}})
	conn, err := b.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn
	t.Cleanup(func() { _ = b.Close() })

	proxy, err := kubectlProxyStarter{b}.Start(context.Background(), "my-ctx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(proxy.BaseURL(), "http://127.0.0.1:"+port+"/rubban-") || len(strings.TrimPrefix(proxy.BaseURL(), "http://127.0.0.1:"+port+"/rubban-")) != 32 {
		t.Fatalf("base url %q", proxy.BaseURL())
	}
	argsRaw, _ := os.ReadFile(argsFile)
	args := strings.Fields(string(argsRaw))
	prefix := strings.TrimPrefix(proxy.BaseURL(), "http://127.0.0.1:"+port)
	want := []string{"--context=my-ctx", "proxy", "--address=127.0.0.1", "--port=0", "--api-prefix=" + prefix + "/", `--accept-hosts=^127\.0\.0\.1$`}
	if fmt.Sprint(args) != fmt.Sprint(want) {
		t.Fatalf("args %v", args)
	}
	pidRaw, _ := os.ReadFile(pidFile)
	var pid int
	_, _ = fmt.Sscanf(string(pidRaw), "%d", &pid)
	if pid == 0 || lvProcessGone(pid) {
		t.Fatalf("proxy process not running: pid %d", pid)
	}
	b.procs.mu.Lock()
	tracked := len(b.procs.set)
	b.procs.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("the proxy must be in the process registry, tracked=%d", tracked)
	}
	_ = b.Close()
	lvWait(t, "proxy process killed by Close", func() bool { return lvProcessGone(pid) })
	select {
	case <-proxy.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done must close when the process ends")
	}
}

func TestKubectlProxyStarterFailureModes(t *testing.T) {
	// Exits before announcing a port: 502 with kubectl's message.
	kubectl, _, _ := lvFakeKubectl(t, "echo 'error: context \"nope\" does not exist' >&2\nexit 1\n")
	b := New(Options{DataDir: t.TempDir(), KubectlPath: kubectl})
	defer b.Close()
	_, err := kubectlProxyStarter{b}.Start(context.Background(), "nope")
	var le *live.Error
	if !asLiveError(err, &le) || le.Status != 502 || !strings.HasPrefix(le.Message, "Cluster connection failed: error: context") {
		t.Fatalf("exit before ready: %#v", err)
	}

	// Never announces a port: the caller's deadline ends it and the process is killed.
	kubectl2, _, pidFile := lvFakeKubectl(t, "exec sleep 300\n")
	b2 := New(Options{DataDir: t.TempDir(), KubectlPath: kubectl2})
	defer b2.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := (kubectlProxyStarter{b2}).Start(ctx, "slow"); err == nil || ctx.Err() == nil {
		t.Fatalf("expected the start to time out: %v", err)
	}
	pidRaw, _ := os.ReadFile(pidFile)
	var pid int
	_, _ = fmt.Sscanf(string(pidRaw), "%d", &pid)
	lvWait(t, "slow proxy killed", func() bool { return pid != 0 && lvProcessGone(pid) })

	// kubectl missing: the 503 from requireTool.
	b3 := New(Options{DataDir: t.TempDir(), KubectlPath: filepath.Join(t.TempDir(), "absent")})
	defer b3.Close()
	_, err = kubectlProxyStarter{b3}.Start(context.Background(), "x")
	if !asLiveError(err, &le) || le.Status != 503 || !strings.Contains(le.Message, "kubectl is not installed") {
		t.Fatalf("missing tool: %#v", err)
	}

	// Through the pool all of those mark the proxy unavailable, and a closed backend refuses.
	_ = b3.Close()
	if _, err := (kubectlProxyStarter{b3}).Start(context.Background(), "x"); err == nil {
		t.Fatal("closed backend must refuse")
	}
}

func asLiveError(err error, target **live.Error) bool {
	if e, ok := err.(*live.Error); ok {
		*target = e
		return true
	}
	return false
}

// T-022: a context whose user has no credentials makes kubectl prompt for a user name and read the end
// of its closed stdin; the user gets what is wrong instead of "error: EOF", from the proxy and from a
// plain kubectl command alike.
func TestNoCredentialsPromptIsExplained(t *testing.T) {
	kubectl, _, _ := lvFakeKubectl(t, "printf 'Please enter Username: '\necho 'error: EOF' >&2\nexit 1\n")
	b := New(Options{DataDir: t.TempDir(), KubectlPath: kubectl})
	defer b.Close()
	_, err := kubectlProxyStarter{b}.Start(context.Background(), "no-credentials")
	var le *live.Error
	if !asLiveError(err, &le) || !strings.Contains(le.Message, "“no-credentials” has no credentials") || strings.Contains(le.Message, "EOF") {
		t.Fatalf("proxy: %#v", err)
	}
	_, err = b.Kube(context.Background(), []string{"--context=no-credentials", "get", "namespaces"}, RunOptions{})
	if err == nil || !strings.Contains(err.Error(), "“no-credentials” has no credentials") || strings.Contains(err.Error(), "EOF") {
		t.Fatalf("kubectl: %v", err)
	}
}

// proxyStandIn keeps its command line, as kubectl does (`exec sleep` would not).
const proxyStandIn = "echo 'Starting to serve on 127.0.0.1:1'\nsleep 300\n:\n"

func startStandIn(t *testing.T, dataDir string) (b *Backend, pid int) {
	t.Helper()
	kubectl, _, pidFile := lvFakeKubectl(t, proxyStandIn)
	b = New(Options{DataDir: dataDir, KubectlPath: kubectl, IdentityPoll: time.Hour})
	if _, err := (kubectlProxyStarter{b}).Start(context.Background(), "my-ctx"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(pidFile)
	_, _ = fmt.Sscanf(string(raw), "%d", &pid)
	return b, pid
}

// Not a test of its own: the Rubban that crashes in TestProxiesOfACrashedRubbanEndAtTheNextStart.
func TestHelperRubbanThatCrashes(t *testing.T) {
	dataDir := os.Getenv("RUBBAN_TEST_CRASH_DATA")
	if dataDir == "" {
		t.Skip("runs only as a child of another test")
	}
	_, pid := startStandIn(t, dataDir)
	fmt.Printf("proxy=%d\n", pid)
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}

// A Rubban that is killed cannot end its kubectl proxies. The next start on the same data folder does, and
// ends nothing else: not the proxies of another Rubban that still runs, and not a program that got the
// process number of a proxy that ended by itself.
func TestProxiesOfACrashedRubbanEndAtTheNextStart(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	crash := exec.Command(os.Args[0], "-test.run=^TestHelperRubbanThatCrashes$")
	crash.Env = append(os.Environ(), "RUBBAN_TEST_CRASH_DATA="+dataDir)
	out, _ := crash.Output()
	var left int
	_, _ = fmt.Sscanf(string(out), "proxy=%d", &left)
	if left == 0 || lvProcessGone(left) {
		t.Fatalf("no proxy outlived the crash: %q", out)
	}
	t.Cleanup(func() {
		if !lvProcessGone(left) {
			_ = syscall.Kill(-left, syscall.SIGKILL)
		}
	})

	running, inUse := startStandIn(t, dataDir)
	defer running.Close()

	other := exec.Command("sleep", "300")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	stale := running.recordProxy(other.Process.Pid, "/rubban-of-a-proxy-that-ended/")
	defer stale()

	next := New(Options{DataDir: dataDir, Runner: func(context.Context, string, []string, RunOptions) (Result, error) { return Result{}, nil }})
	defer next.Close()
	if _, err := next.Start(0); err != nil {
		t.Fatal(err)
	}
	lvWait(t, "the leftover proxy ended", func() bool { return lvProcessGone(left) })
	records := func() (names []string) {
		entries, _ := os.ReadDir(next.proxyRecords())
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	lvWait(t, "only the running proxy is on record", func() bool {
		return fmt.Sprint(records()) == fmt.Sprintf("[%d.json]", inUse)
	})
	if lvProcessGone(inUse) || lvProcessGone(other.Process.Pid) {
		t.Fatal("a process that is no leftover was ended")
	}
	raw, _ := os.ReadFile(filepath.Join(next.proxyRecords(), records()[0]))
	if strings.Contains(string(raw), "/rubban-") {
		t.Fatalf("the record gives away the path of the proxy: %s", raw)
	}
	_ = running.Close()
	lvWait(t, "a proxy that ended has no record", func() bool { return len(records()) == 0 })
}
