//go:build windows

package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/turn/v5"

	"opengv/internal/account"
)

// The only allowed route is TURN, but a loopback server declines allocations.
// No desktop capture, input injection, or external services are used.
func TestMyGoDesktopNoCandidates(t *testing.T) {
	if os.Getenv("OGV_MYGO_ACCOUNT_DESKTOP_TEST") != "1" {
		t.Skip("set OGV_MYGO_ACCOUNT_DESKTOP_TEST=1 on an interactive Windows desktop")
	}
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var attempts atomic.Int32
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: "opengv.test",
		AuthHandler: func(*turn.RequestAttributes) (string, []byte, bool) {
			attempts.Add(1)
			return "", nil, false
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: listener,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	f := startConsentICEBroker(t, account.RuntimeICEConfig{
		TURN: listener.LocalAddr().String(), TURNEnabled: true, RelayOnly: true, CredentialTTLSeconds: 60,
	}, true, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.api.SetDesktopIDReceiver(ctx, f.receiver.Token, account.DesktopAsk, key); err != nil {
		t.Fatal(err)
	}
	child := startMyGoAccountChild(t, ctx, f.url)
	req := desktopChildRequest{
		Token: f.sender.Token, Self: f.sender.Snapshot.DeviceID, Target: f.receiver.Snapshot.DeviceID,
		Label: "Fixture receiver", Access: account.DesktopIDAsk, BrokerICE: true,
	}
	if err := json.NewEncoder(child.stdin).Encode(req); err != nil {
		t.Fatal(err)
	}
	awaitDesktopFixture(t, ctx, f.polls, "first pending invitation poll")
	awaitDesktopFixture(t, ctx, f.polls, "second pending invitation poll")
	if f.gets.Load() != 0 || f.posts.Load() != 0 || f.offers.Load() != 0 || attempts.Load() != 0 {
		t.Fatal("the child started ICE before the receiver agreed")
	}
	inbox, err := f.api.IncomingDesktopInvitations(ctx, f.receiver.Token)
	if err != nil || len(inbox) != 1 || inbox[0].State != account.ViewPending {
		t.Fatalf("expected one pending invitation: count=%d err=%v", len(inbox), err)
	}
	if _, err := f.api.DecideDesktopInvitation(ctx, f.receiver.Token, inbox[0].ID, true, key); err != nil {
		t.Fatal(err)
	}
	if got := awaitDesktopFixture(t, ctx, child.ended, "no ICE candidates terminal reason"); got != sessionEndICENoCandidates {
		t.Fatalf("terminal reason = %q, want %q", got, sessionEndICENoCandidates)
	}
	if awaitDesktopFixture(t, ctx, child.states, "terminal event without a rendered window") != nil {
		t.Fatal("a session without ICE candidates reported a rendered window")
	}
	if f.gets.Load() != 1 || f.posts.Load() != 1 || f.offers.Load() != 0 || attempts.Load() == 0 {
		t.Fatalf("after consent: GET=%d POST=%d offers=%d TURN attempts=%d", f.gets.Load(), f.posts.Load(), f.offers.Load(), attempts.Load())
	}
	probe, err := runMyGoScopedWindowProbe(ctx, child.cmd.Process.Pid, "-ExpectNoCandidates")
	if err != nil {
		t.Fatalf("no ICE candidates diagnosis window: %v\n%s", err, probe)
	}
	t.Logf("%s after consent, with no offer published\n%s", sessionEndICENoCandidates, probe)
	select {
	case <-child.done:
		if child.err != nil {
			t.Fatalf("close no ICE candidates diagnosis window: %v", child.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the child did not exit after closing the diagnosis window")
	}
}
