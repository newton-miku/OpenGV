package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func qrTestServer(t *testing.T, username string) (*Server, *Client, func(time.Duration)) {
	t.Helper()
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	advance := moderationClock(db)
	if username != "" {
		if err := db.AddUser(username, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	return db, newTestClient(t, db), advance
}

func qrStart(t *testing.T, c *Client, install string) QRLoginTicket {
	t.Helper()
	ticket, err := c.StartQRLogin(t.Context(), install, "  工作电脑  ")
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

func qrInspect(t *testing.T, c *Client, token string, ticket QRLoginTicket) QRLoginPreview {
	t.Helper()
	preview, err := c.InspectQRLogin(t.Context(), token, ticket.Payload)
	if err != nil || preview.DeviceName != "工作电脑" || !preview.ExpiresAt.Equal(ticket.ExpiresAt) {
		t.Fatalf("inspect: %v", err)
	}
	return preview
}

func qrApproved(t *testing.T, c *Client, token, install string) (QRLoginTicket, string) {
	t.Helper()
	ticket := qrStart(t, c, install)
	code, err := c.ApproveQRLogin(t.Context(), token, qrInspect(t, c, token, ticket))
	if err != nil || !validResetCode(code) {
		t.Fatalf("approve: %v", err)
	}
	return ticket, code
}

func qrExpectPoll(t *testing.T, c *Client, ticket QRLoginTicket, want QRLoginState, wantErr error) {
	t.Helper()
	if state, err := c.PollQRLogin(t.Context(), ticket); state != want || !errors.Is(err, wantErr) {
		t.Fatalf("poll: %q (%v), want %q (%v)", state, err, want, wantErr)
	}
}

func qrNoLogin(t *testing.T, c *Client, ticket QRLoginTicket, code string, want error) {
	t.Helper()
	got, err := c.RedeemQRLogin(t.Context(), ticket, code)
	if !errors.Is(err, want) || got.Token != "" || got.Snapshot.Username != "" {
		t.Fatalf("unexpected redemption: got %v; want %v", err, want)
	}
}

func TestQRLoginOnce(t *testing.T) {
	db, c, advance := qrTestServer(t, "alice")
	ctx := t.Context()
	phone := testLogin(t, c, "alice", NewSecret(), "手机")
	install := NewSecret()
	old := testLogin(t, c, "alice", install, "旧电脑名")
	advance(time.Hour)
	ticket := qrStart(t, c, install)
	if id, ok := qrLoginID(ticket.Payload); !ok || len(id) != 22 || !ticket.ExpiresAt.Equal(db.now().Add(qrLoginTTL)) {
		t.Fatal("invalid public payload or lifetime")
	}
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	qrExpectPoll(t, c, ticket, QRLoginPending, nil)
	if _, err := c.InspectQRLogin(ctx, ticket.access, ticket.Payload); !errors.Is(err, ErrSession) {
		t.Fatalf("desktop ticket accepted as a phone login: %v", err)
	}
	if _, err := c.InspectQRLogin(ctx, old.Token, ticket.Payload); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("same installation can self-approve: %v", err)
	}
	preview := qrInspect(t, c, phone.Token, ticket)
	for _, v := range []any{ticket, preview} {
		b, err := json.Marshal(v)
		printed := fmt.Sprintf("%v %+v %#v %s", v, v, v, b)
		if err != nil || strings.Contains(printed, ticket.access) || strings.Contains(printed, preview.reviewToken) {
			t.Fatal("formatted client data disclosed private capabilities")
		}
	}
	fake := preview
	fake.reviewToken = NewSecret()
	if _, err := c.ApproveQRLogin(ctx, phone.Token, fake); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("wrong review credential: %v", err)
	}
	qrExpectPoll(t, c, ticket, QRLoginPending, nil)
	qrNoLogin(t, c, ticket, "000000", ErrQRLoginGone)
	code, err := c.ApproveQRLogin(ctx, phone.Token, preview)
	if err != nil || !validResetCode(code) {
		t.Fatalf("approve: %v", err)
	}
	if repeated, err := c.ApproveQRLogin(ctx, phone.Token, preview); !errors.Is(err, ErrQRLoginGone) || repeated != "" {
		t.Fatalf("duplicate approval: %v", err)
	}
	if err := c.RejectQRLogin(ctx, phone.Token, preview); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("second decision: %v", err)
	}
	wrong := ticket
	wrong.access = phone.Token
	qrExpectPoll(t, c, wrong, "", ErrQRLoginGone)
	qrNoLogin(t, c, wrong, code, ErrQRLoginGone)
	if err := c.CancelQRLogin(ctx, wrong); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("foreign cancellation: %v", err)
	}
	qrExpectPoll(t, c, ticket, QRLoginApproved, nil)
	if _, err := c.Devices(ctx, old.Token); err != nil {
		t.Fatal("approval prematurely replaced the desktop login")
	}

	type result struct {
		login LoginResult
		err   error
	}
	const n = 6
	results := make(chan result, n)
	start := make(chan struct{})
	for range n {
		go func() {
			<-start
			out, err := c.RedeemQRLogin(ctx, ticket, code)
			results <- result{out, err}
		}()
	}
	close(start)
	var winner LoginResult
	for range n {
		r := <-results
		if r.err == nil && winner.Token == "" {
			winner = r.login
		} else if !errors.Is(r.err, ErrQRLoginGone) || r.login.Token != "" {
			t.Errorf("additional redemption: %v", r.err)
		}
	}
	if !ValidSecret(winner.Token) || winner.Token == phone.Token || winner.Token == old.Token ||
		winner.Snapshot.Username != "alice" || winner.Snapshot.DeviceID != old.Snapshot.DeviceID ||
		!winner.ExpiresAt.Equal(phone.ExpiresAt) || len(winner.Snapshot.Devices) != 2 {
		t.Fatal("missing or incorrect delegated login")
	}
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	if _, err := c.Devices(ctx, old.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("old login survived: %v", err)
	}
	if _, err := c.Devices(ctx, winner.Token); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(db.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{winner.Token, phone.Token, ticket.access, preview.reviewToken, install, preview.id} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("cleartext secret or ephemeral request was persisted")
		}
	}
	d, err := readDirectory(db.path)
	if err != nil || d.Users["alice"].Devices[bindingKey(install)].Name != "工作电脑" {
		t.Fatalf("durable enrollment: %v", err)
	}
	if err := c.RemoveDevice(ctx, phone.Token, winner.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Devices(ctx, winner.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("remote removal: %v", err)
	}
}

