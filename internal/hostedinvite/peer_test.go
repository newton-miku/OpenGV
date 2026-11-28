package hostedinvite

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"golang.org/x/net/websocket"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

// Packetization fixture, not a screen capture. The browser QA fixture separately
// decodes a complete synthetic image; here we compare bytes at the RTP receiver.
var sampleIDR = []byte{0, 0, 0, 1, 0x67, 0x42, 0xc0, 0x1e, 0xab, 0xcc, 0, 0, 0, 1, 0x68, 0xce, 0x12, 0, 0, 1, 0x65, 0x88, 0x77, 0x66, 0x55}

type memoryMedia struct {
	closed, active atomic.Bool
	requests       atomic.Int32
	events         chan proto.InputEvent
	idr            chan struct{}
}

func newMemoryMedia() *memoryMedia {
	return &memoryMedia{events: make(chan proto.InputEvent, 16), idr: make(chan struct{}, 16)}
}
func (*memoryMedia) Info() webnative.Info { return webnative.Info{Width: 128, Height: 96, FPS: 10} }
func (m *memoryMedia) Pump(ctx context.Context, cb func(bool, []byte) error) error {
	m.active.Store(true)
	defer m.active.Store(false)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		if e := cb(true, sampleIDR); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.idr:
		case <-t.C:
		}
	}
}
func (m *memoryMedia) Input(e proto.InputEvent) error {
	if m.closed.Load() {
		return errors.New("synthetic native socket closed")
	}
	m.events <- e
	return nil
}
func (m *memoryMedia) RequestKeyframe() error {
	m.requests.Add(1)
	select {
	case m.idr <- struct{}{}:
	default:
	}
	return nil
}
func (m *memoryMedia) Close() { m.closed.Store(true) }

type simulatedBroker struct {
	inviteDone   <-chan struct{}
	ws           *websocket.Conn
	cancel       context.CancelFunc
	events       chan Event
	finished     chan struct{}
	err          error
	room, ticket string
	key          []byte
}

func receiveWithin[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(8 * time.Second):
		t.Fatal("synthetic fixture phase timed out")
	}
	var zero T
	return zero
}
func startBroker(t *testing.T, acquire Acquire) *simulatedBroker {
	t.Helper()
	t.Setenv("OGV_INVITE_HOST_KEY", "")
	socket := make(chan *websocket.Conn, 1)
	quit := make(chan struct{})
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) { socket <- ws; <-quit }))
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		srv.Close()
		t.Fatal("fixture did not bind literal loopback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	b := &simulatedBroker{events: make(chan Event, 16), finished: make(chan struct{}), cancel: cancel, room: fixtureRoom, ticket: fixtureTicket}
	go func() {
		defer close(b.finished)
		b.err = Run(ctx, Config{fixtureBase, "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/host"}, acquire, func(e Event) { b.events <- e })
	}()
	t.Cleanup(func() {
		cancel()
		close(quit)
		srv.Close()
		select {
		case <-b.finished:
		case <-time.After(8 * time.Second):
			t.Error("Run failed to release mock native and WS")
		}
	})
	b.ws = receiveWithin(t, socket)
	if e := receiveWithin(t, b.events); e.State != "creating" || e.URL != "" {
		t.Fatal("invalid first event")
	}
	b.next(t, "create")
	return b
}
func (b *simulatedBroker) next(t *testing.T, kind string) object {
	t.Helper()
	var raw []byte
	_ = b.ws.SetReadDeadline(time.Now().Add(8 * time.Second))
	if e := textFrame.Receive(b.ws, &raw); e != nil {
		t.Fatal("test broker failed to receive expected text message")
	}
	m, e := parseObject(raw, 4)
	if e != nil || m.str("type") != kind {
		t.Fatalf("expected message kind %s; received %s", kind, m.str("type"))
	}
	return m
}
func (b *simulatedBroker) send(t *testing.T, obj any) {
	t.Helper()
	_ = b.ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if e := websocket.JSON.Send(b.ws, obj); e != nil {
		t.Fatal("synthetic broker could not send")
	}
}
func (b *simulatedBroker) created(t *testing.T, ttl int) {
	t.Helper()
	before := time.Now()
	b.send(t, map[string]any{"type": "created", "room": b.room, "ticket": b.ticket, "ttl": ttl})
	v := receiveWithin(t, b.events)
	b.inviteDone = v.Done
	if v.Done == nil {
		t.Fatal("missing round cancellation notification")
	}
	select {
	case <-v.Done:
		t.Fatal("newly issued invitation reports a cancelled round")
	default:
	}
	span := time.Duration(ttl) * time.Second
	if v.ExpiresAt.Before(before.Add(span)) || v.ExpiresAt.After(time.Now().Add(span)) {
		t.Fatal("invitation deadline does not match the validated broker TTL")
	}
	if v.State != "invited" || v.Message != "" || !strings.HasPrefix(v.URL, fixtureBase+"#") {
		t.Fatal("unexpected invitation event")
	}
	q, e := url.ParseQuery(strings.TrimPrefix(v.URL, fixtureBase+"#"))
	var ok bool
	b.key, ok = tokenBytes(q.Get("k"), 32)
	if e != nil || len(q) != 3 || !ok || q.Get("r") != b.room || q.Get("t") != b.ticket || q.Get("k") == b.ticket {
		t.Fatal("invalid separated invitation secrets")
	}
}
func (b *simulatedBroker) joined(t *testing.T) {
	t.Helper()
	b.send(t, map[string]string{"type": "joined", "proof": rawURL.EncodeToString(mac(b.key, "join", b.room, ""))})
}
func (b *simulatedBroker) ended(t *testing.T, why string, err error) {
	t.Helper()
	receiveWithin(t, b.finished)
	if b.err != err {
		t.Fatalf("unexpected public result: %v", b.err)
	}
	e := receiveWithin(t, b.events)
	if b.inviteDone != nil {
		select {
		case <-b.inviteDone:
		default:
			t.Fatal("terminated round still advertises a usable invite")
		}
	}
	if e.State != "closed" || e.Message != why || e.URL != "" || e.Done != nil || !e.ExpiresAt.IsZero() {
		t.Fatal("unexpected terminal status or secret exposure")
	}
}

