// Package tlsinfo derives what a TLS Secret's certificate says about itself (validity, names,
// issuer) so lists and details can show when it expires. Only these derived fields ever leave the
// backend: the certificate bytes and the key are never copied into the result.
package tlsinfo

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	maxCertBytes = 256 * 1024 // a tls.crt larger than this is not parsed
	maxNames     = 50
	maxText      = 300
)

// SecretType is the type of Secret this applies to.
const SecretType = "kubernetes.io/tls"

// FromSecretData reads the first certificate of tls.crt in a Secret's data map (base64 values, as
// the API returns them). It returns nil when there is no readable certificate.
func FromSecretData(data map[string]any) map[string]any {
	encoded, _ := data["tls.crt"].(string)
	if encoded == "" || len(encoded) > maxCertBytes*4/3+4 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil
	}
	return FromPEM(raw)
}

// FromPEM reads the first CERTIFICATE block of a PEM bundle.
func FromPEM(raw []byte) map[string]any {
	for len(raw) > 0 {
		var block *pem.Block
		block, raw = pem.Decode(raw)
		if block == nil {
			return nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return map[string]any{"error": "The certificate in tls.crt cannot be read"}
		}
		names := []any{}
		for i, name := range cert.DNSNames {
			if i == maxNames {
				break
			}
			names = append(names, clip(name))
		}
		// CheckSignatureFrom would also demand CA constraints, which a self-signed leaf does not have.
		selfSigned := cert.Subject.String() == cert.Issuer.String() && cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) == nil
		return map[string]any{
			"notBefore":  cert.NotBefore.UTC().Format(time.RFC3339),
			"notAfter":   cert.NotAfter.UTC().Format(time.RFC3339),
			"subject":    clip(cert.Subject.String()),
			"issuer":     clip(cert.Issuer.String()),
			"dnsNames":   names,
			"selfSigned": selfSigned,
		}
	}
	return nil
}

// clip cuts a name to maxText characters and writes a control, line-break or invisible formatting
// character as \uXXXX. Whoever made the certificate chose its names: a right-to-left override in a
// subject would otherwise turn the rest of a Problems line around ("…: expires in 3 days").
func clip(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	var out strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
