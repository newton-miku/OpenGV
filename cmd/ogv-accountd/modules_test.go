package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/turn/v5"

	"opengv/internal/account"
	"opengv/internal/invitesignal"
	"opengv/internal/turnrelay"
)

func TestAccountServiceLoginOptions(t *testing.T) {
	t.Setenv(turnBandwidthEnv, "")
	os.Unsetenv(turnBandwidthEnv)
	base := []string{"serve", "--listen=127.0.0.1:0", "--dev-http", "--data-dir=" + t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, append(base, "--smtp-host=smtp.example.com"), nil, io.Discard); err == nil || !strings.Contains(err.Error(), "--mail-from") {
		t.Fatal("SMTP must require a deployment-specific sender", err)
	}
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("qr=%t", enabled), func(t *testing.T) {
			args := base
			if enabled {
				// Configuring a mailer does not contact the example service.
				args = append(args, "--enable-qr-login", "--smtp-host=smtp.example.com", "--mail-from=noreply@example.com")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ready, done := make(readyWriter, 1), make(chan error, 1)
			go func() { done <- run(ctx, args, nil, ready) }()
			select {
			case err := <-done:
				t.Fatal("unexpected early exit", err)
			case <-ctx.Done():
				t.Fatal("no ready signal")
			case line := <-ready:
				_, address, ok := strings.Cut(line, "listening on ")
				if !ok || !strings.HasPrefix(address, "http://127.0.0.1:") {
					t.Fatal("missing loopback listener")
				}
				client, err := account.NewClient(strings.Fields(address)[0], true)
				if err != nil {
					t.Fatal(err)
				}
				ticket, err := client.StartQRLogin(ctx, account.NewSecret(), "Fixture")
				if enabled {
					if err != nil || client.CancelQRLogin(ctx, ticket) != nil {
						t.Fatal("cannot create and cancel a local QR login", err)
					}
				} else if !errors.Is(err, account.ErrQRLoginUnavailable) {
					t.Fatal("QR sign-in must be opt-in", err)
				}
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown timeout")
			}
		})
	}
}

func TestEmbeddedPreflight(t *testing.T) {
	t.Setenv(turnBandwidthEnv, "")
	os.Unsetenv(turnBandwidthEnv)
	base := []string{"serve", "--check-relay-bandwidth", "--turn-listen=127.0.0.1:3478", "--turn-public-ip=127.0.0.1"}
	for _, tc := range []struct{ arg, want string }{{"", "1500000 B/s"}, {"--max-bps=125001", "125001 B/s"}, {"--max-bps=0", ""}, {"--turn-total-bps=0", ""}, {"--turn-public-ip=10.0.0.1", ""}, {"--invite-host=localhost", ""}} {
		args := base
		if tc.arg != "" {
			args = append(args, tc.arg)
		}
		var out bytes.Buffer
		err := run(t.Context(), args, nil, &out)
		if (err == nil) != (tc.want != "") || !strings.Contains(out.String(), tc.want) {
			t.Fatal(tc.arg, err, out.String())
		}
	}
}