func TestInvalidJoinOrSocketCannotStartNative(t *testing.T) {
	for _, which := range []string{"bad-proof", "premature-approval", "binary", "expired"} {
		t.Run(which, func(t *testing.T) {
			var called atomic.Bool
			b := startBroker(t, func(context.Context, func()) (Media, error) { called.Store(true); return nil, nil })
			ttl := 300
			if which == "expired" {
				ttl = 1
			}
			b.created(t, ttl)
			why, e := "invalid", errInvalid
			switch which {
			case "bad-proof":
				b.send(t, map[string]string{"type": "joined", "proof": fixtureTicket})
			case "premature-approval":
				b.send(t, map[string]any{"type": "approved", "iceServers": []any{}})
			case "binary":
				if websocket.Message.Send(b.ws, []byte(`{"type":"pong"}`)) != nil {
					t.Fatal("fixture could not send binary")
				}
			case "expired":
				why, e = "expired", errExpired
			}
			b.ended(t, why, e)
			if called.Load() {
				t.Fatal("unproved join invoked native acquisition")
			}
		})
	}
}

func TestApprovalRequiresObservedWaitAndCancellationUnblocks(t *testing.T) {
	t.Run("missing-wait", func(t *testing.T) {
		m := newMemoryMedia()
		b := startBroker(t, func(context.Context, func()) (Media, error) { return m, nil })
		b.created(t, 300)
		b.joined(t)
		b.ended(t, "denied", errDenied)
		if !m.closed.Load() || m.active.Load() {
			t.Fatal("uncertain admission retained native media")
		}
	})
	for _, s := range []string{"denied", "remote-end", "local-revoke", "socket-close"} {
		t.Run(s, func(t *testing.T) {
			deny := make(chan struct{})
			done := make(chan struct{})
			b := startBroker(t, func(ctx context.Context, wait func()) (Media, error) {
				defer close(done)
				wait()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-deny:
					return nil, errors.New("fixture private detail not for UI")
				}
			})
			b.created(t, 300)
			b.joined(t)
			if v := receiveWithin(t, b.events); v.State != "waiting" || v.URL != "" {
				t.Fatal("missing real pending state")
			}
			switch s {
			case "denied":
				close(deny)
				b.ended(t, "denied", errDenied)
			case "remote-end":
				b.send(t, map[string]string{"type": "end", "reason": "closed"})
				b.ended(t, "closed", nil)
			case "local-revoke":
				b.cancel()
				b.ended(t, "closed", nil)
			case "socket-close":
				_ = b.ws.Close()
				b.ended(t, "signal", errSignal)
			}
			receiveWithin(t, done)
		})
	}
}

