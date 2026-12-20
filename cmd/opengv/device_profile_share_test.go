package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// The fixture never calls deviceprofilecollector.Collect or inspects the host.
func sampleDeviceProfile() account.DeviceProfile {
	return account.DeviceProfile{Type: "vm", OS: "fixture", OSVersion: "1.2.3", Motherboard: "Fixture board", CPU: "Fixture CPU", GPU: "Fixture GPU", MemoryMiB: 8192, NICMAC: "02:00:00:00:00:04", UUID: "12345678-1234-4abc-9abc-123456789abc"}
}

type profileSendFixture func(context.Context, string, *account.ViewKey, account.DeviceProfile) error

func (f profileSendFixture) ReportDeviceProfile(c context.Context, tok string, p account.DeviceProfile) error {
	return f(c, tok, nil, p)
}
func (f profileSendFixture) ReportGuestDeviceProfile(c context.Context, tok string, key *account.ViewKey, p account.DeviceProfile) error {
	return f(c, tok, key, p)
}
func (f profileSendFixture) SetDeviceProfileSharing(context.Context, string, account.ProfileSharing) (account.ProfileSharing, error) {
	panic("diagnostic report changed directory consent")
}

func TestDeviceProfileNoCollectionForStaleOrUnboundConsent(t *testing.T) {
	var collects, sends atomic.Int32
	s := deviceProfileShare{page: &desktopui.AccountPage{}, post: func(func()) {},
		collect: func(context.Context) account.DeviceProfile { collects.Add(1); return sampleDeviceProfile() },
		api:     profileSendFixture(func(context.Context, string, *account.ViewKey, account.DeviceProfile) error { sends.Add(1); return nil }),
	}
	ctx := t.Context()
	future := time.Now().Add(time.Hour)
	old := &profileTarget{ctx: ctx, token: account.NewSecret(), expires: future}
	s.setTarget(old)
	stale := s.page.Profile.OnShare
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	g := &profileTarget{ctx: ctx, token: account.NewSecret(), guestKey: key, expires: future}
	s.setTarget(g)
	if s.page.Profile.Active() {
		t.Fatal("guest has no successful registration")
	}
	s.page.Profile.OnShare()
	g.renewed(time.Now())
	if !s.page.Profile.Active() {
		t.Fatal("renewed lease should be usable")
	}
	stale()
	s.page.Busy = true
	s.page.Profile.OnShare()
	s.page.Busy = false
	g.renewed(time.Now().Add(-3 * account.DesktopReceiverHeartbeat))
	s.page.Profile.OnShare()
	stopped, stop := context.WithCancel(ctx)
	stop()
	for _, target := range []*profileTarget{{ctx: ctx, token: account.NewSecret(), expires: time.Now().Add(-time.Minute)}, {ctx: ctx, expires: future}, {ctx: stopped, token: account.NewSecret(), expires: future}} {
		s.setTarget(target)
		if s.page.Profile.Active() {
			t.Fatal("invalid profile target is live")
		}
		s.page.Profile.OnShare()
	}
	s.setTarget(nil)
	stale()
	s.workers.Wait()
	if s.page.Profile.OnShare != nil || collects.Load() != 0 || sends.Load() != 0 {
		t.Fatal("an unbound or stale click triggered a profile")
	}
}

