package procutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRandomHex(t *testing.T) {
	a, b := RandomHex(6), RandomHex(6)
	if len(a) != 12 || len(b) != 12 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("RandomHex: %q %q", a, b)
	}
}

func TestWriteFileAtomicReplacesWithoutLeavingTemporaries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefs.json")
	if err := WriteFileAtomic(path, []byte("one"), 0o600, 6); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("two"), 0o600, 6); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "two" {
		t.Fatalf("content %q %v", data, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
	if err := WriteFileAtomic(filepath.Join(dir, "missing", "x"), []byte("x"), 0o600, 6); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}
