package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"opengv/internal/invitesignal"
)

func TestCLIRefusesUnsafeOrInvalidConfiguration(t *testing.T) {
	t.Setenv("OGV_TURN_SECRET", "")
	if err := os.Unsetenv("OGV_TURN_SECRET"); err != nil {
		t.Fatal("cannot isolate fixture environment")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i, args := range [][]string{
		{}, {"-listen", "0.0.0.0:0", "-viewer-origin", "https://v.invalid"}, {"-listen", "localhost:8123", "-viewer-origin", "https://v.invalid"}, {"-listen", "[::]:0", "-viewer-origin", "https://v.invalid"}, {"-tls-cert", "fixture.pem"}, {"-tls-key", "fixture.key"}, {"-viewer-origin", "http://site.invalid"}, {"-viewer-origin", "https://v.invalid", "-signal-host", "host.invalid/path"}, {"-viewer-origin", "https://v.invalid", "-invite-ttl", "301s"}, {"-viewer-origin", "https://v.invalid", "-turn-url", "turn:127.0.0.1:3478"}, {"-turn-secret", "synthetic-test-marker"}, {"-host-key", "synthetic-test-marker"}, {"-max-rooms", "synthetic-test-marker"},
	} {
		var out, help bytes.Buffer
		e := run(ctx, args, &out, &help)
		if e == nil || out.Len() != 0 || help.Len() != 0 || strings.Contains(e.Error(), "synthetic-test-marker") {
			t.Errorf("did not fail quietly #%d", i)
		}
	}
	var help bytes.Buffer
	if e := run(ctx, []string{"-help"}, io.Discard, &help); e != nil || !strings.Contains(help.String(), "-turn-secret-file") || !strings.Contains(help.String(), "no v1 refresh") {
		t.Fatal("operator help incomplete")
	}
}

func writeFixture(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal("cannot write synthetic fixture")
	}
	return path
}
func TestSecretSourcesAndGenericErrors(t *testing.T) {
	dir := t.TempDir()
	mark := strings.Repeat("X", 32)
	f := writeFixture(t, dir, "test-fixture.txt", []byte(mark+"\r\n"))
	b, e := readSecret(f, 32)
	if e != nil || string(b) != mark {
		t.Fatal("CRLF secret parsing")
	}
	bad := writeFixture(t, dir, "oversized.txt", []byte(mark+"EXTRA"))
	if _, e = readSecret(bad, 32); e == nil {
		t.Fatal("oversized file")
	}
	if _, e = readSecret(filepath.Join(dir, mark), 32); e == nil || strings.Contains(e.Error(), mark) {
		t.Fatal("unsafe file diagnostic")
	}
	t.Setenv("OGV_TURN_SECRET", mark)
	if e = run(context.Background(), []string{"-viewer-origin", "https://v.invalid", "-turn-secret-file", f}, io.Discard, io.Discard); e == nil || !strings.Contains(e.Error(), "only one") {
		t.Fatal("ambiguous secret source accepted")
	}
}

// Relaunch only this test binary (never a shell or arbitrary command). Stdin
// EOF is the parent's shutdown signal; all endpoints use the child's loopback.
func TestBrokerChildFixture(t *testing.T) {
	if os.Getenv("OGV_SIGNAL_CHILD_FIXTURE") != "1" {
		return
	}
	sep := 0
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep == 0 {
		os.Exit(2)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { io.Copy(io.Discard, os.Stdin); cancel() }()
	e := run(ctx, os.Args[sep+1:], os.Stdout, os.Stderr)
	cancel()
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(2)
	}
	os.Exit(0)
}

func ephemeralCert(t *testing.T, dir string) (certFile, keyFile string, roots *x509.CertPool) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	pk, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	roots = x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("synthetic CA")
	}
	return writeFixture(t, dir, "certificate.pem", certPEM), writeFixture(t, dir, "private.pem", keyPEM), roots
}

