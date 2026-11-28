package nat

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"
)

// ProbeOptions configures ICE between two explicitly paired endpoints.
// Servers are supplied by the caller; no discovery service is implied.
type ProbeOptions struct {
	ICEServers []webrtc.ICEServer
	RelayOnly  bool
	// DirectOnly selects the consented desktop transport with no TURN.
	DirectOnly bool
	// LoopbackOnly is for the local test fixtures, not for WAN tests.
	LoopbackOnly bool
	network      transport.Net // optional virtual network for isolated tests
}

// PeerProbe keeps its candidate sockets alive through signaling and echo.
// Callers close it when finished. Its signaling methods are single-use.
type PeerProbe struct {
	pc            *webrtc.PeerConnection
	dc            *webrtc.DataChannel
	key           ProbeKey
	offerer       bool
	id            string
	signalUsed    bool
	answerApplied bool
	opened        chan struct{}
	failed        chan struct{}
	failOnce      sync.Once
	closeOnce     sync.Once
	waiting       atomic.Bool
	inbox         chan []byte
}

// ProbeResult contains only observed paths and an SCTP application round trip.
// This is not video latency and says nothing about throughput or frame rate.
type ProbeResult struct {
	Route           string
	LocalCandidate  string
	RemoteCandidate string
	AddressFamily   string
	EchoRTT         time.Duration
}

// ConfirmedDirect is only meaningful on a successful, current Route() result.
// A label alone, an unknown candidate or either side relaying is not evidence
// on which the sender may release a broker-supplied bandwidth ceiling.
func (r ProbeResult) ConfirmedDirect() bool {
	known := func(k string) bool { return k == "host" || k == "srflx" || k == "prflx" }
	return r.Route == "direct" && known(r.LocalCandidate) && known(r.RemoteCandidate)
}

var errProbeDisconnected = errors.New("diagnostic connection closed or failed")

func newPairedConnection(options ProbeOptions, apiOptions ...func(*webrtc.API)) (*webrtc.PeerConnection, error) {
	if options.RelayOnly && len(options.ICEServers) == 0 {
		return nil, errors.New("relay-only requires a TURN server")
	}
	settings := webrtc.SettingEngine{}
	if options.network != nil {
		settings.SetNet(options.network)
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetSTUNGatherTimeout(4 * time.Second)
	// The answerer can start ICE before the caller has copied the answer.
	// The CLI context caps the whole run; keep ICE alive during that handoff.
	settings.SetICETimeouts(5*time.Second, probeSignalTTL, 2*time.Second)
	if options.LoopbackOnly {
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	} else {
		settings.SetRemoteIPFilter(func(ip net.IP) bool {
			return ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast()
		})
	}
	config := webrtc.Configuration{ICEServers: options.ICEServers}
	if options.RelayOnly {
		config.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	} else {
		// Give a usable direct pair an opportunity to win; this is our policy,
		// not a measured GameViewer timing parameter.
		settings.SetRelayAcceptanceMinWait(900 * time.Millisecond)
	}
	return webrtc.NewAPI(append(apiOptions, webrtc.WithSettingEngine(settings))...).NewPeerConnection(config)
}

func NewPeerProbe(key ProbeKey, offerer bool, options ProbeOptions) (*PeerProbe, error) {
	if _, err := probeAEAD(key); err != nil {
		return nil, err
	}
	pc, err := newPairedConnection(options)
	if err != nil {
		return nil, fmt.Errorf("create diagnostic peer: %w", err)
	}
	negotiated, streamID := true, uint16(0)
	dc, err := pc.CreateDataChannel("opengv-path-check-v1", &webrtc.DataChannelInit{Negotiated: &negotiated, ID: &streamID})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create diagnostic channel: %w", err)
	}
	p := &PeerProbe{pc: pc, dc: dc, key: key, offerer: offerer, opened: make(chan struct{}), failed: make(chan struct{}), inbox: make(chan []byte, 1)}
	dc.OnOpen(func() { close(p.opened) })
	dc.OnClose(p.fail)
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			p.fail()
		}
	})
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		// All messages are fixed-size diagnostic frames. No commands, files,
		// control packets, or arbitrary payloads are accepted.
		if m.IsString || len(m.Data) != 17 {
			return
		}
		copy := append([]byte(nil), m.Data...)
		select {
		case p.inbox <- copy:
		default:
		}
	})
	return p, nil
}

func (p *PeerProbe) fail() { p.failOnce.Do(func() { close(p.failed) }) }

func (p *PeerProbe) Close() { p.closeOnce.Do(func() { p.fail(); _ = p.pc.Close() }) }

func (p *PeerProbe) Offer(ctx context.Context) (string, error) {
	if !p.offerer || p.signalUsed {
		return "", errors.New("offer is unavailable for this probe")
	}
	p.signalUsed = true
	id, err := newProbeID()
	if err != nil {
		return "", err
	}
	p.id = id
	desc, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("create offer: %w", err)
	}
	return p.gather(ctx, desc, "offer")
}

func (p *PeerProbe) Answer(ctx context.Context, offer string) (string, error) {
	if p.offerer || p.signalUsed {
		return "", errors.New("answer is unavailable for this probe")
	}
	s, err := openProbeSignal(p.key, offer, "offer", "", time.Now())
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	p.signalUsed = true
	p.id = s.ID
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: s.SDP}); err != nil {
		return "", errors.New("invalid peer offer")
	}
	desc, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("create answer: %w", err)
	}
	return p.gather(ctx, desc, "answer")
}

