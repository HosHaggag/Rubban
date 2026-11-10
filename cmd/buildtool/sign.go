package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HosHaggag/rubban/internal/updater"
)

// Release signing: `keygen` makes the key pair once, `sign` signs the release files in CI with the
// private key from the RUBBAN_SIGNING_KEY secret, `verify` checks a file against the public keys
// compiled into this build. The format is described in internal/updater/signature.go.

const signingKeyEnv = "RUBBAN_SIGNING_KEY"

// pubkeyFile is where keygen records the public key, relative to the repository root.
const pubkeyFile = "internal/updater/pubkey.go"

// cmdKeygen writes a new private key to a file outside the repository and adds the public key to
// pubkey.go. The private key is written once, with owner-only permissions, and never printed.
func cmdKeygen(args []string) error {
	out := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--out":
			if i+1 >= len(args) {
				return errors.New("--out needs a file path")
			}
			i++
			out = args[i]
		default:
			return fmt.Errorf("unknown argument %q (usage: keygen --out <private key file>)", args[i])
		}
	}
	if out == "" {
		return errors.New("keygen --out <private key file>: say where to write the private key (outside the repository)")
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	if abs, err := filepath.Abs(out); err == nil {
		if rel, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(rel, "..") {
			return errors.New("the private key must not be written inside the repository")
		}
	}
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%s exists; keygen does not overwrite a key", out)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	encodedPriv := base64.StdEncoding.EncodeToString(priv)
	encodedPub := base64.StdEncoding.EncodeToString(pub)
	if err := os.WriteFile(out, []byte(encodedPriv+"\n"), 0o600); err != nil {
		return err
	}
	if err := addPublicKey(filepath.Join(root, pubkeyFile), encodedPub, updater.KeyID(pub)); err != nil {
		return err
	}
	fmt.Printf("Release key %s\n", updater.KeyID(pub))
	fmt.Printf("  public key:  %s (added to %s; commit it)\n", encodedPub, pubkeyFile)
	fmt.Printf("  private key: written to %s (owner-only; keep it out of git)\n", out)
	fmt.Printf("Next: put the file's one line into the GitHub Actions secret %s, then release.\n", signingKeyEnv)
	return nil
}

// addPublicKey inserts a key line between the keygen markers of pubkey.go.
func addPublicKey(path, encodedPub, keyID string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	src := string(data)
	const marker = "\t// keygen:end\n"
	if strings.Count(src, marker) != 1 {
		return errors.New(path + " has no single keygen:end marker; add the key by hand")
	}
	if strings.Contains(src, encodedPub) {
		return nil
	}
	line := fmt.Sprintf("\t%q, // key %s\n", encodedPub, keyID)
	src = strings.Replace(src, marker, line+marker, 1)
	return os.WriteFile(path, []byte(src), 0o644)
}

// signingKey loads the private key from --key <file> or the RUBBAN_SIGNING_KEY environment variable.
func signingKey(keyFile string) (ed25519.PrivateKey, error) {
	encoded := os.Getenv(signingKeyEnv)
	if keyFile != "" {
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		encoded = string(data)
	}
	if strings.TrimSpace(encoded) == "" {
		return nil, errors.New("no signing key: pass --key <file> or set " + signingKeyEnv + " (a release must not be published unsigned)")
	}
	priv, err := updater.ParsePrivateKey(encoded)
	if err != nil {
		return nil, errors.New("the signing key is " + err.Error())
	}
	return priv, nil
}

// cmdSign writes <file>.sig next to each file.
func cmdSign(args []string) error {
	keyFile := ""
	var files []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--key" {
			if i+1 >= len(args) {
				return errors.New("--key needs a file path")
			}
			i++
			keyFile = args[i]
			continue
		}
		files = append(files, args[i])
	}
	if len(files) == 0 {
		return errors.New("sign [--key <file>] <file>...: nothing to sign")
	}
	priv, err := signingKey(keyFile)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	for _, f := range files {
		if strings.HasSuffix(f, ".sig") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(f+".sig", []byte(updater.Sign(priv, data)), 0o644); err != nil {
			return err
		}
		fmt.Printf("Signed %s with key %s\n", f, updater.KeyID(pub))
	}
	return nil
}

// cmdVerify checks <file> against <file>.sig with the keys compiled into this build.
func cmdVerify(args []string) error {
	if len(args) == 0 {
		return errors.New("verify <file>...: nothing to verify")
	}
	keys := updater.TrustedKeys()
	if len(keys) == 0 {
		return errors.New(pubkeyFile + " holds no public key; run keygen first")
	}
	for _, f := range args {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		sig, err := os.ReadFile(f + ".sig")
		if err != nil {
			return err
		}
		keyID, err := updater.Verify(keys, data, sig)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		fmt.Printf("OK %s (key %s)\n", f, keyID)
	}
	return nil
}
