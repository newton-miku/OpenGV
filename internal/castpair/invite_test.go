package castpair

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var dstFixture = netip.MustParseAddrPort("192.168.77.23:4443")
var lanFixture = netip.MustParsePrefix("192.168.77.10/24")

func tokenFixture(c byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{c}, 32))
}
func certFixture(t *testing.T, curve elliptic.Curve, change func(*x509.Certificate)) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "cast test"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IP(dstFixture.Addr().AsSlice())}, BasicConstraintsValid: true}
	if change != nil {
		change(leaf)
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: parsed}
}

func inviteFixture(cert tls.Certificate, token string) string {
	return "ogvcast://" + dstFixture.String() + "/watch?cert=" + base64.RawURLEncoding.EncodeToString(cert.Certificate[0]) + "#invite=" + token
}

func TestCanonicalInvite(t *testing.T) {
	cert := certFixture(t, elliptic.P256(), nil)
	token := tokenFixture(1)
	text := inviteFixture(cert, token)
	dst, k, leaf, err := parseInvite(text)
	if err != nil || dst != dstFixture || k != token || !leaf.Equal(cert.Leaf) {
		t.Fatal("valid self-signed leaf invitation rejected or changed")
	}
	cases := map[string]string{"https": strings.Replace(text, "ogvcast://", "https://", 1), "public": strings.Replace(text, dstFixture.Addr().String(), "203.0.113.9", 1), "loopback": strings.Replace(text, dstFixture.Addr().String(), "127.0.0.1", 1), "metadata": strings.Replace(text, dstFixture.Addr().String(), "169.254.169.254", 1), "dns": strings.Replace(text, dstFixture.Addr().String(), "host.local", 1), "v6": strings.Replace(text, dstFixture.Addr().String(), "[::ffff:192.168.77.23]", 1), "userinfo": strings.Replace(text, "//", "//x@", 1), "missingPort": strings.Replace(text, ":4443/", "/", 1), "leadingZeroPort": strings.Replace(text, ":4443/", ":04443/", 1), "zeroPort": strings.Replace(text, ":4443/", ":0/", 1), "wrongPath": strings.Replace(text, "/watch?", "/api/view/join?", 1), "escaped": strings.Replace(text, "/watch?", "/%77atch?", 1), "extraQuery": strings.Replace(text, "#invite=", "&x=1#invite=", 1), "paddedToken": text + "=", "extraFragment": text + "#x", "shortToken": inviteFixture(cert, "abc"), "shortCert": strings.Replace(text, "?cert=", "?cert=A=", 1), "nonCanonicalCert": strings.Replace(text, "?cert=", "?cert=\r\n", 1), "multipleCerts": "ogvcast://" + dstFixture.String() + "/watch?cert=" + base64.RawURLEncoding.EncodeToString(append(append([]byte{}, cert.Certificate[0]...), cert.Certificate[0]...)) + "#invite=" + token}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, _, e := parseInvite(v); e == nil {
				t.Fatal("invalid invitation accepted")
			}
		})
	}
}

func TestRejectInvalidLeaf(t *testing.T) {
	for _, tc := range []struct {
		name   string
		curve  elliptic.Curve
		change func(*x509.Certificate)
	}{
		{"wrongCurve", elliptic.P384(), nil}, {"wrongIP", elliptic.P256(), func(c *x509.Certificate) { c.IPAddresses = []net.IP{net.ParseIP("192.168.77.99")} }}, {"commonNameOnly", elliptic.P256(), func(c *x509.Certificate) { c.IPAddresses = nil; c.Subject.CommonName = dstFixture.Addr().String() }}, {"ca", elliptic.P256(), func(c *x509.Certificate) { c.IsCA = true; c.KeyUsage |= x509.KeyUsageCertSign }}, {"expired", elliptic.P256(), func(c *x509.Certificate) {
			c.NotBefore = time.Now().Add(-2 * time.Hour)
			c.NotAfter = time.Now().Add(-time.Hour)
		}}, {"notYetValid", elliptic.P256(), func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Minute) }}, {"clientOnly", elliptic.P256(), func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := certFixture(t, tc.curve, tc.change)
			if _, _, _, err := parseInvite(inviteFixture(cert, tokenFixture(2))); err == nil {
				t.Fatal("invalid leaf accepted")
			}
		})
	}
	cert := certFixture(t, elliptic.P256(), nil)
	b := cert.Certificate[0]
	b[len(b)-1] ^= 1
	if _, _, _, err := parseInvite(inviteFixture(cert, tokenFixture(3))); err == nil {
		t.Fatal("tampered self-signature accepted")
	}
}

