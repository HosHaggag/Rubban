package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/procutil"
)

// Close ends every kubectl proxy, but a Rubban that crashed or was killed never got there, and its
// proxies went on running, each an open door to a cluster. On Windows they are tied to Rubban's own life
// (procutil.EndWithUs). Elsewhere each running proxy has a record in the data folder, and the next start
// ends those whose Rubban is gone.

// proxyRecord names one kubectl proxy so that it cannot be taken for anything else: a process number is
// used again, but the path prefix is random and made for this one process. Only its digest is kept,
// because whoever knows the prefix can use the proxy.
type proxyRecord struct {
	PID    int    `json:"pid"`
	Owner  int    `json:"owner"`  // the Rubban that started it
	Prefix string `json:"prefix"` // SHA-256 of the --api-prefix value
}

const apiPrefixFlag = "--api-prefix="

func (b *Backend) proxyRecords() string { return filepath.Join(b.dataDir, "proxies") }

func prefixDigest(prefix string) string {
	sum := sha256.Sum256([]byte(prefix))
	return hex.EncodeToString(sum[:])
}

// recordProxy writes the record of a proxy just started and returns the function that removes it once the
// process has ended.
func (b *Backend) recordProxy(pid int, prefix string) (forget func()) {
	if runtime.GOOS == "windows" {
		return func() {}
	}
	file := filepath.Join(b.proxyRecords(), strconv.Itoa(pid)+".json")
	data, _ := json.Marshal(proxyRecord{PID: pid, Owner: os.Getpid(), Prefix: prefixDigest(prefix)})
	// Without a record the proxy works as well; only a crash would leave it behind.
	if err := os.MkdirAll(b.proxyRecords(), 0o700); err != nil {
		return func() {}
	}
	if err := procutil.WriteFileAtomic(file, data, 0o600, 6); err != nil {
		return func() {}
	}
	return func() { _ = os.Remove(file) }
}

// endLeftoverProxies ends the recorded proxies whose Rubban has gone, and drops the records of processes
// that no longer run.
func (b *Backend) endLeftoverProxies() {
	entries, err := os.ReadDir(b.proxyRecords())
	if err != nil {
		return
	}
	ended := 0
	for _, entry := range entries {
		file := filepath.Join(b.proxyRecords(), entry.Name())
		data, err := os.ReadFile(file)
		var r proxyRecord
		if err != nil || filepath.Ext(file) != ".json" || json.Unmarshal(data, &r) != nil || r.PID <= 1 || r.Prefix == "" {
			continue
		}
		parent, command, known := processInfo(r.PID)
		if !known {
			continue
		}
		if !r.matches(command) {
			_ = os.Remove(file) // it ended, and the number may be another program's now
			continue
		}
		// The system gives a process another parent only when its own has ended. One that still has its
		// Rubban belongs to another window or a `rubban web` on the same data folder.
		if parent == r.Owner {
			continue
		}
		if p, err := os.FindProcess(r.PID); err == nil {
			procutil.Kill(p)
			ended++
		}
		_ = os.Remove(file)
	}
	if ended > 0 {
		b.logger.Info(fmt.Sprintf("Ended %d kubectl proxy processes that an earlier run left behind.", ended), nil)
	}
}

// matches reports whether a command line is that of the recorded proxy.
func (r proxyRecord) matches(command string) bool {
	for _, arg := range strings.Fields(command) {
		if prefix, ok := strings.CutPrefix(arg, apiPrefixFlag); ok && prefixDigest(prefix) == r.Prefix {
			return true
		}
	}
	return false
}

// processInfo asks ps for the parent and the command line of a process, both empty when there is no such
// process. known is false when ps cannot tell.
func processInfo(pid int) (parent int, command string, known bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-o", "ppid=", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	line := strings.TrimSpace(string(out))
	if line == "" {
		_, exited := err.(*exec.ExitError) // ps found nothing
		return 0, "", exited && ctx.Err() == nil
	}
	first, rest, _ := strings.Cut(line, " ")
	if parent, err = strconv.Atoi(first); err != nil {
		return 0, "", false
	}
	return parent, rest, true
}
