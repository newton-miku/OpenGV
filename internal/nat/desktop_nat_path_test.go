package nat

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"

	"opengv/internal/proto"
)

// All interfaces, both NATs and the STUN/TURN server are in vnet. The OS
// neither receives input nor captures a screen. This exercises DesktopPeer,
// not the echo probe, the account broker, or physical WAN connectivity.
func TestDesktopAcrossTwoNATs(t *testing.T) {
	for _, tc := range []struct {
		name           string
		blockDirect    bool
		silentPrimary  bool
		onlySilentSTUN bool
		interruptPath  bool
		directOnly     bool
		weakInput      bool
	}{
		{name: "direct"},
		{name: "backup-stun-direct", silentPrimary: true},
		{name: "direct-only-backup-stun", silentPrimary: true, directOnly: true},
		{name: "direct-only-blocked", blockDirect: true, directOnly: true},
		{name: "direct-only-no-stun", blockDirect: true, onlySilentSTUN: true, directOnly: true},
		{name: "automatic-relay", blockDirect: true},
		{name: "weak-input-direct", weakInput: true},
		{name: "weak-input-strict", weakInput: true, directOnly: true},
		{name: "weak-input-relay", weakInput: true, blockDirect: true},
		{name: "route-after-interruption", interruptPath: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			const edgeA, edgeB, service, silent = "192.0.2.10", "192.0.2.11", "192.0.2.20", "192.0.2.21"
			logger := logging.NewDefaultLoggerFactory()
			router := &vnet.RouterConfig{CIDR: "192.0.2.0/24", LoggerFactory: logger}
			var weak inputWANFault
			if tc.weakInput {
				router.MinDelay, router.MaxJitter = 12*time.Millisecond, 5*time.Millisecond
			}
			wan, err := vnet.NewRouter(router)
			if err != nil {
				t.Fatal(err)
			}
			var ab, ba atomic.Int64
			var directInterrupted atomic.Bool
			var droppedPrimary atomic.Uint32
			wan.AddChunkFilter(func(c vnet.Chunk) bool {
				src, ok1 := c.SourceAddr().(*net.UDPAddr)
				dst, ok2 := c.DestinationAddr().(*net.UDPAddr)
				if !ok1 || !ok2 {
					return true
				}
				if src.IP.IsPrivate() || dst.IP.IsPrivate() {
					return false
				} // no private path across the WAN
				from, to := src.IP.String(), dst.IP.String()
				if tc.weakInput && (from == edgeA || to == edgeA) && !weak.pass() {
					return false
				}
				if tc.silentPrimary && to == silent && dst.Port == 3478 {
					switch from {
					case edgeA:
						droppedPrimary.Or(1)
					case edgeB:
						droppedPrimary.Or(2)
					}
					return false
				}
				switch {
				case from == edgeA && to == edgeB:
					ab.Add(1)
					return !tc.blockDirect && !directInterrupted.Load()
				case from == edgeB && to == edgeA:
					ba.Add(1)
					return !tc.blockDirect && !directInterrupted.Load()
				}
				return true
			})
			newNet := func(r *vnet.Router, ip string) *vnet.Net {
				t.Helper()
				n, e := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}})
				if e != nil {
					t.Fatal(e)
				}
				if e = r.AddNet(n); e != nil {
					t.Fatal(e)
				}
				return n
			}
			site := func(cidr, priv, pub string) *vnet.Net {
				t.Helper()
				r, e := vnet.NewRouter(&vnet.RouterConfig{CIDR: cidr, StaticIPs: []string{pub}, LoggerFactory: logger, NATType: &vnet.NATType{Mode: vnet.NATModeNormal, MappingBehavior: vnet.EndpointIndependent, FilteringBehavior: vnet.EndpointAddrPortDependent}})
				if e != nil {
					t.Fatal(e)
				}
				if e = wan.AddRouter(r); e != nil {
					t.Fatal(e)
				}
				return newNet(r, priv)
			}
			a := site("10.31.0.0/24", "10.31.0.2", edgeA)
			b := site("10.42.0.0/24", "10.42.0.2", edgeB)
			srvNet := newNet(wan, service)
			if err = wan.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wan.Stop() })
			pc, err := srvNet.ListenPacket("udp4", service+":3478")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pc.Close() })
			var relayAuth atomic.Int32
			const realm, user, pass = "vnet.test", "desktop-fixture", "test-only"
			server, err := turn.NewServer(turn.ServerConfig{Realm: realm, AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
				if r.Username != user || r.Realm != realm {
					return "", nil, false
				}
				relayAuth.Add(1)
				return user, turn.GenerateAuthKey(user, realm, pass), true
			}, PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: pc, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP(service), Address: service, Net: srvNet}}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = server.Close() })
			workingSTUN := "stun:" + pc.LocalAddr().String()
			servers := []webrtc.ICEServer{{URLs: []string{workingSTUN}}, {URLs: []string{"turn:" + pc.LocalAddr().String() + "?transport=udp"}, Username: user, Credential: pass}}
			if tc.directOnly {
				servers = servers[:1] // The fixture TURN server is live but not configured.
			}
			if tc.silentPrimary {
				// This case has two STUN URLs and no TURN: the secondary has to
				// produce/refine a direct path rather than hide failure via relay.
				servers = []webrtc.ICEServer{{URLs: []string{"stun:" + silent + ":3478", workingSTUN}}}
			}
			if tc.onlySilentSTUN {
				// The only discovery server never answers, so both ends sign
				// host candidates only. That is a local inventory, not a NAT verdict.
				servers = []webrtc.ICEServer{{URLs: []string{"stun:" + silent + ":3478"}}}
			}
			if tc.interruptPath {
				// A loss of the selected path, not a new connection or TURN fallback.
				servers = []webrtc.ICEServer{{URLs: []string{workingSTUN}}}
			}
			key, err := GenerateProbeKey()
			if err != nil {
				t.Fatal(err)
			}
			makePeer := func(controller bool, n *vnet.Net) *DesktopPeer {
				t.Helper()
				p, e := NewDesktopPeer(key, controller, ProbeOptions{ICEServers: servers, DirectOnly: tc.directOnly, network: n})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(p.Close)
				return p
			}
			ctl, host := makePeer(true, a), makePeer(false, b)
			offer, err := ctl.Offer(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ans, err := host.Answer(ctx, offer)
			if err != nil {
				t.Fatal(err)
			}
			if tc.silentPrimary && !tc.onlySilentSTUN {
				if got := droppedPrimary.Load(); got != 3 {
					t.Fatalf("both NATs must try the silent primary STUN: got mask %02b", got)
				}
				for _, signal := range []struct{ kind, body string }{{"offer", offer}, {"answer", ans}} {
					signed, e := openDesktopSignal(key, signal.body, signal.kind, "", tc.directOnly)
					if e != nil {
						t.Fatalf("read fixture %s: %v", signal.kind, e)
					}
					if !strings.Contains(signed.SDP, " typ srflx ") || strings.Contains(signed.SDP, " typ relay ") {
						t.Fatalf("%s did not use the working secondary without TURN", signal.kind)
					}
				}
			}
			if err = ctl.ApplyAnswer(ans); err != nil {
				t.Fatal(err)
			}
			// The signed inventory describes local gathering only: a blocked
			// direct path must stay host-only, while the working backup STUN
			// has to put a reflexive candidate into both descriptions.
			for name, peer := range map[string]*DesktopPeer{"controller": ctl, "receiver": host} {
				got := peer.LocalCandidates()
				switch {
				case tc.onlySilentSTUN:
					if got.Host == 0 || got.Reflexive() != 0 {
						t.Fatalf("%s inventory %+v: an unreachable STUN server must leave host candidates only", name, got)
					}
				case tc.directOnly && got.Reflexive() == 0:
					t.Fatalf("%s inventory %+v: a reachable STUN server must yield a reflexive candidate", name, got)
				}
			}
			if tc.directOnly && tc.blockDirect {
				attempt, stop := context.WithTimeout(ctx, 3*time.Second)
				defer stop()
				var admissions atomic.Int32
				results := make(chan error, 2)
				go func() { results <- ctl.WaitGrant(attempt) }()
				go func() {
					results <- host.Grant(attempt, func(context.Context) error {
						admissions.Add(1)
						return nil
					})
				}()
				for range 2 {
					select {
					case err := <-results:
						if !errors.Is(err, context.DeadlineExceeded) {
							t.Fatalf("blocked strict connection returned %v; want timeout", err)
						}
					case <-ctx.Done():
						t.Fatal("blocked attempts did not stop", ctx.Err())
					}
				}
				if admissions.Load() != 0 || ctl.granted.Load() || host.granted.Load() || relayAuth.Load() != 0 {
					t.Fatal("strict connection admitted or tried TURN despite the blocked direct path")
				}
				// Host-only candidates never reach the public edges, so the
				// packet counters only describe a signed public path.
				if !tc.onlySilentSTUN && (ab.Load() == 0 || ba.Load() == 0) {
					t.Fatal("strict peers did not test the blocked direct path in both directions")
				}
				t.Log("direct UDP blocked: no authorization, TURN allocation, or desktop route")
				return
			}
			check := make(chan struct{})
			permit := make(chan struct{})
			grants := make(chan error, 2)
			go func() {
				grants <- host.Grant(ctx, func(ctx context.Context) error {
					close(check)
					select {
					case <-permit:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}()
			go func() { grants <- ctl.WaitGrant(ctx) }()
			select {
			case <-check:
			case err := <-grants:
				t.Fatalf("before admission: %v", err)
			case <-ctx.Done():
				t.Fatal("ICE/DTLS not ready:", ctx.Err())
			}
			input := (proto.InputEvent{Type: proto.InMouseAbs, P1: 123, P2: 456}).Marshal()
			if err := ctl.WriteControl(ctx, proto.CtrlInputEvent, input); !errors.Is(err, ErrDesktopNotAdmitted) {
				t.Fatalf("input before consent: %v", err)
			}
			// A media test payload, not a decodable desktop/first-frame presentation claim.
			frame := []byte{0, 0, 0, 1, 0x65, 0x10, 0x21, 0x32}
			if err := host.WriteVideoFrame(ctx, 1, frame); !errors.Is(err, ErrDesktopNotAdmitted) {
				t.Fatalf("media before consent: %v", err)
			}
			close(permit)
			for range 2 {
				select {
				case e := <-grants:
					if e != nil {
						t.Fatal(e)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			for _, p := range []*DesktopPeer{ctl, host} {
				r, e := p.Route()
				if e != nil {
					t.Fatal(e)
				}
				if r.AddressFamily != "IPv4" {
					t.Fatal(r)
				}
				hasRelay := r.LocalCandidate == "relay" || r.RemoteCandidate == "relay"
				if tc.blockDirect {
					if !hasRelay || r.Route != "relay" {
						t.Fatalf("blocked path: %+v", r)
					}
				} else {
					if hasRelay || r.Route != "direct" || (r.RemoteCandidate != "prflx" && r.RemoteCandidate != "srflx") {
						t.Fatalf("not a reflected direct path: %+v", r)
					}
				}
				t.Logf("route=%s family=%s candidates=%s/%s", r.Route, r.AddressFamily, r.LocalCandidate, r.RemoteCandidate)
			}
			if tc.directOnly && relayAuth.Load() != 0 {
				t.Fatal("strict connection attempted TURN authentication")
			}
			if err = host.WriteVideoFrame(ctx, 1, frame); err != nil {
				t.Fatal(err)
			}
			frag, err := ctl.ReadVideoFragment(ctx)
			if err != nil || len(frag) < 10 || binary.LittleEndian.Uint16(frag[2:]) != 1 || !bytes.Equal(frag[10:], frame) {
				t.Fatalf("media fragment mismatch: %v", err)
			}
			for _, ev := range []proto.InputEvent{{Type: proto.InMouseAbs, P1: 123, P2: 456}, {Type: proto.InKey, P1: 65, P2: 1}, {Type: proto.InKey, P1: 65, P2: 0}} {
				body := ev.Marshal()
				if err = ctl.WriteControl(ctx, proto.CtrlInputEvent, body); err != nil {
					t.Fatal(err)
				}
				m, e := host.ReadControl(ctx)
				if e != nil || m.Type != proto.CtrlInputEvent || !bytes.Equal(m.Payload, body) {
					t.Fatalf("input fixture mismatch: %v", e)
				}
			}
			if err = host.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
				t.Fatal(err)
			}
			back, err := ctl.ReadControl(ctx)
			if err != nil || back.Type != proto.CtrlPong {
				t.Fatalf("return control: %v", err)
			}
			if ab.Load() == 0 || ba.Load() == 0 {
				t.Fatalf("no bidirectional NAT-edge checks: %d/%d", ab.Load(), ba.Load())
			}
			if tc.interruptPath {
				directInterrupted.Store(true)
				ice := ctl.pc.SCTP().Transport().ICETransport()
				waitDesktopFixtureICE(t, ctx, ice, func(s webrtc.ICETransportState) bool {
					return s == webrtc.ICETransportStateDisconnected
				})
				if stale, e := ctl.Route(); e == nil || stale != (ProbeResult{}) {
					t.Fatalf("disconnected ICE still reported a live route: %+v (%v)", stale, e)
				}
				directInterrupted.Store(false)
				waitDesktopFixtureICE(t, ctx, ice, func(s webrtc.ICETransportState) bool {
					return s == webrtc.ICETransportStateConnected || s == webrtc.ICETransportStateCompleted
				})
				r, e := ctl.Route()
				if e != nil || r.Route != "direct" || r.AddressFamily != "IPv4" ||
					(r.RemoteCandidate != "srflx" && r.RemoteCandidate != "prflx") {
					t.Fatalf("recovered controller route = %+v (%v)", r, e)
				}
				t.Logf("same admitted peer: route unavailable during loss, recovered %s/%s", r.LocalCandidate, r.RemoteCandidate)
			}
			if tc.weakInput {
				checkWeakDesktopInput(t, ctx, ctl, host, &weak)
				if tc.directOnly {
					for _, peer := range []*DesktopPeer{ctl, host} {
						path, err := peer.Route()
						if err != nil || path.Route != "direct" || path.AddressFamily != "IPv4" || relayAuth.Load() != 0 {
							t.Fatalf("strict route after recovery: %+v, err=%v, TURN auth=%d", path, err, relayAuth.Load())
						}
					}
				}
			}
			host.Close()
			if e := host.WriteVideoFrame(ctx, 2, frame); !errors.Is(e, ErrDesktopClosed) {
				t.Fatalf("media after local close: %v", e)
			}
			select {
			case <-ctl.Done():
			case <-ctx.Done():
				t.Fatal("controller missed receiver close:", ctx.Err())
			}
			if e := ctl.WriteControl(ctx, proto.CtrlInputEvent, input); !errors.Is(e, ErrDesktopClosed) {
				t.Fatalf("input after closure: %v", e)
			}
		})
	}
}

func waitDesktopFixtureICE(t *testing.T, ctx context.Context, ice *webrtc.ICETransport, ready func(webrtc.ICETransportState) bool) {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !ready(ice.State()) {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for fixture ICE state, last state %s: %v", ice.State(), ctx.Err())
		case <-tick.C:
		}
	}
}
