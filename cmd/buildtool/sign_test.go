package main

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/updater"
)

// fakeRepo makes a repository root with VERSION and an empty pubkey.go, and makes it the working
// directory for the test (repoRoot walks up from the working directory).
func fakeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(root, filepath.FromSlash(pubkeyFile))
	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package updater\n\nvar embeddedPublicKeys = []string{\n\t// keygen:begin\n\t// keygen:end\n}\n"
	if err := os.WriteFile(pub, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	return root
}

func TestKeygenSignAndVerifyRoundTrip(t *testing.T) {
	root := fakeRepo(t)
	keyFile := filepath.Join(t.TempDir(), "release.key")
	if err := cmdKeygen([]string{"--out", keyFile}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(keyFile); err != nil || (st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("key file: %v %v", st, err)
	}
	keyData, _ := os.ReadFile(keyFile)
	priv, err := updater.ParsePrivateKey(string(keyData))
	if err != nil {
		t.Fatal(err)
	}
	pubSrc, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(pubkeyFile)))
	if !strings.Contains(string(pubSrc), "// keygen:begin\n\t\"") || !strings.Contains(string(pubSrc), "// key ") {
		t.Fatalf("pubkey.go not updated:\n%s", pubSrc)
	}
	if err := cmdKeygen([]string{"--out", keyFile}); err == nil || !strings.Contains(err.Error(), "does not overwrite") {
		t.Fatalf("overwrite allowed: %v", err)
	}
	if err := cmdKeygen([]string{"--out", filepath.Join(root, "inside.key")}); err == nil || !strings.Contains(err.Error(), "inside the repository") {
		t.Fatalf("key inside the repo allowed: %v", err)
	}
	if err := cmdKeygen(nil); err == nil {
		t.Fatal("keygen without --out accepted")
	}

	// sign: by --key and by the environment, skipping .sig inputs.
	zip := filepath.Join(root, "Rubban-0.1.0-Windows-x64.zip")
	manifest := filepath.Join(root, "latest.json")
	_ = os.WriteFile(zip, []byte("zip bytes"), 0o644)
	_ = os.WriteFile(manifest, []byte(`{"version":"0.1.0"}`), 0o644)
	if err := cmdSign([]string{zip}); err == nil || !strings.Contains(err.Error(), "no signing key") {
		t.Fatalf("signing without a key: %v", err)
	}
	if err := cmdSign([]string{"--key", keyFile, zip, manifest, zip + ".sig"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(signingKeyEnv, strings.TrimSpace(string(keyData)))
	if err := cmdSign([]string{manifest}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(signingKeyEnv, "not a key")
	if err := cmdSign([]string{manifest}); err == nil {
		t.Fatal("a malformed key signed something")
	}
	sig, _ := os.ReadFile(zip + ".sig")
	if _, err := updater.Verify([]ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}, []byte("zip bytes"), sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
	if _, err := os.Stat(zip + ".sig.sig"); !os.IsNotExist(err) {
		t.Fatal("a .sig file was signed")
	}
}
