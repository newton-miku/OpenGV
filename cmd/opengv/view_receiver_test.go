package main

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

// The real receiver loop publishes both invitation types. Even in trusted
// desktop mode, video-only sharing needs fresh local consent and a Stop action.
// These fixtures never open the native desktop, audio, file, or input services.
func TestAccountViewReceiverConsentLoopback(t *testing.T) {
	for _, earlyStop := range []bool{false, true} {
		name := "share after visible and stop"
		if earlyStop {
			name = "stop before visible"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
			_, api, a, b, _ := setupDesktopAppFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			var workers sync.WaitGroup
			defer func() { cancel(); workers.Wait() }()
			self, viewer := b.Snapshot.DeviceID, a.Snapshot.DeviceID
			opts := nat.ProbeOptions{LoopbackOnly: true}
			type update struct {
				state desktopReceiverState
				ready chan struct{}
			}
			updates := make(chan update, 32)
			var prepared, released, shared, controls atomic.Int32
			var visible atomic.Bool
			frame := []byte{0, 0, 0, 1, 0x65, 0x11, 0x23}
			received := make(chan account.ViewGrant, 1)
			r := &desktopReceiver{api: api, login: desktopLogin{b.Token, self}, mode: account.DesktopTrusted, options: opts, decisions: make(chan desktopDecision, 1),
				authorize: func(context.Context) (func(), error) {
					controls.Add(1)
					return nil, errors.New("view reached the control role")
				},
				serve: func(context.Context, *nat.DesktopPeer, string, string, uint32, desktopExtraConsent) error {
					controls.Add(1)
					return errors.New("view reached desktop serving")
				},
				view: &incomingViewSource{
					prepare: func(c context.Context, invite account.ViewInvitation) (nat.ViewStreamInfo, func(), error) {
						if invite.Receiver.ID != self || invite.Viewer.ID != viewer || invite.State != account.ViewAccepted || invite.ViewerKey == "" || invite.ReceiverKey == "" {
							return nat.ViewStreamInfo{}, nil, account.ErrViewConflict
						}
						prepared.Add(1)
						return nat.ViewStreamInfo{Width: 640, Height: 480, FPS: 30}, func() { released.Add(1) }, c.Err()
					},
					share: func(c context.Context, g account.ViewGrant, p *nat.ViewPeer, info nat.ViewStreamInfo) error {
						shared.Add(1)
						if !visible.Load() || !g.Sharing || g.Receiver.ID != self || g.Viewer.ID != viewer || info.DeviceID != self {
							return errors.New("view started before visible or with wrong identity")
						}
						if err := p.WriteVideoFrame(c, frame); err != nil {
							return err
						}
						<-c.Done()
						return context.Cause(c)
					},
				},
			}
			runner, stopRunner := context.WithCancel(ctx)
			receiverDone := make(chan error, 1)
			workers.Go(func() {
				receiverDone <- r.run(runner, func(s desktopReceiverState, ready chan struct{}) {
					select {
					case updates <- update{s, ready}:
					case <-runner.Done():
					}
				})
			})
			awaitDesktopFixture(t, ctx, updates, "receiver ready")
			start := func() <-chan error {
				done := make(chan error, 1)
				workers.Go(func() {
					done <- connectAccountView(ctx, api, a.Token, viewer, self, opts, nil, func(link context.Context, g account.ViewGrant, p *nat.ViewPeer, _ nat.ViewStreamInfo) error {
						var assembler sessionAssembler
						for {
							frag, err := p.ReadVideoFragment(link)
							if err != nil {
								return err
							}
							u, _, ok := assembler.push(frag)
							if !ok {
								return errors.New("bad video fragment")
							}
							if u.data != nil {
								if !bytes.Equal(frame, u.data) {
									return errors.New("wrong access unit")
								}
								break
							}
						}
						received <- g
						<-link.Done()
						return context.Cause(link)
					})
				})
				return done
			}
			prompt := func() *desktopui.AssistanceRequest {
				t.Helper()
				for {
					u := awaitDesktopFixture(t, ctx, updates, "view prompt")
					if u.state.active != nil || prepared.Load() != 0 || shared.Load() != 0 || controls.Load() != 0 {
						t.Fatal("trusted control mode admitted a viewing request")
					}
					if q := u.state.request; q != nil {
						if !q.Public || !q.WatchOnly || q.ByID || q.Peer != "Fixture controller（"+viewer+"）" {
							t.Fatalf("wrong viewing prompt: %+v", q)
						}
						return q
					}
				}
			}
			first := start()
			old := prompt()
			if !old.Decide(false) {
				t.Fatal("lost local decline")
			}
			if err := awaitDesktopFixture(t, ctx, first, "viewer sees decline"); !errors.Is(err, nat.ErrViewDeclined) {
				t.Fatalf("decline returned %v", err)
			}
			second := start()
			current := prompt()
			if !old.Decide(true) {
				t.Fatal("failed to queue stale decision")
			}
			// Drain the stale decision before making the current one. A protocol tag is
			// part of the dispatch key, not a property inferred from an invitation ID.
			inbox, err := api.IncomingViewInvitations(ctx, b.Token)
			if err != nil || len(inbox) != 1 {
				t.Fatalf("pending viewing invites=%d: %v", len(inbox), err)
			}
			barrier := func(ref incomingRef) {
				select {
				case r.decisions <- desktopDecision{ref: ref, allow: true}:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			barrier(incomingRef{id: inbox[0].ID})
			barrier(incomingRef{})
			v, err := api.ViewInvitation(ctx, b.Token, inbox[0].ID)
			if err != nil || v.State != account.ViewPending || prepared.Load() != 0 {
				t.Fatalf("old or control decision admitted viewing: %s, %v", v.State, err)
			}
			// use the live decision callback; a full UI event queue is retryable.
			for !current.Decide(true) {
				if err := desktopWait(ctx, time.Millisecond); err != nil {
					t.Fatal(err)
				}
			}
			var active update
			for active.ready == nil {
				active = awaitDesktopFixture(t, ctx, updates, "local sharing indicator")
			}
			s := active.state.active.session
			if !s.Public || !s.WatchOnly || s.ByID || s.Disconnect == nil || s.Peer != "Fixture controller（"+viewer+"）" || prepared.Load() != 1 || shared.Load() != 0 {
				t.Fatalf("wrong sharing indicator or early frames: %+v", s)
			}
			if earlyStop {
				s.Disconnect()
				close(active.ready)
			} else {
				visible.Store(true)
				close(active.ready)
				select {
				case grant := <-received:
					if grant.ID != v.ID {
						t.Fatal("frame for a different invite")
					}
				case err := <-second:
					t.Fatalf("viewer stopped early: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				s.Disconnect()
			}
			if err := awaitDesktopFixture(t, ctx, second, "viewer stops after local stop"); err == nil {
				t.Fatal("viewer remained active")
			}
			for {
				u := awaitDesktopFixture(t, ctx, updates, "receiver clears sharing indicator")
				if u.state.active == nil && u.state.request == nil {
					break
				}
			}
			want := int32(1)
			if earlyStop {
				want = 0
			}
			if shared.Load() != want || released.Load() != 1 || controls.Load() != 0 {
				t.Fatalf("share=%d release=%d control=%d", shared.Load(), released.Load(), controls.Load())
			}
			if _, err := api.ViewSharing(ctx, b.Token, v.ID); err == nil {
				t.Fatal("grant remained usable after local stop")
			}
			stopRunner()
			if err := awaitDesktopFixture(t, ctx, receiverDone, "receiver stops"); !errors.Is(err, context.Canceled) {
				t.Fatalf("receiver stop: %v", err)
			}
			key, err := account.NewViewKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := api.CreateViewInvitation(ctx, a.Token, self, key); !errors.Is(err, account.ErrViewUnavailable) {
				t.Fatalf("view lease remained after shutdown: %v", err)
			}
		})
	}
}
