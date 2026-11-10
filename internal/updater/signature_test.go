package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestSignatureRoundTripAndFormat(t *testing.T) {
	pub, priv := testKey(t)
	data := []byte(`{"version":"1.2.3"}`)
	sig := Sign(priv, data)
	fields := strings.Fields(sig)
	if len(fields) != 3 || fields[0] != SignatureFormat || fields[1] != KeyID(pub) || !strings.HasSuffix(sig, "\n") {
		t.Fatalf("signature line %q", sig)
	}
	if len(KeyID(pub)) != 16 {
		t.Fatalf("key id %q", KeyID(pub))
	}
	keyID, err := Verify([]ed25519.PublicKey{pub}, data, []byte(sig))
	if err != nil || keyID != KeyID(pub) {
		t.Fatalf("verify: %q %v", keyID, err)
	}
	// The same key encoded and parsed again still verifies.
	parsed, err := ParsePublicKey(base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify([]ed25519.PublicKey{parsed}, data, []byte(sig)); err != nil {
		t.Fatal(err)
	}
	privParsed, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(priv))
	if err != nil || !privParsed.Equal(priv) {
		t.Fatalf("private key round trip: %v", err)
	}
}

func TestVerifyRejectsTamperingWrongKeysAndMalformedFiles(t *testing.T) {
	pub, priv := testKey(t)
	other, otherPriv := testKey(t)
	data := []byte("release manifest")
	sig := []byte(Sign(priv, data))

	if _, err := Verify([]ed25519.PublicKey{pub}, []byte("release manifesT"), sig); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered data: %v", err)
	}
	if _, err := Verify([]ed25519.PublicKey{other}, data, sig); !errors.Is(err, ErrBadSignature) {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := Verify([]ed25519.PublicKey{pub}, data, []byte(Sign(otherPriv, data))); !errors.Is(err, ErrBadSignature) {
		t.Errorf("signature by another key: %v", err)
	}
	// A rotation list: the second key verifies even when the file names the first key's id.
	forged := strings.Replace(string(Sign(otherPriv, data)), KeyID(other), KeyID(pub), 1)
	if id, err := Verify([]ed25519.PublicKey{pub, other}, data, []byte(forged)); err != nil || id != KeyID(other) {
		t.Errorf("rotation list: %q %v", id, err)
	}
	if _, err := Verify(nil, data, sig); !errors.Is(err, ErrNoTrustedKeys) {
		t.Errorf("no keys: %v", err)
	}
	flipped := append([]byte(nil), sig...)
	flipped[len(flipped)-3] ^= 0x01
	if _, err := Verify([]ed25519.PublicKey{pub}, data, flipped); !errors.Is(err, ErrBadSignature) {
		t.Errorf("flipped byte: %v", err)
	}
	for name, bad := range map[string]string{
		"empty":        "",
		"other format": "minisign abcdef0123456789 " + strings.Fields(string(sig))[2],
		"short id":     SignatureFormat + " abc " + strings.Fields(string(sig))[2],
		"non-hex id":   SignatureFormat + " zzzzzzzzzzzzzzzz " + strings.Fields(string(sig))[2],
		"bad base64":   SignatureFormat + " " + KeyID(pub) + " not*base64",
		"short sig":    SignatureFormat + " " + KeyID(pub) + " " + base64.StdEncoding.EncodeToString([]byte("short")),
		"two lines":    string(sig) + string(sig),
		"too large":    SignatureFormat + " " + KeyID(pub) + " " + strings.Repeat("A", MaxSignatureSize),
	} {
		if _, err := Verify([]ed25519.PublicKey{pub}, data, []byte(bad)); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParsePublicKey("not base64"); err == nil {
		t.Error("bad public key accepted")
	}
	if _, err := ParsePublicKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Error("short public key accepted")
	}
	if _, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(pub)); err == nil {
		t.Error("public key accepted as private key")
	}
}

func TestEmbeddedKeysParseAndBlankLinesAreIgnored(t *testing.T) {
	saved := embeddedPublicKeys
	defer func() { embeddedPublicKeys = saved }()
	// Whatever pubkey.go holds today must parse (TrustedKeys panics on a broken entry).
	_ = TrustedKeys()
	pub, _ := testKey(t)
	embeddedPublicKeys = []string{"", "  ", base64.StdEncoding.EncodeToString(pub)}
	keys := TrustedKeys()
	if len(keys) != 1 || !keys[0].Equal(pub) {
		t.Fatalf("keys %v", keys)
	}
	embeddedPublicKeys = []string{"garbage"}
	defer func() {
		if recover() == nil {
			t.Error("a broken embedded key did not panic")
		}
	}()
	TrustedKeys()
}
