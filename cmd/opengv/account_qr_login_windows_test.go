package main

import (
	"context"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// The probe substitutes for the camera only. Match the rendered module centers
// (including quiet zone) to the public payload, not to a URL or a whole ticket.
type qrCamera struct {
	*account.Client
	scan chan account.QRLoginTicket
}

func (p *qrCamera) StartQRLoginWithDeadline(ctx context.Context, install, name string) (account.QRLoginTicket, time.Time, error) {
	ticket, deadline, err := p.Client.StartQRLoginWithDeadline(ctx, install, name)
	if err == nil {
		p.scan <- ticket
	}
	return ticket, deadline, err
}

func (p *qrCamera) read(t *testing.T, w *controllerWindow) account.QRLoginTicket {
	t.Helper()
	select {
	case ticket := <-p.scan:
		if w.HasText(ticket.Payload) || w.HasText("6 位确认码") {
			t.Fatal("QR payload displayed as text or confirmation available before approval")
		}
		qr, err := qrcode.New(ticket.Payload, qrcode.Medium)
		if err != nil {
			t.Fatal("fixture QR failed")
		}
		modules := qr.Bitmap()
		rect, ok := w.Find("登录二维码")
		if !ok || rect.W != rect.H || rect.W < 4*float32(len(modules)) {
			t.Fatal("missing or undersized QR image")
		}
		im := w.Image()
		step := rect.W / float32(len(modules))
		for y, row := range modules {
			for x, dark := range row {
				sample := im.RGBAAt(int(rect.X+(float32(x)+.5)*step), int(rect.Y+(float32(y)+.5)*step))
				if (sample.R < 128) != dark || sample.A != 255 {
					t.Fatal("visible QR does not encode just the public payload")
				}
			}
		}
		return ticket
	default:
		t.Fatal("no scan for visible image")
		return account.QRLoginTicket{}
	}
}

// No host identity/profile, capture, external service, system clipboard or
// receiver. The client, QR broker, phone API and temporary Windows vault are real.
func TestAccountQRLoginLoopback(t *testing.T) {
	isolateGuestDisplayConfig(t)
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	const user = "fixtureqr"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(db)
	defer server.Close()
	newClient := func() *account.Client {
		api, err := account.NewClient(server.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	ctx, cancel := context.WithCancel(t.Context())
	phone := newClient()
	login, err := phone.Login(ctx, account.LoginRequest{Username: user, Password: password, Installation: account.NewSecret(), DeviceName: "手机"})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	probe := &qrCamera{newClient(), make(chan account.QRLoginTicket, 8)}
	a := &desktopui.App{Nav: desktopui.NavAccount}
	queue := make(fixtureUIQueue, 32)
	c := &accountController{ctx: ctx, page: &a.Account, api: probe, installation: loadAccountInstallation,
		deviceName: "扫码电脑", update: queue.post, vault: openAccountVault(server.URL)}
	defer func() { cancel(); c.pausePoll(); c.authWorkers.Wait() }()
	c.bind()
	w := newControllerWindow(t, a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(text string) {
		t.Helper()
		queue.until(t, func() bool { w.publish(); return w.HasText(text) })
	}
	start := func(label string) account.QRLoginTicket {
		t.Helper()
		click(label)
		wait("登录二维码")
		return probe.read(t, w)
	}
	inspect := func(ticket account.QRLoginTicket) account.QRLoginPreview {
		t.Helper()
		preview, err := phone.InspectQRLogin(ctx, login.Token, ticket.Payload)
		if err != nil || preview.DeviceName != c.deviceName {
			t.Fatalf("unexpected phone inspection: %v", err)
		}
		return preview
	}
	approve := func(ticket account.QRLoginTicket) string {
		t.Helper()
		code, err := phone.ApproveQRLogin(ctx, login.Token, inspect(ticket))
		if err != nil {
			t.Fatal(err)
		}
		wait("6 位确认码")
		if c.token != "" || c.page.Username != "" || w.HasText(code) || w.HasText("登录二维码") {
			t.Fatal("approval granted local authority or disclosed a secret")
		}
		if _, err := c.vault.Load(); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("approval changed remembered login")
		}
		return code
	}

	ticket := start("扫码登录")
	click("无法扫码？显示识别码")
	if !w.HasText(ticket.Payload) {
		t.Fatal("manual identifier differs from the scannable payload")
	}
	if err := phone.RejectQRLogin(ctx, login.Token, inspect(ticket)); err != nil {
		t.Fatal(err)
	}
	wait("手机已拒绝")
	if c.token != "" || w.HasText("6 位确认码") || w.HasText("登录二维码") || w.HasText(ticket.Payload) {
		t.Fatal("rejected request remained usable")
	}
	ticket = start("刷新二维码")
	code := approve(ticket)
	click("密码登录")
	c.authWorkers.Wait()
	if _, err := probe.RedeemQRLogin(ctx, ticket, code); !errors.Is(err, account.ErrQRLoginGone) {
		t.Fatal("switching to password did not cancel an approved ticket at the broker")
	}

	code = approve(start("扫码登录"))
	wrong := "000000"
	if wrong == code {
		wrong = "000001"
	}
	click("6 位确认码")
	w.Type(wrong)
	click("确认登录")
	wait(account.ErrQRLoginCode.Error())
	if c.token != "" || w.HasText(wrong) {
		t.Fatal("wrong code authenticated or leaked")
	}
	click("6 位确认码")
	w.Type(code)
	w.Key(0, ui.KeyEnter)
	wait("已登录")
	record, err := c.vault.Load()
	if err != nil || !account.ValidSecret(c.token) || record.Token != c.token || record.Username != user ||
		record.DeviceID != a.CurrentDeviceID() || c.deviceID == login.Snapshot.DeviceID || c.pollCancel == nil ||
		c.page.Busy || c.page.QRLogin != nil || !record.ExpiresAt.Equal(login.ExpiresAt) || len(c.page.Devices) != 2 {
		t.Fatalf("login did not use normal saved session and directory: %v", err)
	}
	if _, err := probe.Devices(ctx, record.Token); err != nil {
		t.Fatal("remembered credential was not a live account session")
	}
}

func TestAccountQRLoginOldServer(t *testing.T) {
	isolateGuestDisplayConfig(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	api, err := account.NewClient(server.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	a := &desktopui.App{Nav: desktopui.NavAccount}
	queue := make(fixtureUIQueue, 4)
	c := &accountController{ctx: t.Context(), page: &a.Account, api: api, installation: loadAccountInstallation, deviceName: "本机", update: queue.post}
	c.bind()
	w := newControllerWindow(t, a.View, 920, 680)
	if err := w.Click("扫码登录"); err != nil {
		t.Fatal(err)
	}
	queue.until(t, func() bool { w.publish(); return w.HasText(account.ErrQRLoginUnavailable.Error()) })
	if err := w.Click("密码登录"); err != nil || !w.HasText("账户密码") || !w.HasText("注册新账户") || c.page.Busy || c.page.QRLogin != nil {
		t.Fatal("old broker blocked password login")
	}
	c.authWorkers.Wait()
}

// Hold just the response so the tests can retire an attempt on either side
// of the UI handoff without sleeping or touching the user's account store.
type qrSubmissionAPI struct {
	accountAPI
	qrLoginAPI
	entered              chan context.Context
	release              chan struct{}
	result               account.LoginResult
	redeemErr, logoutErr error
	calls                int
	logouts              []string
}

func (a *qrSubmissionAPI) RedeemQRLogin(ctx context.Context, _ account.QRLoginTicket, code string) (account.LoginResult, error) {
	a.calls++
	if a.calls != 1 || code != "012345" {
		return account.LoginResult{}, account.ErrQRLoginGone
	}
	a.entered <- ctx
	select {
	case <-ctx.Done():
		return account.LoginResult{}, ctx.Err()
	case <-a.release:
		return a.result, a.redeemErr
	}
}

func (a *qrSubmissionAPI) Logout(ctx context.Context, token string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.logouts = append(a.logouts, token)
	return a.logoutErr
}

func TestAccountQRLoginSubmission(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		expire, replace, queued bool
		redeemErr, logoutErr    error
		want                    string
	}{
		{name: "reopened before response", replace: true},
		{name: "reopened before queued claim", replace: true, queued: true},
		{name: "reopened before wrong code reply", replace: true, redeemErr: account.ErrQRLoginCode},
		{name: "expired during submission", expire: true, want: qrExpired},
		{name: "expired before queued claim", expire: true, queued: true, want: qrExpired},
		{name: "expired and cleanup failed", expire: true, logoutErr: account.ErrService, want: qrUnknown},
		{name: "expired before wrong code reply", expire: true, redeemErr: account.ErrQRLoginCode, want: qrExpired},
		{name: "unknown", redeemErr: account.ErrService, want: qrUnknown},
		{name: "response timeout", redeemErr: context.DeadlineExceeded, want: qrUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &qrSubmissionAPI{entered: make(chan context.Context, 1), release: make(chan struct{}),
				redeemErr: tc.redeemErr, logoutErr: tc.logoutErr}
			if tc.redeemErr == nil {
				api.result = account.LoginResult{Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Hour)}
			}
			a := &desktopui.App{Nav: desktopui.NavAccount}
			updates := make(fixtureUIQueue, 8)
			c := &accountController{ctx: t.Context(), page: &a.Account, api: api, update: updates.post}
			c.bind()
			attempt, cancel := context.WithCancel(c.ctx)
			defer cancel()
			view := c.page.BeginQRLogin(cancel)
			r := &qrLoginRun{c: c, api: api, ctx: attempt, view: view}
			// Server time is an hour behind. The local deadline governs the
			// editor, the request and any queued claim, not the wire expiry.
			expires := time.Now().Add(time.Minute)
			ticket := account.QRLoginTicket{ExpiresAt: expires.Add(-time.Hour)}
			ctx, expire := context.WithDeadline(attempt, expires)
			defer expire()
			view.Show(image.NewGray(image.Rect(0, 0, 148, 148)), "本机", "", expires)
			w := newControllerWindow(t, a.View, 920, 680)
			done := make(chan bool, 1)
			go func() { done <- r.confirm(ctx, ticket) }()
			updates.until(t, func() bool { w.publish(); return w.HasText("6 位确认码") })
			if err := w.Click("6 位确认码"); err != nil {
				t.Fatal(err)
			}
			w.Type("012345")
			w.Key(0, ui.KeyEnter)
			var request context.Context
			select {
			case request = <-api.entered:
			case <-time.After(2 * time.Second):
				t.Fatal("valid local deadline did not allow submission")
			}
			if d, ok := request.Deadline(); !ok || !d.Before(expires) {
				t.Fatal("redemption did not have its own short timeout")
			}
			var queued func()
			if tc.queued {
				close(api.release)
				select {
				case queued = <-updates:
				case <-time.After(2 * time.Second):
					t.Fatal("claim was not queued")
				}
			}
			if tc.expire {
				expire() // retire only the ticket, leaving the page mounted
			}
			if tc.replace {
				c.page.CancelQRLogin()
				if next := c.page.BeginQRLogin(func() {}); next == nil || next == view {
					t.Fatal("could not open a new attempt")
				}
			}
			current := c.page.QRLogin
			if queued != nil {
				queued()
			} else {
				if request.Err() != nil {
					t.Fatal("retiring the ticket discarded an in-flight response")
				}
				close(api.release)
			}
			select {
			case consumed := <-done:
				if consumed != (tc.redeemErr == nil) {
					t.Fatal("wrong ticket consumption state")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("redemption did not finish")
			}
			for len(updates) > 0 {
				(<-updates)()
			}
			w.publish()
			if api.calls != 1 || c.token != "" || c.page.Busy || c.page.QRLogin != current || w.HasText("6 位确认码") {
				t.Fatal("stale sign-in, duplicate request or unexpected retry prompt")
			}
			if tc.redeemErr == nil {
				if len(api.logouts) != 1 || api.logouts[0] != api.result.Token {
					t.Fatal("did not sign out exactly the unclaimed session")
				}
			} else if len(api.logouts) != 0 {
				t.Fatal("signed out a session without receiving one")
			}
			if tc.replace && !w.HasText("正在获取二维码") || tc.want != "" && !w.HasText(tc.want) {
				t.Fatal("wrong terminal message or old completion overwrote the new attempt")
			}
			if tc.want == qrUnknown && (!w.HasText("手机端刷新设备列表") || !w.HasText("已登录同一账号的手机或另一台电脑") || !w.HasText("让设备退出登录") || w.HasText("移除本机")) {
				t.Fatal("unconfirmed result did not give actionable device-list guidance")
			}
		})
	}
}
