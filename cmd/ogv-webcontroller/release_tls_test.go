package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// A physical second device is deliberately not part of this test. Only the
// release binary's web entry is exercised; no native host is contacted.
func TestReleaseTLSOnOwnInterface(t *testing.T) {
	bin := os.Getenv("OGV_WEB_TLS_TEST_BINARY")
	if bin == "" {
		t.Skip("set OGV_WEB_TLS_TEST_BINARY to opt in")
	}
	bin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	nics, err := privateInterfaces()
	if err != nil || len(nics) == 0 {
		t.Fatal("a local private IPv4 interface is required")
	}
	ip := nics[0].Addr().String()
	probe, err := net.Listen("tcp4", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	origin, target := "https://"+addr, net.JoinHostPort(ip, "47000")
	start, end := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: start, NotAfter: end, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	anchor, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: start, NotAfter: end, IPAddresses: []net.IP{net.ParseIP(ip)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, anchor, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "tls.pem"), filepath.Join(dir, "key.pem")
	if err = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-listen", addr, "-host", target, "-origin", origin, "-tls-cert", certPath, "-tls-key", keyPath, "-no-open")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	scan := bufio.NewScanner(stdout)
	if !scan.Scan() {
		t.Fatal("no startup URL")
	}
	token, ok := strings.CutPrefix(scan.Text(), "OPEN_URL="+origin+"/#token=")
	raw, parseErr := base64.RawURLEncoding.DecodeString(token)
	if !ok || parseErr != nil || len(raw) != 32 {
		t.Fatal("invalid startup credential format")
	}
	trust := x509.NewCertPool()
	trust.AddCert(anchor)
	tlsConfig := &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS13}
	tr := &http.Transport{TLSClientConfig: tlsConfig}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	for _, auth := range []bool{false, true} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/config", nil)
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal("HTTPS request failed", err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
		_ = res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.TLS == nil || res.TLS.Version != tls.VersionTLS13 || len(res.TLS.VerifiedChains) == 0 {
			t.Fatal("expected a verified TLS 1.3 chain")
		}
		if !auth {
			if res.StatusCode != http.StatusForbidden {
				t.Fatalf("unexpected unauthenticated status %d", res.StatusCode)
			}
			continue
		}
		var cfg struct {
			Host string `json:"host"`
		}
		if res.StatusCode != 200 || json.Unmarshal(body, &cfg) != nil || cfg.Host != target {
			t.Fatal("unexpected fixed host response")
		}
	}
	wconf, err := websocket.NewConfig("wss://"+addr+"/session", origin)
	if err != nil {
		t.Fatal(err)
	}
	wconf.TlsConfig = tlsConfig.Clone()
	wconf.Dialer = &net.Dialer{Timeout: 3 * time.Second}
	ws, err := websocket.DialConfig(wconf)
	if err != nil {
		t.Fatal("WSS upgrade failed", err)
	}
	_ = ws.Close()
	t.Log("verified TLS1.3 private-interface HTTPS: config 403 then 200, fixed host matches, WSS upgraded; native connections: 0")
}
