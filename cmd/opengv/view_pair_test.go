package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// Both logins, the broker and the ICE peers stay on loopback. The sharing
// callback sends one synthetic access unit; no desktop or OS input is used.
func TestAccountViewPairLoopback(t *testing.T) {
	for _, decision := range []string{"accept then withdraw", "decline", "local role busy"} {
		t.Run(decision, func(t *testing.T) {
			t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
			_, api, a, b, _ := setupDesktopAppFixture(t)
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			var workers sync.WaitGroup
			defer func() { stop(); workers.Wait() }()
			if err := api.SetViewReceiver(ctx, b.Token, true); err != nil {
				t.Fatal(err)
			}
			opts := nat.ProbeOptions{LoopbackOnly: true}
			frame := append([]byte{0, 0, 0, 1, 0x65}, bytes.Repeat([]byte{0x41}, 1550)...)
			frameSeen := make(chan account.ViewGrant, 1)
			viewerDone, receiverDone := make(chan error, 1), make(chan error, 1)
			var plays, shares, releases atomic.Int32
			check := func(g account.ViewGrant, peer *nat.ViewPeer, info nat.ViewStreamInfo) error {
				if !g.Sharing || g.Viewer.ID != a.Snapshot.DeviceID || g.Receiver.ID != b.Snapshot.DeviceID || info.DeviceID != g.Receiver.ID || info.DeviceName != g.Receiver.Name || info.Width != 640 || info.Height != 480 || info.FPS != 30 {
					return errors.New("wrong grant, identity or video format")
				}
				route, err := peer.Route()
				if err != nil {
					return err
				}
				if route.Route != "direct" || route.LocalCandidate != "host" || route.RemoteCandidate != "host" {
					return fmt.Errorf("unexpected loopback route: %+v", route)
				}
				return nil
			}
			workers.Go(func() {
				viewerDone <- connectAccountView(ctx, api, a.Token, a.Snapshot.DeviceID, b.Snapshot.DeviceID, opts, nil, func(link context.Context, g account.ViewGrant, p *nat.ViewPeer, info nat.ViewStreamInfo) error {
					plays.Add(1)
					if err := check(g, p, info); err != nil {
						return err
					}
					if err := p.WriteVideoFrame(link, frame); !errors.Is(err, nat.ErrViewNotApproved) {
						return fmt.Errorf("viewer could send media: %v", err)
					}
					var assembler sessionAssembler
					for {
						frag, err := p.ReadVideoFragment(link)
						if err != nil {
							return err
						}
						u, _, ok := assembler.push(frag)
						if !ok {
							return errors.New("malformed viewing fragment")
						}
						if u.data != nil {
							if !bytes.Equal(u.data, frame) {
								return errors.New("viewing frame changed in transit")
							}
							break
						}
					}
					frameSeen <- g
					<-link.Done()
					return context.Cause(link)
				})
			})
			var v account.ViewInvitation
			for v.ID == "" {
				inbox, err := api.IncomingViewInvitations(ctx, b.Token)
				if err != nil {
					t.Fatal(err)
				}
				if len(inbox) == 1 {
					v = inbox[0]
					break
				}
				select {
				case err := <-viewerDone:
					t.Fatalf("viewer exited before invite: %v", err)
				default:
				}
				if err := desktopWait(ctx, 20*time.Millisecond); err != nil {
					t.Fatal(err)
				}
			}
			if plays.Load() != 0 || shares.Load() != 0 {
				t.Fatal("opened media while awaiting consent")
			}
			if decision == "decline" {
				if _, err := api.DecideViewInvitation(ctx, b.Token, v.ID, false, nil); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-viewerDone:
					if !errors.Is(err, nat.ErrViewDeclined) {
						t.Fatalf("decline: %v", err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if plays.Load() != 0 {
					t.Fatal("decline opened media")
				}
				return
			}
			busy := errors.New("test incoming role is busy")
			workers.Go(func() {
				receiverDone <- acceptAccountView(ctx, api, b.Token, b.Snapshot.DeviceID, v, opts, func(context.Context, account.ViewInvitation) (nat.ViewStreamInfo, func(), error) {
					if decision == "local role busy" {
						return nat.ViewStreamInfo{}, nil, busy
					}
					return nat.ViewStreamInfo{Width: 640, Height: 480, FPS: 30, DeviceID: "999999999", DeviceName: "not directory identity"}, func() { releases.Add(1) }, nil
				}, func(link context.Context, g account.ViewGrant, p *nat.ViewPeer, info nat.ViewStreamInfo) error {
					shares.Add(1)
					if err := check(g, p, info); err != nil {
						return err
					}
					if _, err := p.ReadVideoFragment(link); !errors.Is(err, nat.ErrViewNotApproved) {
						return errors.New("receiver could read viewing media")
					}
					if err := p.WriteVideoFrame(link, frame); err != nil {
						return err
					}
					<-link.Done()
					return context.Cause(link)
				})
			})
			if decision == "local role busy" {
				select {
				case err := <-receiverDone:
					if !errors.Is(err, busy) {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				stop()
				workers.Wait()
				if plays.Load() != 0 || shares.Load() != 0 {
					t.Fatal("busy receiver opened media")
				}
				return
			}
			select {
			case g := <-frameSeen:
				if g.ID != v.ID {
					t.Fatal("different invitation")
				}
			case err := <-viewerDone:
				t.Fatalf("viewer ended before frame: %v", err)
			case err := <-receiverDone:
				t.Fatalf("receiver ended before frame: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// Cancel only the broker lease. Keep the parent and both peers alive until
			// production grant monitors stop them. At least one side must observe the
			// revocation; the other may see its DTLS connection close first.
			if err := api.SetViewReceiver(ctx, b.Token, false); err != nil {
				t.Fatal(err)
			}
			deadline, cancel := context.WithTimeout(ctx, desktopGrantPoll+desktopRequestLimit+2*time.Second)
			defer cancel()
			revoked := false
			for _, end := range []chan error{viewerDone, receiverDone} {
				select {
				case err := <-end:
					if errors.Is(err, errViewRevoked) {
						revoked = true
					} else if !errors.Is(err, nat.ErrViewClosed) {
						t.Fatalf("unexpected end: %v", err)
					}
				case <-deadline.Done():
					t.Fatal("revocation did not stop both media callbacks")
				}
			}
			if !revoked || plays.Load() != 1 || shares.Load() != 1 || releases.Load() != 1 {
				t.Fatalf("revoked=%t play=%d share=%d release=%d", revoked, plays.Load(), shares.Load(), releases.Load())
			}
		})
	}
}
