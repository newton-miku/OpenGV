package castpair

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
)

var errInvite = errors.New("invalid cast invitation")

const maxInviteBody = 16 << 10

// The invitation grammar is deliberately narrower than a general URL. Nothing
// is unescaped, resolved, or passed to an HTTP client as an arbitrary URL.
func parseInvite(text string) (netip.AddrPort, string, *x509.Certificate, error) {
	bad := func() (netip.AddrPort, string, *x509.Certificate, error) { return netip.AddrPort{}, "", nil, errInvite }
	if len(text) > maxInviteBody {
		return bad()
	}
	rest, ok := strings.CutPrefix(text, "ogvcast://")
	if !ok {
		return bad()
	}
	authority, tail, ok := strings.Cut(rest, "/watch?cert=")
	if !ok {
		return bad()
	}
	dst, err := netip.ParseAddrPort(authority)
	if err != nil || !dst.Addr().Is4() || !dst.Addr().IsPrivate() || dst.Port() == 0 || dst.String() != authority {
		return bad()
	}
	certText, token, ok := strings.Cut(tail, "#invite=")
	if !ok {
		return bad()
	}
	raw := base64.RawURLEncoding.Strict()
	if len(token) != raw.EncodedLen(32) {
		return bad()
	}
	b, err := raw.DecodeString(token)
	if err != nil || len(b) != 32 || raw.EncodeToString(b) != token {
		return bad()
	}
	der, err := raw.DecodeString(certText)
	if err != nil || raw.EncodeToString(der) != certText {
		return bad()
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil || leaf.IsCA || !bytes.Equal(leaf.RawIssuer, leaf.RawSubject) {
		return bad()
	}
	// A present key-usage restriction must permit TLS 1.3 handshake signatures.
	if leaf.KeyUsage != 0 && leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return bad()
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return bad()
	}
	switch leaf.SignatureAlgorithm {
	case x509.ECDSAWithSHA256, x509.ECDSAWithSHA384, x509.ECDSAWithSHA512:
	default:
		return bad()
	}
	if leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) != nil {
		return bad()
	}
	// A self-signed end-entity is an exact trust anchor, not a signing CA.
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: dst.Addr().String(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return bad()
	}
	return dst, token, leaf, nil
}