func (p *PeerProbe) ApplyAnswer(answer string) error {
	if !p.offerer || p.id == "" || p.answerApplied {
		return errors.New("answer does not match an active offer")
	}
	s, err := openProbeSignal(p.key, answer, "answer", p.id, time.Now())
	if err != nil {
		return err
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: s.SDP}); err != nil {
		return errors.New("invalid peer answer")
	}
	p.answerApplied = true
	return nil
}

func (p *PeerProbe) gather(ctx context.Context, desc webrtc.SessionDescription, kind string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	done := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(desc); err != nil {
		return "", fmt.Errorf("set local description: %w", err)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-p.failed:
		return "", errProbeDisconnected
	case <-done:
	}
	local := p.pc.LocalDescription()
	if local == nil {
		return "", errors.New("local description is missing")
	}
	return sealProbeSignal(p.key, probeSignal{Kind: kind, ID: p.id, At: time.Now().Unix(), SDP: local.SDP})
}

// Verify checks one authenticated data-channel round trip. The offerer
// measures RTT; the answerer verifies the acknowledgment, but does not time it.
// Save the nominated pair before the other peer can finish and close.
func (p *PeerProbe) Verify(ctx context.Context) (ProbeResult, error) {
	if !p.waiting.CompareAndSwap(false, true) {
		return ProbeResult{}, errors.New("verification already started")
	}
	select {
	case <-ctx.Done():
		return ProbeResult{}, ctx.Err()
	case <-p.failed:
		return ProbeResult{}, errProbeDisconnected
	case <-p.opened:
	}
	if p.offerer {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return ProbeResult{}, err
		}
		start := time.Now()
		if err := p.sendProbe(1, nonce); err != nil {
			return ProbeResult{}, err
		}
		if _, err := p.readProbe(ctx, 2, &nonce); err != nil {
			return ProbeResult{}, err
		}
		result, err := p.result(time.Since(start))
		if err != nil {
			return ProbeResult{}, err
		}
		if err := p.sendProbe(3, nonce); err != nil {
			return ProbeResult{}, err
		}
		if err := p.finishAfterAck(ctx); err != nil {
			return ProbeResult{}, err
		}
		return result, nil
	}
	nonce, err := p.readProbe(ctx, 1, nil)
	if err != nil {
		return ProbeResult{}, err
	}
	result, err := p.result(0)
	if err != nil {
		return ProbeResult{}, err
	}
	if err := p.sendProbe(2, nonce); err != nil {
		return ProbeResult{}, err
	}
	if _, err := p.readProbe(ctx, 3, &nonce); err != nil {
		return ProbeResult{}, err
	}
	return result, nil
}

func (p *PeerProbe) sendProbe(kind byte, nonce [16]byte) error {
	var frame [17]byte
	frame[0] = kind
	copy(frame[1:], nonce[:])
	if err := p.dc.Send(frame[:]); err != nil {
		return fmt.Errorf("send diagnostic frame: %w", err)
	}
	return nil
}

func (p *PeerProbe) readProbe(ctx context.Context, kind byte, want *[16]byte) ([16]byte, error) {
	if err := ctx.Err(); err != nil {
		return [16]byte{}, err
	}
	var m []byte
	select {
	case <-ctx.Done():
		return [16]byte{}, ctx.Err()
	case m = <-p.inbox:
	case <-p.failed:
		// SCTP may deliver the last message and then notify us of closure.
		// Still consume that message if it is already queued.
		select {
		case m = <-p.inbox:
		default:
			return [16]byte{}, errProbeDisconnected
		}
	}
	got := [16]byte(m[1:])
	if m[0] != kind || (want != nil && got != *want) {
		return [16]byte{}, errors.New("unexpected diagnostic frame")
	}
	return got, nil
}

func (p *PeerProbe) finishAfterAck(ctx context.Context) error {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for p.dc.BufferedAmount() != 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.failed:
			// Our round trip was already authenticated and complete. The
			// answerer checks delivery of the final acknowledgment itself.
			return nil
		case <-t.C:
		}
	}
	return nil
}

func (p *PeerProbe) result(elapsed time.Duration) (ProbeResult, error) {
	t := p.pc.SCTP().Transport()
	if t.State() != webrtc.DTLSTransportStateConnected {
		return ProbeResult{}, errProbeDisconnected
	}
	pair, err := t.ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return ProbeResult{}, errors.New("no nominated ICE candidate pair")
	}
	return classifyProbePair(pair, elapsed), nil
}

func classifyProbePair(pair *webrtc.ICECandidatePair, elapsed time.Duration) ProbeResult {
	local, remote := pair.Local, pair.Remote
	fam := "unknown"
	a, ae := netip.ParseAddr(local.Address)
	b, be := netip.ParseAddr(remote.Address)
	if ae == nil && be == nil {
		a, b = a.Unmap(), b.Unmap()
		switch {
		case a.Is4() && b.Is4():
			fam = "IPv4"
		case a.Is6() && b.Is6():
			fam = "IPv6"
		default:
			fam = "mixed"
		}
	}
	route := "direct"
	if local.Typ == webrtc.ICECandidateTypeRelay || remote.Typ == webrtc.ICECandidateTypeRelay {
		route = "relay"
	}
	return ProbeResult{Route: route, LocalCandidate: local.Typ.String(), RemoteCandidate: remote.Typ.String(), AddressFamily: fam, EchoRTT: elapsed}
}

// ParseProbeKey accepts hex; FormatProbeKey is intended for a protected
// one-time handoff only, not for ordinary logs or command-line arguments.
func FormatProbeKey(key ProbeKey) string {
	const chars = "0123456789abcdef"
	var out [64]byte
	for i, b := range key {
		out[i*2] = chars[b>>4]
		out[i*2+1] = chars[b&15]
	}
	return string(out[:])
}
