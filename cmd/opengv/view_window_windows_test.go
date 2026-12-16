//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/ident"
	"opengv/internal/nat"
)

// Uses the shipping window entry and the same-account viewing grant. Only
// generated H.264 pixels leave the synthetic sharer; neither peer opens input.
func TestMyGoAccountViewWindowLoopback(t *testing.T) {
	if os.Getenv("OGV_MYGO_ACCOUNT_VIEW_TEST") != "1" {
		t.Skip("set OGV_MYGO_ACCOUNT_VIEW_TEST=1 on an interactive Windows desktop")
	}
	for _, relay := range []bool{false, true} {
		name := "direct"
		if relay {
			name = "relay"
		}
		t.Run(name, func(t *testing.T) { runAccountViewWindow(t, relay) })
	}
}

func runAccountViewWindow(t *testing.T, relay bool) {
	t.Helper()
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "") // No live users or public service in this test.
	url, api, viewer, sharer, _ := setupDesktopAppFixture(t)
	ice := desktopICE{LoopbackOnly: true}
	if relay {
		ice = startMyGoLoopbackTURN(t)
	}
	opts, err := ice.options()
	if err != nil {
		t.Fatal(err)
	}
	if err = api.SetViewReceiver(t.Context(), sharer.Token, true); err != nil {
		t.Fatal(err)
	}
	info := nat.ViewStreamInfo{Width: fixtureWidth, Height: fixtureHeight, FPS: 30, Version: "view-window-fixture", OS: "Windows fixture", DisplayName: "Test display"}
	idr := encodeMyGoFixture(t, fixtureWidth, fixtureHeight)
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	child := startMyGoAccountChild(t, ctx, url)
	req := desktopChildRequest{Token: viewer.Token, Self: viewer.Snapshot.DeviceID, Target: sharer.Snapshot.DeviceID, Label: "Fixture receiver", ICE: ice, Access: account.DesktopDirectory, ViewOnly: true}
	if err := req.validate(); err != nil {
		t.Fatalf("invalid view-only fixture: %v", err)
	}
	if err = json.NewEncoder(child.stdin).Encode(req); err != nil {
		t.Fatal(err)
	}
	var inv account.ViewInvitation
	for inv.ID == "" {
		inbox, err := api.IncomingViewInvitations(ctx, sharer.Token)
		if err != nil {
			t.Fatal(err)
		}
		if len(inbox) > 1 {
			t.Fatal("more than one viewing invitation")
		}
		if len(inbox) == 1 {
			inv = inbox[0]
			break
		}
		select {
		case <-child.done:
			t.Fatalf("view child exited before invite: %v", child.err)
		case state := <-child.states:
			t.Fatalf("child published %v before consent", state)
		default:
		}
		if err = desktopWait(ctx, 25*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if inv.State != account.ViewPending || inv.Viewer.ID != req.Self || inv.Receiver.ID != req.Target {
		t.Fatal("wrong pending viewing invitation")
	}
	ready := make(chan nat.ProbeResult, 1)
	allowFrames := make(chan struct{})
	shareDone := make(chan struct{})
	var shareErr error
	go func() {
		defer close(shareDone)
		shareErr = acceptAccountView(ctx, api, sharer.Token, req.Target, inv, opts, func(context.Context, account.ViewInvitation) (nat.ViewStreamInfo, func(), error) {
			return info, func() {}, nil
		}, func(link context.Context, g account.ViewGrant, p *nat.ViewPeer, _ nat.ViewStreamInfo) error {
			if !g.Sharing || g.ID != inv.ID || g.Receiver.ID != req.Target {
				return errors.New("different viewing grant")
			}
			route, err := p.Route()
			if err != nil {
				return err
			}
			ready <- route
			select {
			case <-allowFrames:
			case <-link.Done():
				return context.Cause(link)
			}
			tick := time.NewTicker(time.Second / time.Duration(info.FPS))
			defer tick.Stop()
			for {
				select {
				case <-link.Done():
					return context.Cause(link)
				case <-p.Done():
					return nat.ErrViewClosed
				case <-tick.C:
					if err := p.WriteVideoFrame(link, idr); err != nil && !errors.Is(err, nat.ErrViewBackpressure) {
						return err
					}
				}
			}
		})
	}()
	defer func() {
		cancel()
		select {
		case <-shareDone:
		case <-time.After(6 * time.Second):
			t.Error("view fixture did not release its receiver")
		}
	}()
	var route nat.ProbeResult
	select {
	case route = <-ready:
	case <-shareDone:
		t.Fatalf("grant or transport: %v", shareErr)
	case <-child.done:
		t.Fatal("viewer exited at negotiation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	candidate, transport := "host", "ICE 直连"
	if relay {
		candidate, transport = "relay", "UDP relay"
	}
	if route.LocalCandidate != candidate || route.RemoteCandidate != candidate || route.AddressFamily != "IPv4" {
		t.Fatalf("unexpected route: %+v", route)
	}
	select {
	case state := <-child.states:
		t.Fatalf("ready before first video frame: %v", state)
	case <-time.After(180 * time.Millisecond):
	}
	close(allowFrames)
	win := awaitDesktopFixture(t, ctx, child.states, "view first render")
	if win == nil || win.hwnd == 0 || sessionWindowPID(win.hwnd) != child.cmd.Process.Pid {
		t.Fatal("first frame was not reported by the owned viewing window")
	}
	assertFixturePreview(t, win.preview)
	peer := ident.PeerInfo{DeviceID: req.Target, OS: info.OS, Version: info.Version, Encoder: "H.264"}
	output, err := runMyGoWindowProbeKind(child.cmd.Process.Pid, peer, false, true, "-ExpectedEncryption", "DTLS", "-ExpectedTransport", transport, "-ExpectedIPVersion", route.AddressFamily, "-ExpectedICEPair", fmt.Sprintf("%s / %s", route.RemoteCandidate, route.LocalCandidate))
	if err != nil {
		t.Fatalf("view window probe: %v\n%s", err, output)
	}
	t.Logf("view window: %dx%d, %s %s/%s, DTLS\n%s", info.Width, info.Height, route.AddressFamily, route.LocalCandidate, route.RemoteCandidate, output)
	select {
	case <-child.done:
		if child.err != nil {
			t.Fatal(child.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("window close did not stop viewer")
	}
	if awaitDesktopFixture(t, ctx, child.states, "view ended") != nil || win.show() == nil {
		t.Fatal("ended viewing window retained ready state")
	}
	select {
	case <-shareDone:
	case <-time.After(8 * time.Second):
		t.Fatal("closing viewing window did not stop sender")
	}
	if _, err := api.ViewSharing(ctx, sharer.Token, inv.ID); err == nil {
		t.Fatal("grant survived viewing window close")
	}
}