func TestMACCheckedBeforeUsingOrAnsweringOffer(t *testing.T) {
	m := newMemoryMedia()
	b := startBroker(t, func(_ context.Context, w func()) (Media, error) { w(); return m, nil })
	b.created(t, 300)
	b.joined(t)
	receiveWithin(t, b.events)
	b.next(t, "approve")
	b.send(t, map[string]any{"type": "approved", "iceServers": []any{}})
	b.send(t, map[string]string{"type": "offer", "sdp": chromeShape(), "mac": fixtureTicket})
	b.ended(t, "invalid", errInvalid)
	if !m.closed.Load() || m.active.Load() {
		t.Fatal("failed offer retained capture lease")
	}
	if e := b.next(t, "end"); e.str("reason") != "invalid" {
		t.Fatal("failed signed offer was answered")
	}
}

func TestRejectedDataChannelOptions(t *testing.T) {
	// No SDP and no ICE gathering: use Pion only to construct actual channel
	// option objects (rather than reimplement the input-validation predicate).
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(rtcSettings(true))).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal("fixture peer unavailable")
	}
	defer pc.GracefulClose()
	yes, no := true, false
	var id uint16 = 16
	var retries uint16 = 0
	var lifetime uint16 = 120
	proto := "unexpected"
	cases := []struct {
		label string
		init  *webrtc.DataChannelInit
	}{
		{"other", nil},
		{"ogv-input-v1", &webrtc.DataChannelInit{Ordered: &no}},
		{"ogv-input-v1", &webrtc.DataChannelInit{Protocol: &proto}},
		{"ogv-input-v1", &webrtc.DataChannelInit{MaxPacketLifeTime: &lifetime}},
		{"ogv-input-v1", &webrtc.DataChannelInit{MaxRetransmits: &retries}},
		{"ogv-input-v1", &webrtc.DataChannelInit{Negotiated: &yes, ID: &id}},
	}
	for _, tc := range cases {
		dc, err := pc.CreateDataChannel(tc.label, tc.init)
		if err != nil {
			t.Fatal("fixture setup failed")
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		p := &peerConn{ctx: ctx, cancel: cancel}
		p.dataChannel(dc)
		if context.Cause(ctx) != errInvalid {
			cancel(errClosed)
			t.Fatal("unexpected data-channel capability accepted")
		}
	}
}

func TestUnboundTrackCannotAuthorizeInput(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "fixture-video", "fixture-stream")
	if err != nil {
		t.Fatal("fixture track unavailable")
	}
	ctx := context.Background()
	var n atomic.Int32
	g := &inputGate{ctx: ctx, send: func(proto.InputEvent) error { n.Add(1); return nil }}
	p := peerConn{ctx: ctx, gate: g, track: &measuredTrack{TrackLocalStaticSample: track}, first: make(chan struct{}), duration: 100 * time.Millisecond}
	p.live.Store(true)
	if p.frame(true, sampleIDR) != nil || p.published || g.video || p.track.packets.Load() != 0 {
		t.Fatal("unbound WriteSample was miscounted as IDR transmission")
	}
	if g.message(true, []byte(enable)) != nil || g.message(true, []byte(keyDown)) != nil || n.Load() != 0 {
		t.Fatal("input enabled without a positive RTP write")
	}
}

