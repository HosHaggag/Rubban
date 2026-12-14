// Package tlsinfotest makes TLS Secrets for tests: a fresh self-signed certificate and key, and the
// strings that must never appear in a payload that is not a Reveal.
package tlsinfotest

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

// Secret is a kubernetes.io/tls Secret object (as the API returns it) with the parts a test checks.
type Secret struct {
	Object map[string]any
	// Forbidden are the values, encoded and decoded, that no list, watch, search or details payload
	// may contain.
	Forbidden []string
}

// New returns a TLS Secret for name in namespace whose certificate names dnsNames and expires at notAfter.
func New(t testing.TB, namespace, name string, dnsNames []string, notAfter time.Time) Secret {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: dnsNames[0]}, DNSNames: dnsNames, NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	crt, k := base64.StdEncoding.EncodeToString(certPEM), base64.StdEncoding.EncodeToString(keyPEM)
	obj := map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls",
		"metadata": map[string]any{"name": name, "namespace": namespace, "uid": "uid-" + name},
		"data":     map[string]any{"tls.crt": crt, "tls.key": k}}
	// Middle slices of the encodings: a payload holding a value in any form contains them.
	forbidden := []string{crt[40:80], k[40:80], string(certPEM[40:80]), string(keyPEM[40:80]), "PRIVATE KEY", "BEGIN CERTIFICATE"}
	return Secret{Object: obj, Forbidden: forbidden}
}
