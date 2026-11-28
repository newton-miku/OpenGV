package nat

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

// A reachable TURN service can decline an allocation even when the local ICE
// configuration is valid. The relay-only endpoint has no path to advertise.
func TestDesktopDoesNotSignalEmptyICE(t *testing.T) {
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
	options := ProbeOptions{LoopbackOnly: true, RelayOnly: true, ICEServers: []webrtc.ICEServer{{
		URLs: []string{"turn:" + listener.LocalAddr().String() + "?transport=udp"}, Username: "fixture", Credential: "test-only",
	}}}
	key, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	open := func(t *testing.T, controller bool, opts ProbeOptions) *DesktopPeer {
		t.Helper()
		peer, err := NewDesktopPeer(key, controller, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(peer.Close)
		return peer
	}
	for _, controller := range []bool{true, false} {
		kind := "answer"
		if controller {
			kind = "offer"
		}
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			before := attempts.Load()
			peer := open(t, controller, options)
			var signal string
			var err error
			if controller {
				signal, err = peer.Offer(ctx)
			} else {
				offer, e := open(t, true, ProbeOptions{LoopbackOnly: true}).Offer(ctx)
				if e != nil {
					t.Fatal(e)
				}
				signal, err = peer.Answer(ctx, offer)
			}
			if attempts.Load() <= before || peer.pc.ICEGatheringState() != webrtc.ICEGatheringStateComplete || ctx.Err() != nil {
				t.Fatalf("did not finish a real TURN allocation attempt: %v", err)
			}
			if desc := peer.pc.LocalDescription(); desc == nil || strings.Contains(desc.SDP, "a=candidate:") {
				t.Fatal("fixture did not produce a candidate-free local description")
			}
			if signal != "" || !errors.Is(err, ErrDesktopNoCandidates) {
				t.Fatalf("completed gather without candidates: signal published=%t, error=%v", signal != "", err)
			}
		})
	}
	t.Run("host-candidate-still-allowed", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		opts := options
		opts.RelayOnly = false
		before := attempts.Load()
		peer := open(t, true, opts)
		offer, err := peer.Offer(ctx)
		if err != nil || offer == "" || attempts.Load() <= before {
			t.Fatalf("regular ICE must offer the host path despite a declined relay: %v", err)
		}
		if desc := peer.pc.LocalDescription(); desc == nil || !strings.Contains(desc.SDP, " typ host") || strings.Contains(desc.SDP, " typ relay") {
			t.Fatal("fixture expected only host candidates")
		}
	})
}
