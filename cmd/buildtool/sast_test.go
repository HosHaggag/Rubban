package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scripts/sast.sh runs before a release, and its exit code is what says whether to go on. It ended with
// "Done" and 0 when gitleaks had found a secret. Every tool is a stand-in here: nothing is installed or
// downloaded, and nothing of this checkout is scanned.
func TestTheSecurityScanFailsWhenASecretIsFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sast.sh runs on Linux, WSL and macOS")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sast.sh"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir() // GOPATH and HOME of the run: the script takes its tools from there first
	stub := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(root, "bin")
	stub(filepath.Join(bin, "go"), `[ "$1 $2" = "env GOPATH" ] && echo "`+root+`" && exit 0; echo "unexpected: go $*" >&2; exit 1`)
	stub(filepath.Join(bin, "python3"), `cat > /dev/null`)
	for _, name := range []string{"govulncheck", "gosec", "staticcheck", "trivy", "npm"} {
		stub(filepath.Join(bin, name), "exit 0")
	}
	stub(filepath.Join(root, ".venv-semgrep", "bin", "semgrep"), "exit 0")
	stub(filepath.Join(bin, "gitleaks"), `if [ "$1" = "$SECRET_IN" ]; then echo "leaks found: 1" >&2; exit 1; fi; echo "no leaks found" >&2`)

	for secretIn, want := range map[string]int{"nowhere": 0, "dir": 1, "git": 1} {
		cmd := exec.Command(bash, script, filepath.Join(root, "out"))
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOME="+root, "SECRET_IN="+secretIn)
		out, _ := cmd.CombinedOutput()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("secret in %q: exit code %d, want %d\n%s", secretIn, got, want, out)
		}
		if failed := strings.Contains(string(out), "Done with failures"); failed != (want == 1) {
			t.Errorf("secret in %q: the last line does not say so\n%s", secretIn, out)
		}
	}
}