func TestDeviceProfileCancellationDoesNotRetargetOrDisturbUI(t *testing.T) {
	for _, during := range []string{"collection", "transport"} {
		t.Run(during, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 4*time.Second)
			defer stop()
			started := make(chan struct{}, 2)
			done := make(chan func(), 2)
			var collects, sends atomic.Int32
			p := &desktopui.AccountPage{Message: "keep account status"}
			p.Desktop.Status = "keep receiver status"
			s := &deviceProfileShare{page: p, post: func(f func()) { done <- f }, collect: func(c context.Context) account.DeviceProfile {
				collects.Add(1)
				if during == "collection" {
					started <- struct{}{}
					<-c.Done()
				}
				return sampleDeviceProfile()
			}, api: profileSendFixture(func(c context.Context, _ string, _ *account.ViewKey, _ account.DeviceProfile) error {
				sends.Add(1)
				started <- struct{}{}
				<-c.Done()
				return c.Err()
			})}
			a := &profileTarget{ctx: ctx, token: account.NewSecret(), expires: time.Now().Add(time.Hour)}
			s.setTarget(a)
			stale := p.Profile.OnShare
			stale()
			awaitDesktopFixture(t, ctx, started, "share worker start")
			stale() // double click
			if !p.Profile.Busy || p.Busy || p.Message != "keep account status" || p.Desktop.Status != "keep receiver status" {
				t.Fatal("share disturbed account or receiving UI")
			}
			next := &profileTarget{ctx: ctx, token: account.NewSecret(), expires: time.Now().Add(time.Hour)}
			s.setTarget(next)
			stale()
			(awaitDesktopFixture(t, ctx, done, "cancelled result"))()
			s.workers.Wait()
			wantSends := int32(0)
			if during == "transport" {
				wantSends = 1
			}
			if collects.Load() != 1 || sends.Load() != wantSends || p.Profile.Status != "" || p.Profile.Busy || s.target != next || p.Message != "keep account status" || p.Desktop.Status != "keep receiver status" {
				t.Fatal("stale worker touched replacement identity or retried")
			}
		})
	}
}