func TestDirectLANFilter(t *testing.T) {
	for _, tc := range []struct {
		dst, prefix string
		ok          bool
	}{
		{"192.168.77.23", "192.168.77.10/24", true}, {"10.1.2.3", "10.1.0.4/16", true}, {"172.31.254.250", "172.31.255.5/17", true}, {"172.15.1.2", "172.15.1.1/24", false}, {"172.32.1.2", "172.32.1.1/24", false},
		{"192.168.78.23", "192.168.77.10/24", false}, {"192.168.77.0", "192.168.77.10/24", false}, {"192.168.77.255", "192.168.77.10/24", false}, {"192.168.77.32", "192.168.77.33/27", false}, {"192.168.77.63", "192.168.77.33/27", false},
		{"192.168.77.23", "192.168.77.23/32", false}, {"192.168.77.23", "192.168.77.22/31", false}, {"192.168.77.23", "10.1.1.1/0", false}, {"8.8.8.8", "8.8.8.1/24", false},
		{"127.0.0.9", "127.0.0.1/8", false}, {"169.254.169.254", "169.254.1.10/16", false}, {"100.100.100.200", "100.100.100.10/24", false}, {"::ffff:192.168.77.23", "192.168.77.10/24", false}, {"fd00::1", "fd00::2/64", false},
	} {
		src, err := sourceAddress(netip.MustParseAddr(tc.dst), []netip.Prefix{netip.MustParsePrefix(tc.prefix)})
		if (err == nil) != tc.ok || tc.ok && src != netip.MustParsePrefix(tc.prefix).Addr() {
			t.Errorf("subnet %s -> %s: allowed=%v, want %v", tc.prefix, tc.dst, err == nil, tc.ok)
		}
	}
	// An overlapping broader prefix must not re-admit a directed broadcast.
	if _, err := sourceAddress(netip.MustParseAddr("192.168.77.255"), []netip.Prefix{netip.MustParsePrefix("192.168.20.3/16"), lanFixture}); err == nil {
		t.Fatal("directed broadcast accepted on broader prefix")
	}
}

func serveTLS(t *testing.T, cert tls.Certificate, version uint16, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: version, MaxVersion: version}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// Replace only the TCP hop in tests. The production URL, destination IP SAN,
// normal TLS validation, exact leaf pin and view credentials remain unchanged.
func wireFixture(t *testing.T, g *Gateway, s *httptest.Server) {
	t.Helper()
	g.source = func(dst netip.Addr) (netip.Addr, error) { return sourceAddress(dst, []netip.Prefix{lanFixture}) }
	g.dial = func(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		if src != lanFixture.Addr() || dst != dstFixture {
			return nil, errNetwork
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", s.Listener.Addr().String())
	}
}

func TestTLSAuthenticatesExactLeafBeforeBearer(t *testing.T) {
	trusted := certFixture(t, elliptic.P256(), nil)
	other := certFixture(t, elliptic.P256(), nil)
	for _, tc := range []struct {
		name          string
		peer          tls.Certificate
		version       uint16
		trustBoth, ok bool
	}{
		{"trusted", trusted, tls.VersionTLS13, false, true}, {"differentLeafAndKey", other, tls.VersionTLS13, false, false}, {"differentLeafEvenWhenOtherwiseTrusted", other, tls.VersionTLS13, true, false}, {"tls12", trusted, tls.VersionTLS12, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s := serveTLS(t, tc.peer, tc.version, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || r.Header.Get("Authorization") == "" {
					t.Error("unexpected TLS or bearer")
				}
				calls.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			g := New(tokenFixture(1))
			wireFixture(t, g, s)
			cli := g.peerClient(dstFixture, trusted.Leaf)
			tr := cli.Transport.(*http.Transport)
			if tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify {
				t.Fatal("transport trust defaults changed")
			}
			if tc.trustBoth {
				tr.TLSClientConfig.RootCAs.AddCert(other.Leaf)
			}
			req, err := http.NewRequest(http.MethodGet, "https://"+dstFixture.String()+statePath, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tokenFixture(5))
			resp, err := cli.Do(req)
			if resp != nil {
				resp.Body.Close()
			}
			if (err == nil) != tc.ok || (calls.Load() == 1) != tc.ok {
				t.Fatalf("TLS reached handler=%v; want %v", calls.Load() != 0, tc.ok)
			}
		})
	}
}
