package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Release signing.
//
// Every release publishes latest.json.sig next to latest.json: an Ed25519 signature over the exact
// bytes of latest.json, made with the release key in the RUBBAN_SIGNING_KEY secret. The updater
// verifies that signature with the public keys compiled into the binary (pubkey.go) before it
// believes anything the manifest says. latest.json carries the SHA-256 and size of every download,
// so once the manifest is authentic the existing checksum check authenticates the zip or installer
// too. SHA256SUMS.txt, the zips and the installer get the same kind of .sig file for people who
// verify a download by hand.
//
// A .sig file is one line:
//
//	rubban-ed25519-v1 <key id> <base64 signature>
//
// The key id is the first 16 hex digits of the SHA-256 of the 32-byte public key. It names the key
// that signed, so a binary that trusts several keys (during a rotation) picks the right one, and it
// is what `buildtool keygen` prints so a key can be told apart in the GitHub secret and in pubkey.go.

// SignatureFormat is the first word of every .sig file.
const SignatureFormat = "rubban-ed25519-v1"

// MaxSignatureSize bounds a .sig download; a real one is under 200 bytes.
const MaxSignatureSize = 4096

// ErrNoTrustedKeys is returned when the build carries no release key: updates are refused rather
// than taken on trust.
var ErrNoTrustedKeys = errors.New("This build has no release signing key, so updates cannot be verified")

// ErrBadSignature is returned when a manifest's signature does not verify with any trusted key.
var ErrBadSignature = errors.New("Update rejected: the update manifest is not signed by Rubban's release key")

// KeyID identifies a public key: the first 16 hex digits of its SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// ParsePublicKey decodes a base64 Ed25519 public key as printed by `buildtool keygen`.
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("not a base64 Ed25519 public key")
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePrivateKey decodes a base64 Ed25519 private key (the 64-byte seed-and-public form that
// `buildtool keygen` writes and RUBBAN_SIGNING_KEY holds).
func ParsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("not a base64 Ed25519 private key")
	}
	return ed25519.PrivateKey(raw), nil
}

// Sign returns the one-line .sig content for data.
func Sign(priv ed25519.PrivateKey, data []byte) string {
	pub := priv.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(priv, data)
	return SignatureFormat + " " + KeyID(pub) + " " + base64.StdEncoding.EncodeToString(sig) + "\n"
}

// Signature is a parsed .sig file.
type Signature struct {
	KeyID string
	Bytes []byte
}

// ParseSignature reads a .sig file. Anything but one well-formed line is an error.
func ParseSignature(data []byte) (Signature, error) {
	if len(data) > MaxSignatureSize {
		return Signature{}, errors.New("the signature file is too large")
	}
	fields := strings.Fields(string(data))
	if len(fields) != 3 || fields[0] != SignatureFormat {
		return Signature{}, errors.New("the signature file is not in the " + SignatureFormat + " format")
	}
	if len(fields[1]) != 16 {
		return Signature{}, errors.New("the signature file names an invalid key id")
	}
	if _, err := hex.DecodeString(fields[1]); err != nil {
		return Signature{}, errors.New("the signature file names an invalid key id")
	}
	sig, err := base64.StdEncoding.DecodeString(fields[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Signature{}, errors.New("the signature file holds an invalid signature")
	}
	return Signature{KeyID: fields[1], Bytes: sig}, nil
}

// Verify checks that sigData is a valid signature over data by one of keys. It returns the key id
// that verified. The key id in the file only selects the key to try first; every trusted key is
// tried, so a wrong or forged id cannot bypass the check.
func Verify(keys []ed25519.PublicKey, data, sigData []byte) (string, error) {
	if len(keys) == 0 {
		return "", ErrNoTrustedKeys
	}
	sig, err := ParseSignature(sigData)
	if err != nil {
		return "", fmt.Errorf("%w (%s)", ErrBadSignature, err.Error())
	}
	ordered := make([]ed25519.PublicKey, 0, len(keys))
	for _, k := range keys {
		if KeyID(k) == sig.KeyID {
			ordered = append(ordered, k)
		}
	}
	for _, k := range keys {
		if KeyID(k) != sig.KeyID {
			ordered = append(ordered, k)
		}
	}
	for _, k := range ordered {
		if ed25519.Verify(k, data, sig.Bytes) {
			return KeyID(k), nil
		}
	}
	return "", ErrBadSignature
}

// TrustedKeys parses the public keys compiled into this build. An entry that does not parse is a
// build error, not a key to skip: it panics so a broken pubkey.go is caught by the first test run.
func TrustedKeys() []ed25519.PublicKey {
	keys := make([]ed25519.PublicKey, 0, len(embeddedPublicKeys))
	for _, encoded := range embeddedPublicKeys {
		if strings.TrimSpace(encoded) == "" {
			continue
		}
		key, err := ParsePublicKey(encoded)
		if err != nil {
			panic("internal/updater/pubkey.go: " + err.Error() + ": " + encoded)
		}
		keys = append(keys, key)
	}
	return keys
}
