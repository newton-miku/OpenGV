package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestDesktopIDReceiverLoopback(t *testing.T) {
	for _, kind := range []string{"consent", "temporary", "permanent", "incorrect"} {
		t.Run(kind, func(t *testing.T) {
			_, api, sender, receiver, _ := setupDesktopFixture(t, true)
			ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
			defer cancel()
			passwords, err := newIDPasswords(t.TempDir(), receiver.Snapshot.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			access, password := account.DesktopIDAsk, ""
			switch kind {
			case "temporary":
				access, password = account.DesktopIDPassword, passwords.Temporary()
			case "permanent":
				access, password = account.DesktopIDPassword, "fixture permanent ID password"
				if err := passwords.SetPermanent(password); err != nil {
					t.Fatal(err)
				}
			case "incorrect":
				access, password = account.DesktopIDPassword, "incorrect device password"
			}
			var ice desktopICE
			var options, senderOptions nat.ProbeOptions
			if os.Getenv("OGV_DESKTOP_TEST_DYNAMIC_ICE") == "1" {
				ice.RelayOnly = os.Getenv("OGV_DESKTOP_TEST_RELAY_ONLY") == "1"
				resolver := accountDesktopController{api: api, ice: ice}
				recvICE, err := resolver.resolveICE(ctx, receiver.Token)
				if err != nil {
					t.Fatal(err)
				}
				options, err = recvICE.options()
				if err != nil {
					t.Fatal(err)
				}
				sendICE, err := resolver.resolveICE(ctx, sender.Token)
				if err != nil {
					t.Fatal(err)
				}
				senderOptions, err = sendICE.options()
				if err != nil {
					t.Fatal(err)
				}
			} else {
				ice = fixtureDesktopICE(t)
				options, err = ice.options()
				if err != nil {
					t.Fatal(err)
				}
				senderOptions = options
			}
			updates := make(chan desktopReceiverState, 32)
			released := make(chan struct{}, 1)
			var authCalls, serveCalls atomic.Int32
			r := desktopReceiver{api: api, login: desktopLogin{receiver.Token, receiver.Snapshot.DeviceID}, mode: account.DesktopTrusted,
				options: options, passwords: passwords, decisions: make(chan desktopDecision, 1),
				authorize: func(ctx context.Context) (func(), error) {
					authCalls.Add(1)
					return func() { released <- struct{}{} }, ctx.Err()
				},
				serve: func(ctx context.Context, p *nat.DesktopPeer, id, name string, _ uint32, _ desktopExtraConsent) error {
					serveCalls.Add(1)
					if id != receiver.Snapshot.DeviceID {
						return errors.New("receiver identity mismatch")
					}
					m, err := p.ReadControl(ctx)
					if err != nil {
						return err
					}
					if m.Type != proto.CtrlPing {
						return errors.New("expected ping")
					}
					if err := p.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				},
			}
			rctx, stop := context.WithCancel(ctx)
			receiverDone := make(chan error, 1)
			go func() {
				receiverDone <- r.run(rctx, func(s desktopReceiverState, ready chan struct{}) {
					if ready != nil {
						close(ready)
					}
					select {
					case updates <- s:
					case <-rctx.Done():
					}
				})
			}()
			defer func() {
				stop()
				select {
				case err := <-receiverDone:
					if err != nil && !errors.Is(err, context.Canceled) {
						t.Errorf("receiver shutdown: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Error("receiver did not stop")
				}
			}()
			awaitDesktopFixture(t, ctx, updates, "ID receiving lease")
			pong := make(chan account.DesktopInvitation, 1)
			done := make(chan error, 1)
			go func() {
				done <- connectDesktop(ctx, api, sender.Token, sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID, senderOptions, access, password, func(string) {},
					func(ctx context.Context, v account.DesktopInvitation, p *nat.DesktopPeer) error {
						route, err := p.Route()
						if err != nil {
							return err
						}
						if v.Access != access || v.Mode != account.DesktopAsk || v.Receiver.Name != "设备 "+receiver.Snapshot.DeviceID {
							return errors.New("manual ID inherited account-directory identity or trust")
						}
						if ice.RelayOnly && route.Route != "relay" {
							return fmt.Errorf("forced relay selected %+v", route)
						}
						t.Logf("ID %s selected route: %+v", kind, route)
						if err := p.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
							return err
						}
						m, err := p.ReadControl(ctx)
						if err != nil || m.Type != proto.CtrlPong {
							return fmt.Errorf("ID pong: %v type %d", err, m.Type)
						}
						pong <- v
						<-ctx.Done()
						return ctx.Err()
					})
			}()
			if kind == "incorrect" {
				if err := awaitDesktopFixture(t, ctx, done, "incorrect ID password"); !errors.Is(err, errDesktopDeclined) {
					t.Fatalf("wrong-password result: %v", err)
				}
				if authCalls.Load() != 0 || serveCalls.Load() != 0 {
					t.Fatal("incorrect password reached authorization or serve")
				}
				return
			}
			prompted := false
			var active desktopReceiverState
			for active.active == nil {
				active = awaitDesktopFixture(t, ctx, updates, "ID consent or password authorization")
				if q := active.request; q != nil {
					if kind != "consent" || !q.ByID || !q.Public || authCalls.Load() != 0 || serveCalls.Load() != 0 {
						t.Fatal("unexpected ID prompt or premature authorization")
					}
					prompted = true
					if !q.Decide(true) {
						t.Fatal("ID consent was not delivered")
					}
				}
			}
			if (kind == "consent") != prompted || !active.active.session.ByID {
				t.Fatal("manual ID authorization did not match selected method")
			}
			v := awaitDesktopFixture(t, ctx, pong, "ID authenticated ping and pong")
			if authCalls.Load() != 1 || serveCalls.Load() != 1 {
				t.Fatal("ID session authorized or served more than once")
			}
			if kind == "temporary" && passwords.Verify(password) {
				t.Fatal("temporary ID password replay succeeded")
			}
			if kind == "permanent" && !passwords.Verify(password) {
				t.Fatal("permanent ID password was consumed")
			}
			if err := api.SetDesktopReceiver(ctx, receiver.Token, account.DesktopOff); err != nil {
				t.Fatal(err)
			}
			awaitDesktopFixture(t, ctx, released, "ID role release")
			if err := awaitDesktopFixture(t, ctx, done, "ID revocation"); err == nil {
				t.Fatal("receiver off retained controller session")
			}
			if _, err := api.DesktopInvitation(ctx, sender.Token, v.ID); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatal("revoked ID grant remained readable")
			}
		})
	}
}
