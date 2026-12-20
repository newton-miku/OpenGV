package main

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// There is no receiver account or production endpoint in this fixture.
func setupGuestDesktopFixture(t *testing.T, enabled bool) (string, *account.Client, account.LoginResult) {
	t.Helper()
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if enabled {
		if err := db.EnableGuestDesktop(); err != nil {
			t.Fatal(err)
		}
	}
	const user = "guestfixture"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(db)
	t.Cleanup(srv.Close)
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := api.Login(t.Context(), account.LoginRequest{
		Username: user, Password: password, Installation: account.NewSecret(), DeviceName: "Guest fixture controller",
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv.URL, api, sender
}

func TestGuestDesktopControllerLoopback(t *testing.T) {
	for _, kind := range []string{"consent", "temporary", "incorrect"} {
		t.Run(kind, func(t *testing.T) {
			_, api, sender := setupGuestDesktopFixture(t, true)
			ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
			app := &desktopui.App{Self: desktopui.Device{ID: "987654321"}}
			app.Account.Configured = true
			updates := make(chan func(), 32)
			started := make(chan string, 1)
			released := make(chan struct{}, 1)
			var authorizations atomic.Int32
			ice := desktopICE{LoopbackOnly: true}
			options, err := ice.options()
			if err != nil {
				t.Fatal(err)
			}
			d := accountDesktopController{
				ctx: ctx, app: app, api: api, ice: ice, options: options,
				update: func(f func()) {
					select {
					case updates <- f:
					case <-ctx.Done():
					}
				},
				authorize: func(ctx context.Context) (func(), error) {
					authorizations.Add(1)
					return func() { released <- struct{}{} }, ctx.Err()
				},
				serve: func(ctx context.Context, p *nat.DesktopPeer, id, _ string, _ uint32, _ desktopExtraConsent) error {
					started <- id
					m, err := p.ReadControl(ctx)
					if err != nil {
						return err
					}
					if m.Type != proto.CtrlPing {
						return errors.New("expected guest ping")
					}
					if err := p.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				},
			}
			defer func() { stop(); d.workers.Wait() }()
			d.bind()
			w := newControllerWindow(t, app.View, 920, 780)
			click := func(label string) {
				t.Helper()
				if err := w.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			until := func(stage string, predicate func() bool) {
				t.Helper()
				for !predicate() {
					(awaitDesktopFixture(t, ctx, updates, stage))()
					w.publish()
				}
			}
			g := &app.Account.Desktop.Guest
			click("开始协助")
			if g.Enabled || d.receiver != nil {
				t.Fatal("guest receiving must start off")
			}
			d.setGuestReceiving(true)
			until("guest ID", func() bool { return g.Enabled && !g.Busy && g.DeviceID != "" })
			target, initialCode := g.DeviceID, g.Temporary
			if !desktopDeviceID(target) || len(initialCode) != 8 || w.HasText(initialCode) {
				t.Fatal("active guest must show an ID and keep its password masked")
			}
			snapshot, err := api.Devices(ctx, sender.Token)
			if err != nil || len(snapshot.Devices) != 1 || snapshot.Devices[0].ID != sender.Snapshot.DeviceID {
				t.Fatalf("guest changed the account directory: %v", err)
			}
			access, password := account.DesktopIDAsk, ""
			switch kind {
			case "temporary":
				access, password = account.DesktopIDPassword, initialCode
			case "incorrect":
				access, password = account.DesktopIDPassword, "not the guest fixture password"
			}
			pong := make(chan string, 1)
			done := make(chan error, 1)
			go func() {
				done <- connectDesktop(ctx, api, sender.Token, sender.Snapshot.DeviceID, target, options, access, password, func(string) {},
					func(ctx context.Context, v account.DesktopInvitation, p *nat.DesktopPeer) error {
						if v.Mode != account.DesktopAsk || v.Access != access || !v.Admitted || v.Receiver.ID != target {
							return errors.New("guest used the wrong authorization")
						}
						if err := p.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
							return err
						}
						m, err := p.ReadControl(ctx)
						if err != nil || m.Type != proto.CtrlPong {
							return fmt.Errorf("guest pong: %v, type %d", err, m.Type)
						}
						pong <- v.ID
						<-ctx.Done()
						return ctx.Err()
					})
			}()
			if kind == "incorrect" {
				if err := awaitDesktopFixture(t, ctx, done, "incorrect guest password"); !errors.Is(err, errDesktopDeclined) || authorizations.Load() != 0 {
					t.Fatalf("incorrect guest password reached admission: %v", err)
				}
				d.setGuestReceiving(false)
				until("guest off", func() bool { return !g.Busy })
				return
			}
			if kind == "consent" {
				until("guest consent prompt", func() bool { return w.HasText("同意协助") })
				if authorizations.Load() != 0 || app.HasInboundSession() {
					t.Fatal("guest session started before consent")
				}
				click("同意协助")
			}
			until("visible guest session", func() bool { return app.HasInboundSession() })
			if awaitDesktopFixture(t, ctx, started, "guest bridge") != target || authorizations.Load() != 1 {
				t.Fatal("guest bridge opened with the wrong ID or role")
			}
			var invite string
			select {
			case invite = <-pong:
			case err := <-done:
				t.Fatalf("guest controller ended before encrypted control round-trip: %v", err)
			case <-ctx.Done():
				t.Fatalf("guest encrypted control round-trip: %v", ctx.Err())
			}
			if kind == "temporary" && g.Temporary == initialCode {
				t.Fatal("guest password did not rotate on success")
			}
			if kind == "consent" {
				profile := t.TempDir()
				t.Setenv("APPDATA", profile)
				t.Setenv("XDG_CONFIG_HOME", profile)
				t.Setenv("HOME", profile)
				app.Account.SetDirectory(sender.Snapshot.Username, nil)
				d.signIn(sender.Token, sender.Snapshot.DeviceID)
				d.setMode(desktopui.AccountReceiveAsk)
				until("switch to signed-in receiving", func() bool { return !app.Account.Desktop.Applying && !app.HasInboundSession() })
				if app.Account.Desktop.Mode != desktopui.AccountReceiveAsk {
					t.Fatal("account receiving did not start after releasing guest lease")
				}
				g.OnSet(true)
			} else {
				g.OnSet(false) // The active blue overview hides the assistance-page switch.
				until("guest off and visible state cleared", func() bool { return !g.Busy && !app.HasInboundSession() })
			}
			awaitDesktopFixture(t, ctx, released, "guest role release")
			if err := awaitDesktopFixture(t, ctx, done, "guest controller disconnected"); err == nil {
				t.Fatal("revoked guest session remained connected")
			}
			if g.Enabled || g.DeviceID != "" || g.Temporary != "" {
				t.Fatal("retired guest ID/password remained visible")
			}
			if _, err := api.DesktopInvitation(ctx, sender.Token, invite); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatalf("revoked guest grant remained available: %v", err)
			}
			key, err := account.NewViewKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := api.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, target, key, ""); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatalf("closed guest ID remained routable: %v", err)
			}
		})
	}
}
