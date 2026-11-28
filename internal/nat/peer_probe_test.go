package nat

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

func TestProbeSignalRejectsInvalidMessages(t *testing.T) {
	key, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := newProbeID()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	want := probeSignal{Kind: "answer", ID: id, At: now.Unix(), SDP: "test description"}
	valid, err := sealProbeSignal(key, want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openProbeSignal(key, valid, "answer", id, now); err != nil || got != want {
		t.Fatalf("valid signal did not round trip: %v", err)
	}
	b, err := base64.RawURLEncoding.DecodeString(valid)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-1] ^= 1
	tampered := base64.RawURLEncoding.EncodeToString(b)
	for _, v := range []struct {
		name, token, kind, id string
		key                   ProbeKey
		now                   time.Time
	}{
		{"wrong key", valid, "answer", id, other, now},
		{"tampered", tampered, "answer", id, key, now},
		{"wrong offer", valid, "answer", strings.Repeat("a", 32), key, now},
		{"wrong role", valid, "offer", id, key, now},
		{"expired", valid, "answer", id, key, now.Add(probeSignalTTL + time.Second)},
		{"future", valid, "answer", id, key, now.Add(-probeClockSkew - time.Second)},
		{"oversized", strings.Repeat("x", MaxProbeSignalSize+1), "answer", id, key, now},
	} {
		t.Run(v.name, func(t *testing.T) {
			if _, err := openProbeSignal(v.key, v.token, v.kind, v.id, v.now); err == nil {
				t.Fatal("unexpectedly accepted invalid signal")
			}
		})
	}
	if got, err := ParseProbeKey(FormatProbeKey(key)); err != nil || got != key {
		t.Fatalf("pairing key did not round trip: %v", err)
	}
	if _, err := ParseProbeKey(strings.Repeat("0", 64)); err == nil {
		t.Fatal("zero key accepted")
	}
}

func TestPeerProbeDirectLoopback(t *testing.T) {
	pair := verifyProbePair(t, ProbeOptions{LoopbackOnly: true})
	for _, r := range pair {
		if r.Route != "direct" || r.LocalCandidate != "host" || r.RemoteCandidate != "host" {
			t.Fatalf("expected direct host pair: %+v", r)
		}
	}
}

func TestPeerProbeTURNLoopback(t *testing.T) {
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	const realm = "opengv.test"
	const username = "probe"
	const password = "fixture-password"
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
			if r.Username != username || r.Realm != realm {
				return "", nil, false
			}
			return username, turn.GenerateAuthKey(username, realm, password), true
		},
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: listener, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	iceServers := []webrtc.ICEServer{{URLs: []string{"turn:" + listener.LocalAddr().String() + "?transport=udp"}, Username: username, Credential: password}}
	pair := verifyProbePair(t, ProbeOptions{LoopbackOnly: true, RelayOnly: true, ICEServers: iceServers})
	for _, r := range pair {
		if r.Route != "relay" || r.AddressFamily != "IPv4" || r.LocalCandidate != "relay" {
			t.Fatalf("expected IPv4 TURN pair: %+v", r)
		}
	}
}

func verifyProbePair(t *testing.T, opts ProbeOptions) [2]ProbeResult {
	t.Helper()
	return verifyProbePeers(t, opts, opts)
}

func verifyProbePeers(t *testing.T, aOpts, bOpts ProbeOptions) [2]ProbeResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	key, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewPeerProbe(key, true, aOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := NewPeerProbe(key, false, bOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	offer, err := a.Offer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := b.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.ApplyAnswer(answer); err != nil {
		t.Fatal(err)
	}
	if err = a.ApplyAnswer(answer); err == nil {
		t.Fatal("duplicate answer was accepted")
	}
	type outcome struct {
		r   ProbeResult
		err error
	}
	wait := make(chan outcome, 1)
	go func() { r, err := b.Verify(ctx); wait <- outcome{r, err} }()
	ar, ae := a.Verify(ctx)
	if ae != nil {
		cancel()
	}
	a.Close()
	br := <-wait
	if ae != nil || br.err != nil {
		t.Fatalf("offer verify: %v; answer verify: %v", ae, br.err)
	}
	// A local round trip can be below the platform timer's resolution.
	if ar.EchoRTT < 0 || br.r.EchoRTT != 0 {
		t.Fatalf("unexpected echo timing: offer=%v, answer=%v", ar.EchoRTT, br.r.EchoRTT)
	}
	return [2]ProbeResult{ar, br.r}
}

func TestProbeCancelledBeforeConnecting(t *testing.T) {
	key, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPeerProbe(key, true, ProbeOptions{LoopbackOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Verify(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestProbeRouteFromEitherSide(t *testing.T) {
	pair := &webrtc.ICECandidatePair{
		Local:  &webrtc.ICECandidate{Typ: webrtc.ICECandidateTypeHost, Address: "2001:db8::1"},
		Remote: &webrtc.ICECandidate{Typ: webrtc.ICECandidateTypeRelay, Address: "2001:db8::2"},
	}
	got := classifyProbePair(pair, time.Millisecond)
	if got.Route != "relay" || got.AddressFamily != "IPv6" || got.EchoRTT != time.Millisecond {
		t.Fatalf("unexpected route: %+v", got)
	}
}