// Drive the actual account controller and guest receiver through a local broker
// with synthetic inventory. No ICE traffic, capture, remote inputs or real IDs.
func TestDeviceProfileLifecycleLoopback(t *testing.T) {
	for _, version := range []string{"current", "without-profile-endpoints", "broken-profile-connection"} {
		t.Run(version, func(t *testing.T) {
			config := t.TempDir()
			for _, e := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
				t.Setenv(e, config)
			}
			db, err := account.OpenServer(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if err := db.EnableGuestDesktop(); err != nil {
				t.Fatal(err)
			}
			const user = "profilefixture"
			pw := account.NewSecret()
			if err := db.AddUser(user, pw); err != nil {
				t.Fatal(err)
			}
			var reports, challenges, leases atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/v1/desktop/guest-receiver" {
					leases.Add(1)
				}
				switch r.URL.Path {
				case "/v1/device/profile":
					reports.Add(1)
				case "/v1/device/profile/guest-challenge":
					challenges.Add(1)
				default:
					db.ServeHTTP(w, r)
					return
				}
				if version == "without-profile-endpoints" {
					http.NotFound(w, r)
					return
				}
				if version == "broken-profile-connection" {
					// Abort just the inventory response; login and receiver calls still work.
					panic(http.ErrAbortHandler)
				}
				db.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			updates := make(chan func(), 64)
			post := func(f func()) {
				select {
				case updates <- f:
				case <-ctx.Done():
				}
			}
			app := &desktopui.App{}
			p := &app.Account
			var samples atomic.Int32
			s := &deviceProfileShare{page: p, post: post, api: api, collect: func(context.Context) account.DeviceProfile { samples.Add(1); return sampleDeviceProfile() }}
			d := &accountDesktopController{ctx: ctx, app: app, api: api, update: post, ice: desktopICE{LoopbackOnly: true}, profile: s}
			install := account.NewSecret()
			c := &accountController{ctx: ctx, api: api, page: p, update: post, installation: func() (string, error) { return install, nil }, deviceName: "Synthetic inventory PC", desktop: d, profile: s}
			key := reuseGuestDeviceKey(account.NewViewKey)
			c.guestDisplay = newGuestDisplayIdentity(ctx, p, c.publish, key, srv.URL, api.ReserveGuestDeviceID)
			d.guestKey, d.guestDisplay = key, c.guestDisplay
			defer func() {
				stop()
				c.pausePoll()
				c.authWorkers.Wait()
				d.workers.Wait()
				c.guestDisplay.workers.Wait()
				s.workers.Wait()
			}()
			c.bind()
			d.bind()
			w := newControllerWindow(t, app.View, 920, 680)
			click := func(label string) {
				t.Helper()
				if err := w.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			until := func(stage string, ok func() bool) {
				t.Helper()
				for !ok() {
					(awaitDesktopFixture(t, ctx, updates, stage))()
					w.publish()
				}
			}
			const button = "同意并共享本机设备信息"
			click("账户")
			g := &p.Desktop.Guest
			if w.HasText(button) || s.target != nil {
				t.Fatal("anonymous share action")
			}
			d.setGuestReceiving(true)
			until("guest ready", func() bool { return g.Enabled && !g.Busy && g.DeviceID != "" })
			if !w.HasText(button) || samples.Load() != 0 || reports.Load() != 0 || challenges.Load() != 0 {
				t.Fatal("registration queried inventory")
			}
			firstGuestID := g.DeviceID
			oldGuest := p.Profile.OnShare
			click(button)
			until("guest share status", func() bool { return !p.Profile.Busy })
			expected := "已共享"
			guestPuts := int32(1)
			switch version {
			case "without-profile-endpoints":
				expected, guestPuts = "暂不支持", 0
			case "broken-profile-connection":
				expected, guestPuts = "未确认", 0
			}
			if !strings.Contains(p.Profile.Status, expected) || challenges.Load() != 1 || reports.Load() != guestPuts || samples.Load() != 1 || !g.Enabled || g.Busy || p.Busy {
				t.Fatal("guest did not use independent challenge/report, or disturbed lease")
			}
			// An inventory exchange (including an old broker's 404) does not
			// revoke this lease, refresh it on behalf of the receiver or clear UI.
			if err := api.RenewGuestDesktopReceiver(ctx, s.target.token); err != nil {
				t.Fatal("guest renewal after report failed")
			}
			c.login(user, pw)
			until("account ready", func() bool {
				return p.Username == user && !p.Busy && !p.Desktop.Applying && p.Desktop.Mode == desktopui.AccountReceiveTrusted
			})
			oldGuest()
			s.workers.Wait()
			if p.Profile.Status != "" || samples.Load() != 1 || reports.Load() != guestPuts || challenges.Load() != 1 || g.Enabled {
				t.Fatal("login or stale guest action collected/reused identity")
			}
			activeAccount := p.Profile.OnShare
			click(button)
			until("account share status", func() bool { return !p.Profile.Busy })
			if !strings.Contains(p.Profile.Status, expected) || samples.Load() != 2 || reports.Load() != guestPuts+1 || challenges.Load() != 1 || p.Username != user || p.Desktop.Mode != desktopui.AccountReceiveTrusted {
				t.Fatal("unexpected account report outcome or receiver mode change")
			}
			c.refresh()
			until("account refresh", func() bool { return !p.Busy })
			if p.Username != user || p.Message != "" {
				t.Fatal("account refresh disturbed after report")
			}
			c.logout()
			until("signed out with receiving off", func() bool {
				return p.Username == "" && !p.Busy && !p.Desktop.Applying && d.receiver == nil && c.guestDisplay.cancel == nil
			})
			if g.Enabled || g.Busy || leases.Load() != 1 || app.CurrentDeviceID() != "" || app.DisplayDeviceID() != firstGuestID || s.target != nil || w.HasText(button) {
				t.Fatal("logout must retain only the public label, not a receiver lease or an inventory target")
			}
			activeAccount()
			d.setGuestReceiving(true) // only an explicit opt-in rebinds profile sharing
			until("guest reopened by user", func() bool { return g.Enabled && !g.Busy && g.DeviceID != "" })
			if g.DeviceID != firstGuestID || leases.Load() != 2 || !w.HasText(button) {
				t.Fatal("explicit guest reopening did not rebind the same local identity")
			}
			oldGuest()
			activeAccount()
			s.workers.Wait()
			d.setGuestReceiving(false)
			until("guest off", func() bool { return !g.Enabled && !g.Busy && d.receiver == nil })
			if s.target != nil || w.HasText(button) || samples.Load() != 2 || reports.Load() != guestPuts+1 || challenges.Load() != 1 {
				t.Fatal("logout, heartbeat or guest replacement sent extra data")
			}
		})
	}
}

