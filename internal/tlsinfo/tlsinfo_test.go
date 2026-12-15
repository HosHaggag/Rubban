package tlsinfo

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// Issue returns a PEM certificate for the names, signed by parent (self-signed when parent is nil),
// and its key in PEM. Exported to the package's tests only.
func issue(t *testing.T, cn string, names []string, notAfter time.Time, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) ([]byte, []byte, *x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn, Organization: []string{"Example"}}, DNSNames: names,
		NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter, IsCA: parent == nil, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	signer, signerKey := tmpl, key
	if parent != nil {
		signer, signerKey = parent, parentKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	keyDER, _ := x509.MarshalECPrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), cert, key
}

func TestTheFirstCertificateIsDescribed(t *testing.T) {
	notAfter := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	caPEM, _, ca, caKey := issue(t, "Example CA", nil, notAfter.Add(365*24*time.Hour), nil, nil)
	leafPEM, keyPEM, _, _ := issue(t, "shop.example.com", []string{"shop.example.com", "www.shop.example.com"}, notAfter, ca, caKey)
	info := FromSecretData(map[string]any{"tls.crt": base64.StdEncoding.EncodeToString(append(leafPEM, caPEM...)), "tls.key": base64.StdEncoding.EncodeToString(keyPEM)})
	if info["notAfter"] != "2027-01-02T03:04:05Z" || info["subject"] != "CN=shop.example.com,O=Example" || info["issuer"] != "CN=Example CA,O=Example" || info["selfSigned"] != false {
		t.Fatalf("%v", info)
	}
	if names := info["dnsNames"].([]any); len(names) != 2 || names[1] != "www.shop.example.com" {
		t.Fatalf("names %v", names)
	}
	if self := FromPEM(caPEM); self["selfSigned"] != true {
		t.Fatalf("self-signed %v", self)
	}
	if len(info) != 6 {
		t.Fatalf("only the six derived fields: %v", info)
	}
}

func TestNoCertificateNoInfo(t *testing.T) {
	for _, data := range []map[string]any{{}, {"tls.crt": "not base64!"}, {"tls.crt": base64.StdEncoding.EncodeToString([]byte("no pem here"))}} {
		if info := FromSecretData(data); info != nil {
			t.Fatalf("%v -> %v", data, info)
		}
	}
	bad := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("garbage")})
	if info := FromPEM(bad); info["error"] == nil || len(info) != 1 {
		t.Fatalf("%v", info)
	}
}

// A certificate's names are chosen by whoever made it: a right-to-left override, a line break or a NUL
// shows as \uXXXX instead of rearranging or breaking the line it is shown on.
func TestInvisibleCharactersInNamesAreShown(t *testing.T) {
	crt, _, _, _ := issue(t, "evil\u202egro.elpmaxe\n\x00x", []string{"a\nb.example", "c\x00d"}, time.Now().Add(time.Hour), nil, nil)
	info := FromPEM(crt)
	if info["subject"] != `CN=evil\u202egro.elpmaxe\u000a\u0000x,O=Example` {
		t.Fatalf("subject %q", info["subject"])
	}
	if names := info["dnsNames"].([]any); names[0] != `a\u000ab.example` || names[1] != `c\u0000d` {
		t.Fatalf("names %q", names)
	}
	if name := clip("ok.example ü 日本"); name != "ok.example ü 日本" {
		t.Fatalf("plain name changed: %q", name)
	}
}