func TestCombinedServer(t *testing.T) {
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	const password = "local-fixture-password"
	key := []byte(strings.Repeat("s", 32))
	if err = db.ConfigureAdmin("admin", password, key); err != nil {
		t.Fatal(err)
	}
	if err = db.AddUser("tester", password); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := modules{relay: turnrelay.Defaults(), invite: invitesignal.Defaults()}
	m.relay.PublicIP = "127.0.0.1"
	m.relay.Listen = l.LocalAddr().String()
	l.Close()
	m.relay.MinPort, m.relay.MaxPort = 36000, 36999
	if l.LocalAddr().(*net.UDPAddr).Port/1000 == 36 {
		m.relay.MinPort, m.relay.MaxPort = 37000, 37999
	}
	m.invite.SignalHost = "localhost:8443"
	m.invite.ViewerOrigin = "https://localhost"
	bad := m
	bad.invite.TURNURLs = []string{"turn:" + m.relay.Listen}
	if _, stop, e := bad.start(db, key); e == nil {
		stop()
		t.Fatal("invite TURN without host key")
	}
	h, closeAll, err := m.start(db, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	call := func(method, path string, admin bool, body string, status int) []byte {
		t.Helper()
		r, e := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		if admin {
			r.SetBasicAuth("admin", password)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		res, e := srv.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != status {
			t.Fatalf("%s: HTTP %d, %v", path, res.StatusCode, e)
		}
		if path == "/v1/admin/system" && res.Header.Get("X-OpenGV-Relay-Stats") != "1" {
			t.Fatal("missing relay capability")
		}
		return b
	}
	call("GET", "/v1/admin/system", true, "", 200)
	call("GET", "/v1/admin/relay", false, "", 401)
	call("GET", "/v1/host", false, "", 403)
	call("GET", "/v1/viewer?extra=1", false, "", 404)
	if db.TURNEnabled() {
		t.Fatal("unexpected publication")
	}
	call("PUT", "/v1/admin/config", true, `{"revision":0,"ice":{"turn":"`+m.relay.Listen+`","turnEnabled":true,"credentialTTLSeconds":300}}`, 200)
	if !db.TURNEnabled() {
		t.Fatal("not enabled")
	}
	client, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Login(t.Context(), account.LoginRequest{Username: "tester", Password: password, Installation: account.NewSecret(), DeviceName: "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	cred, err := client.ICECredentials(t.Context(), result.Token)
	if err != nil {
		t.Fatal(err)
	}
	try := func(pw string, want bool) {
		t.Helper()
		udp, e := net.ListenPacket("udp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { udp.Close() })
		tc, e := turn.NewClient(&turn.ClientConfig{TURNServerAddr: cred.TURN, Username: cred.Username, Password: pw, Conn: udp})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(tc.Close)
		if e = tc.Listen(); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		a, e := tc.AllocateWithContext(ctx)
		if e == nil {
			t.Cleanup(func() { a.Close() })
		}
		if (e == nil) != want {
			t.Fatal("TURN allocation", e)
		}
	}
	try("incorrect", false)
	try(cred.Credential, true)
	var stats turnrelay.Stats
	b := call("GET", "/v1/admin/relay", true, "", 200)
	if json.Unmarshal(b, &stats) != nil || !stats.Accepting || stats.Active != 1 || bytes.Contains(b, []byte("tester")) {
		t.Fatal("relay statistics")
	}
	call("PUT", "/v1/admin/config", true, `{"revision":1,"ice":{"turnEnabled":false,"credentialTTLSeconds":300}}`, 200)
	try(cred.Credential, false)
}

// Use the real CLI and cancellation path, not just the handler factory.
func TestEmbeddedCLIShutdown(t *testing.T) {
	t.Setenv(turnBandwidthEnv, "--max-bps=1500000")
	dir := t.TempDir()
	file := func(name, value string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	udp, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := udp.LocalAddr().String()
	port := udp.LocalAddr().(*net.UDPAddr).Port
	udp.Close()
	low := 30000
	if port/1000 == 30 {
		low = 31000
	}
	args := []string{"serve", "--listen=127.0.0.1:0", "--dev-http", "--data-dir=" + dir, "--admin-user=admin", "--admin-password-file=" + file("admin", strings.Repeat("p", 18)), "--turn-secret-file=" + file("key", strings.Repeat("k", 40)), "--turn-listen=" + addr, "--turn-public-ip=127.0.0.1", fmt.Sprintf("--turn-min-port=%d", low), fmt.Sprintf("--turn-max-port=%d", low+999), "--invite-host=localhost", "--invite-origin=https://localhost"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(readyWriter, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, args, nil, ready) }()
	select {
	case err := <-done:
		t.Fatal("startup", err)
	case line := <-ready:
		if !strings.Contains(line, "listening on http://127.0.0.1:") {
			t.Fatal("not ready")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("timeout")
	}
	if conflict, err := net.ListenPacket("udp4", addr); err == nil {
		conflict.Close()
		t.Fatal("no TURN socket")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("shutdown timeout")
	}
	again, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

type readyWriter chan string

func (w readyWriter) Write(p []byte) (int, error) {
	select {
	case w <- string(p):
	default:
	}
	return len(p), nil
}