func TestQRLoginLifecycle(t *testing.T) {
	db, c, advance := qrTestServer(t, "alice")
	ctx := t.Context()
	phone := testLogin(t, c, "alice", NewSecret(), "手机")
	other := testLogin(t, c, "alice", NewSecret(), "另一手机")
	first := qrStart(t, c, NewSecret())
	preview := qrInspect(t, c, phone.Token, first)
	// A closed review cannot be reopened, even on the same phone. There is
	// no separate "viewed" poll state: the desktop must offer a fresh QR.
	if _, err := c.InspectQRLogin(ctx, phone.Token, first.Payload); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("reopened a single-use phone review: %v", err)
	}
	qrExpectPoll(t, c, first, QRLoginPending, nil)
	if _, err := c.ApproveQRLogin(ctx, other.Token, preview); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("different login shared a review: %v", err)
	}
	if _, err := c.InspectQRLogin(ctx, other.Token, first.Payload); !errors.Is(err, ErrQRLoginGone) {
		t.Fatalf("second inspection: %v", err)
	}
	if err := c.RejectQRLogin(ctx, phone.Token, preview); err != nil {
		t.Fatal(err)
	}
	qrExpectPoll(t, c, first, QRLoginRejected, nil)
	qrExpectPoll(t, c, first, "", ErrQRLoginGone)
	qrNoLogin(t, c, first, "000000", ErrQRLoginGone)

	cancelled, code := qrApproved(t, c, phone.Token, NewSecret())
	if err := c.CancelQRLogin(ctx, cancelled); err != nil {
		t.Fatal(err)
	}
	qrNoLogin(t, c, cancelled, code, ErrQRLoginGone)
	expired, code := qrApproved(t, c, phone.Token, NewSecret())
	advance(qrLoginTTL)
	qrNoLogin(t, c, expired, code, ErrQRLoginGone)

	limited, code := qrApproved(t, c, phone.Token, NewSecret())
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	for range qrLoginMaxTries - 1 {
		qrNoLogin(t, c, limited, wrong, ErrQRLoginCode)
	}
	qrNoLogin(t, c, limited, wrong, ErrQRLoginGone)
	qrNoLogin(t, c, limited, code, ErrQRLoginGone)
	if len(db.data.Users["alice"].Devices) != 2 {
		t.Fatal("a terminal request changed the directory")
	}
}