func TestAuthorizedLoopbackSendsActualAnnexBAndReleasesHeldInput(t *testing.T) {
	// The fixture processes only completed SDP, restricts *both* ICE agents to
	// 127.0.0.1/UDP4, enables no resolver/STUN/TURN, and emits no connection details.
	m := newMemoryMedia()
	permit := make(chan struct{})
	b := startBroker(t, func(ctx context.Context, w func()) (Media, error) {
		w()
		select {
		case <-permit:
			return m, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	b.created(t, 300)
	b.joined(t)
	if receiveWithin(t, b.events).State != "waiting" || m.active.Load() {
		t.Fatal("capture started before test owner granted permission")
	}
	close(permit)
	b.next(t, "approve")
	b.send(t, map[string]any{"type": "approved", "iceServers": []any{}})
	engine := new(webrtc.MediaEngine)
	c := webrtc.RTPCodecParameters{PayloadType: 97, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}}}
	if engine.RegisterCodec(c, webrtc.RTPCodecTypeVideo) != nil {
		t.Fatal("fixture codec unavailable")
	}
	s := rtcSettings(true)
	pc, e := webrtc.NewAPI(webrtc.WithSettingEngine(s), webrtc.WithMediaEngine(engine)).NewPeerConnection(webrtc.Configuration{RTPHeaderEncryptionPolicy: webrtc.RTPHeaderEncryptionPolicyDisable, BundlePolicy: webrtc.BundlePolicyMaxBundle})
	if e != nil {
		t.Fatal("fixture peer unavailable")
	}
	defer pc.GracefulClose()
	if _, e = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); e != nil {
		t.Fatal("fixture recvonly transceiver unavailable")
	}
	dc, e := pc.CreateDataChannel("ogv-input-v1", nil)
	if e != nil {
		t.Fatal("fixture input channel creation failed")
	}
	opened := make(chan struct{})
	dc.OnOpen(func() { close(opened) })
	sample := make(chan webrtc.SSRC, 1)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, er := track.ReadRTP()
			if er != nil {
				return
			}
			if bytes.Equal(pkt.Payload, []byte{0x65, 0x88, 0x77, 0x66, 0x55}) {
				sample <- track.SSRC()
				return
			}
		}
	})
	off, e := pc.CreateOffer(nil)
	if e != nil {
		t.Fatal("fixture could not offer")
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if pc.SetLocalDescription(off) != nil {
		t.Fatal("fixture local description failed")
	}
	receiveWithin(t, gathered)
	d := pc.LocalDescription()
	if d == nil {
		t.Fatal("fixture missing gathered description")
	}
	// Pion models component 2 even when rtcp-mux is required. Build this test
	// offer with just the browser-like component 1, then always sign that exact
	// fixture text. Production never modifies received or generated SDP.
	lines := strings.Split(d.SDP, "\r\n")
	lines = slices.DeleteFunc(lines, func(l string) bool {
		v, ok := strings.CutPrefix(l, "a=candidate:")
		if !ok {
			return false
		}
		f := strings.Fields(v)
		if len(f) < 8 || f[4] != "127.0.0.1" {
			t.Fatal("fixture advertised non-loopback candidate")
		}
		return f[1] == "2"
	})
	offer := strings.Join(lines, "\r\n")
	b.send(t, map[string]string{"type": "offer", "sdp": offer, "mac": rawURL.EncodeToString(mac(b.key, "offer", b.room, offer))})
	ans := b.next(t, "answer")
	expected, selectErr := parseOffer(offer, streamProfile{0x42, 0xc0, 0x1e}, m.Info())
	if selectErr != nil || !verify(b.key, "answer", b.room, ans.str("sdp"), ans.str("mac")) || !answerOK(ans.str("sdp"), expected) {
		t.Fatal("answer signature or single codec changed")
	}
	if pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans.str("sdp")}) != nil {
		t.Fatal("test receiver rejected signed answer")
	}
	receiveWithin(t, opened)
	src := receiveWithin(t, sample)
	if receiveWithin(t, b.events).State != "connected" {
		t.Fatal("no connected+first written IDR status")
	}
	if dc.SendText(keyDown) != nil || dc.SendText(enable) != nil || dc.SendText(keyDown) != nil {
		t.Fatal("fixture input write failed")
	}
	if ev := receiveWithin(t, m.events); ev.Type != proto.InKey || ev.P3 != 1 {
		t.Fatal("wrong native down")
	}
	if dc.SendText(disable) != nil {
		t.Fatal("disable failed")
	}
	if ev := receiveWithin(t, m.events); ev.P3 != 0 {
		t.Fatal("blur did not release held key")
	}
	// Exercise both negotiated feedback types from a real authorized receiver.
	// The sender rate-limits requests, so retry over bounded local intervals.
	for _, feedback := range []rtcp.Packet{
		&rtcp.PictureLossIndication{MediaSSRC: uint32(src)},
		&rtcp.FullIntraRequest{FIR: []rtcp.FIREntry{{SSRC: uint32(src), SequenceNumber: 1}}},
	} {
		func() {
			before := m.requests.Load()
			tick := time.NewTicker(120 * time.Millisecond)
			defer tick.Stop()
			limit := time.NewTimer(3 * time.Second)
			defer limit.Stop()
			for m.requests.Load() == before {
				select {
				case <-limit.C:
					t.Fatalf("negotiated RTCP %T never reached native source", feedback)
				case <-tick.C:
					if pc.WriteRTCP([]rtcp.Packet{feedback}) != nil {
						t.Fatal("fixture RTCP feedback write failed")
					}
				}
			}
		}()
	}
	if dc.SendText(enable) != nil || dc.SendText(keyDown) != nil {
		t.Fatal("fixture enable failed")
	}
	if ev := receiveWithin(t, m.events); ev.P3 != 1 {
		t.Fatal("missing second held key")
	}
	if _, e = pc.CreateDataChannel("not-allowed", nil); e != nil {
		t.Fatal("could not exercise extra-channel refusal")
	}
	b.ended(t, "invalid", errInvalid)
	if ev := receiveWithin(t, m.events); ev.Type != proto.InKey || ev.P3 != 0 {
		t.Fatal("extra-channel error stranded held input")
	}
	if m.active.Load() || !m.closed.Load() {
		t.Fatal("Run returned while an authorized resource still active")
	}
}