func TestChildProcessStartupSecretsAndTLS(t *testing.T) {
	for _, kind := range []string{"default-loopback", "tls-turn-env", "tls-turn-file"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			dir := t.TempDir()
			args := []string{"-test.run=^TestBrokerChildFixture$", "--", "-viewer-origin", "http://127.0.0.1:43210"}
			var roots *x509.CertPool
			var hostKey, secret string
			env := make([]string, 0)
			for _, s := range os.Environ() {
				k, _, _ := strings.Cut(s, "=")
				if !strings.EqualFold(k, "OGV_TURN_SECRET") && !strings.EqualFold(k, "OGV_SIGNAL_CHILD_FIXTURE") {
					env = append(env, s)
				}
			}
			env = append(env, "OGV_SIGNAL_CHILD_FIXTURE=1")
			if kind != "default-loopback" {
				certFile, keyFile, r := ephemeralCert(t, dir)
				roots = r
				hostBytes, turnBytes := make([]byte, 32), make([]byte, 32)
				rand.Read(hostBytes)
				rand.Read(turnBytes)
				hostKey = base64.RawURLEncoding.EncodeToString(hostBytes)
				secret = base64.RawURLEncoding.EncodeToString(turnBytes)
				keyPath := writeFixture(t, dir, "native.key", []byte(hostKey+"\n"))
				args = append(args, "-tls-cert", certFile, "-tls-key", keyFile, "-host-key-file", keyPath, "-turn-url", "turn:127.0.0.1:3478")
				if kind == "tls-turn-env" {
					env = append(env, "OGV_TURN_SECRET="+secret)
				} else {
					args = append(args, "-turn-secret-file", writeFixture(t, dir, "turn.key", []byte(secret+"\r\n")))
				}
			}
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = env
			out, e := cmd.StdoutPipe()
			if e != nil {
				t.Fatal(e)
			}
			in, e := cmd.StdinPipe()
			if e != nil {
				t.Fatal(e)
			}
			var diag bytes.Buffer
			cmd.Stderr = &diag
			if e = cmd.Start(); e != nil {
				t.Fatal("cannot start fixture binary")
			}
			waited := false
			defer func() {
				in.Close()
				if !waited {
					cmd.Wait()
				}
			}()
			br := bufio.NewReader(out)
			line, e := br.ReadString('\n')
			if e != nil || !strings.HasPrefix(line, "SIGNAL_LISTEN=127.0.0.1:") {
				t.Fatal("missing exact loopback startup line")
			}
			address := strings.TrimSuffix(strings.TrimPrefix(line, "SIGNAL_LISTEN="), "\n")
			addr, e := netip.ParseAddrPort(address)
			if e != nil || addr.Port() == 0 {
				t.Fatal("no OS assigned port")
			}
			scheme := "ws://"
			if roots != nil {
				scheme = "wss://"
			}
			wc, e := websocket.NewConfig(scheme+address+"/v1/host", invitesignal.NativeOrigin)
			if e != nil {
				t.Fatal(e)
			}
			if roots != nil {
				wc.TlsConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
				wc.Header.Set("Authorization", "Bearer "+hostKey)
			}
			ws, e := wc.DialContext(ctx)
			if e != nil {
				t.Fatal("cannot connect to own child")
			}
			defer ws.Close()
			ws.SetDeadline(time.Now().Add(3 * time.Second))
			if e = websocket.JSON.Send(ws, map[string]string{"type": "create"}); e != nil {
				t.Fatal("create fixture")
			}
			var created map[string]any
			if e = websocket.JSON.Receive(ws, &created); e != nil || created["type"] != "created" || created["ttl"] != float64(300) {
				t.Fatal("no invitation from child")
			}
			in.Close()
			var end map[string]any
			if e = websocket.JSON.Receive(ws, &end); e != nil || end["type"] != "end" || end["reason"] != "closed" {
				t.Fatal("missing cancellation notification")
			}
			tail, e := io.ReadAll(br)
			if e != nil {
				t.Fatal("stdout read")
			}
			e = cmd.Wait()
			waited = true
			if e != nil || len(tail) != 0 || diag.Len() != 0 {
				t.Fatal("child failed or printed extra diagnostics; payloads suppressed")
			}
		})
	}
}