func TestQRLoginRevocation(t *testing.T) {
	const account = "qr-login-test@163.com"
	db, c, advance := qrTestServer(t, account)
	ctx := t.Context()
	phoneInstall := NewSecret()
	login := func() LoginResult { return testLogin(t, c, account, phoneInstall, "手机") }
	phone := login()
	ticket, code := qrApproved(t, c, phone.Token, NewSecret())
	phone = login()
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	ticket, code = qrApproved(t, c, phone.Token, NewSecret())
	if err := c.Logout(ctx, phone.Token); err != nil {
		t.Fatal(err)
	}
	qrExpectPoll(t, c, ticket, "", ErrQRLoginGone)
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)

	phone = login()
	other := testLogin(t, c, account, NewSecret(), "另一手机")
	ticket, code = qrApproved(t, c, phone.Token, NewSecret())
	if err := c.RemoveDevice(ctx, other.Token, phone.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	advance(tokenLifetime - time.Second)
	ticket, code = qrApproved(t, c, other.Token, NewSecret())
	advance(time.Second)
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)

	mail := &captureMailer{sent: make(chan string, 1)}
	db.ConfigurePasswordReset(mail)
	phone = login()
	ticket, code = qrApproved(t, c, phone.Token, NewSecret())
	if err := c.ForgotPassword(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := c.ResetPassword(ctx, account, mail.code(t, account), "new-password-456"); err != nil {
		t.Fatal(err)
	}
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
}

func TestQRLoginDeviceCapacityAndFailedSave(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	db, devices := fullAccountDirectory(t, now)
	db.now = func() time.Time { return now }
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	for _, d := range devices[1:] {
		hash := sha256.Sum256([]byte(NewSecret()))
		db.byDevice[d.reg] = hash
		db.sessions[hash] = activeSession{device: d.reg, expires: now.Add(tokenLifetime)}
	}
	c := newTestClient(t, db)
	ctx := t.Context()
	phone := testLogin(t, c, "alice", devices[0].secret, "手机")
	ticket, code := qrApproved(t, c, phone.Token, NewSecret())
	qrNoLogin(t, c, ticket, code, ErrDeviceLimit)
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	db.mu.Lock()
	db.dropDeviceLoginLocked(devices[1].reg)
	path := db.path
	db.path = filepath.Join(path, "cannot-write-here")
	db.mu.Unlock()
	install := NewSecret()
	ticket, code = qrApproved(t, c, phone.Token, install)
	qrNoLogin(t, c, ticket, code, ErrService)
	db.mu.Lock()
	db.path = path
	_, kept := db.data.Users["alice"].Devices[devices[1].reg.installation]
	db.mu.Unlock()
	if !kept {
		t.Fatal("enrollment was evicted on write failure")
	}
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	ticket, code = qrApproved(t, c, phone.Token, install)
	res, err := c.RedeemQRLogin(ctx, ticket, code)
	if err != nil || len(res.Snapshot.Devices) != MaxDevices || res.Snapshot.DeviceID == devices[1].stored.ID {
		t.Fatalf("reclaim failed: %v", err)
	}
}

func TestQRLoginPolicy(t *testing.T) {
	db, c, advance := qrTestServer(t, "alice")
	ctx := t.Context()
	phone := testLogin(t, c, "alice", NewSecret(), "手机")
	install := NewSecret()
	desk := testLogin(t, c, "alice", install, "桌面")
	db.TrustRiskLoopbackProxy(true)
	transport := c.http.Transport
	c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
		ip := "192.0.2.1"
		if r.Header.Get("Authorization") == "Bearer "+phone.Token {
			ip = "192.0.2.2"
		}
		r.Header.Set("X-Real-IP", ip)
		return transport.RoundTrip(r)
	})
	for _, rule := range []riskInput{
		{Kind: "device", Value: phone.Snapshot.DeviceID},
		{Kind: "device", Value: desk.Snapshot.DeviceID},
		{Kind: "account", Value: "alice"},
		{Kind: "ip", Value: "192.0.2.1"},
		{Kind: "ip", Value: "192.0.2.2"},
	} {
		advance(10 * time.Second)
		ticket, code := qrApproved(t, c, phone.Token, install)
		row, ok := normalizeRiskRule(rule, db.now())
		if !ok {
			t.Fatal("invalid test rule")
		}
		db.mu.Lock()
		db.risk.rules = []riskRule{row}
		db.applyRiskPolicyLocked(db.now(), row)
		db.mu.Unlock()
		qrNoLogin(t, c, ticket, code, ErrPolicyBlocked)
		db.mu.Lock()
		db.risk.rules = nil
		db.mu.Unlock()
		qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
	}
	ticket, code := qrApproved(t, c, phone.Token, install)
	if err := c.RemoveDevice(ctx, phone.Token, desk.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	qrNoLogin(t, c, ticket, code, ErrQRLoginGone)
}