// Exercise the UI projection before a target exists, on account restoration,
// and across guest leases. The zero-value manual policy remains click-only.
func TestDeviceProfileAutoShareOnBind(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	future := time.Now().Add(time.Hour)
	done := make(chan func(), 8)
	post := func(f func()) { done <- f }

	var collects, sends atomic.Int32
	api := profileSendFixture(func(context.Context, string, *account.ViewKey, account.DeviceProfile) error {
		sends.Add(1)
		return nil
	})
	collect := func(context.Context) account.DeviceProfile {
		collects.Add(1)
		return sampleDeviceProfile()
	}

	// autoShare:false — no automatic collection (preserves consent-only behaviour)
	p1 := &desktopui.AccountPage{}
	s1 := &deviceProfileShare{page: p1, post: post, api: api, collect: collect}
	t1 := &profileTarget{ctx: ctx, token: account.NewSecret(), expires: future}
	s1.setTarget(t1)
	s1.workers.Wait()
	if p1.Profile.Automatic || collects.Load() != 0 || sends.Load() != 0 {
		t.Fatal("autoShare:false must not collect on setTarget")
	}

	app := &desktopui.App{Nav: desktopui.NavDevices}
	p2 := &app.Account
	s2 := &deviceProfileShare{page: p2, post: post, api: api, collect: collect, autoShare: true}
	c := &accountController{ctx: ctx, page: p2, profile: s2, update: post}
	defer c.pausePoll()
	c.bind()
	w := newControllerWindow(t, app.View, 920, 680)
	if !w.HasText("恢复登录") || !w.HasText("MAC") || p2.Profile.OnShare != nil || collects.Load() != 0 {
		t.Fatal("first frame must disclose reporting without collecting")
	}
	check := func(want int32) {
		t.Helper()
		s2.workers.Wait()
		w.publish()
		if !p2.Profile.Automatic || p2.Profile.Busy || collects.Load() != want || sends.Load() != want {
			t.Fatalf("want %d completed reports, collected %d, sent %d", want, collects.Load(), sends.Load())
		}
	}
	c.useAccount(account.NewSecret(), future, account.Snapshot{Username: "fixture", DeviceID: "123456789"})
	awaitDesktopFixture(t, ctx, done, "automatic report on restore")()
	check(1)
	if err := w.Click("账户"); err != nil {
		t.Fatal(err)
	}
	if !w.HasText("当前账户设备") || w.HasText("仅在点击时") || w.HasText("需手动点击") || w.HasText("同意并共享") {
		t.Fatal("automatic sharing described as manual consent")
	}
	if err := w.Click("手动更新设备信息"); err != nil {
		t.Fatal(err)
	}
	awaitDesktopFixture(t, ctx, done, "manual update")()
	check(2)
	c.clearSession("")
	check(2)
	if !w.HasText("恢复登录") || w.HasText("手动更新设备信息") {
		t.Fatal("logout lost advance notice or retained the old action")
	}
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int32{3, 4} {
		g := &profileTarget{ctx: ctx, token: account.NewSecret(), guestKey: key, expires: future}
		g.renewed(time.Now())
		s2.setTarget(g)
		awaitDesktopFixture(t, ctx, done, "guest registration")()
		g.renewed(time.Now())
		s2.setTarget(g)
		check(want)
		s2.clearGuest()
		check(want)
	}
}
