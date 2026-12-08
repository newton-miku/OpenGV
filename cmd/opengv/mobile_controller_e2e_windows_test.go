package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
	"time"

	"opengv/internal/codec"
	"opengv/internal/mobilelive"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// These are two access units from our generated 160x96 checkerboard/stripe
// clip (prior controller probe): AUD+SPS+PPS+IDR and its first P-frame.
// Test data only; no encoder library, download, display capture or Android
// decoder is used. Rendered below models an explicit external callback.
const mobileWireIDR = "AAAAAQkQAAAAAWdCwAvaCjbARAAAAwAEAAADAPA8UKqAAAAAAWjOA7yAAAABZYiEOiYoAAtcSYOAAIgYAA4qwJigACIGRMUAARAyJigACIGRMUAARAyJigACIGRMUAARAyJigACIGRMUAARAyXWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxXWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxXWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxXWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxXWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxWDgACIGAAIc8Vg4AAiBgACHPFYOAAIgYAAhzxg=="
const mobileWireDelta = "AAAAAQkwAAABQZoisBAfjIoAAkiRQABJEigACSJFAAEkSKAAI70UAAR3ooAAjvRQABHeigACO9FAAEd6KAAI70UAAR3ooAAkiRQABJEigACSJFAAEkT/////9fPxPz8T8/E/PxPz8TA="

// Observe actual DataChannel reads without replacing any packet or transport.
// Entering the NEXT video read proves Run finished ingesting the preceding
// fragment. This lets the test force media-before-receipt without sleeps.
type mobileWireFragment struct{ id, index, count uint16 }

type mobileWireProbe struct {
	*nat.DesktopPeer
	audio chan []byte
	video chan mobileWireFragment
	last  mobileWireFragment // used by the sole video reader
}

func (p *mobileWireProbe) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	if p.last.count != 0 {
		select {
		case p.video <- p.last:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	b, err := p.DesktopPeer.ReadVideoFragment(ctx)
	p.last = mobileWireFragment{}
	if err == nil && len(b) >= 10 {
		p.last = mobileWireFragment{binary.LittleEndian.Uint16(b[2:]), binary.LittleEndian.Uint16(b[4:]), binary.LittleEndian.Uint16(b[6:])}
	}
	return b, err
}

func (p *mobileWireProbe) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	b, err := p.DesktopPeer.ReadAudioPacket(ctx)
	if err == nil {
		select {
		case p.audio <- bytes.Clone(b):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return b, err
}

// All waits have a named, local deadline as well as the suite-wide ceiling.
func mobileWireTake[T any](t *testing.T, ctx context.Context, name string, ch <-chan T) (T, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case v, ok := <-ch:
		return v, ok
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", name, ctx.Err())
		var zero T
		return zero, false
	}
}

func mobileWireUntil(t *testing.T, ctx context.Context, name string, check func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !check() {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", name, ctx.Err())
		}
	}
}

// Windows host protocol up through reportEncoder, without instantiating host
// capture/input/Win32. Non-primary at index zero detects a hard-coded choice.
func mobileWireHandshake(ctx context.Context, host *nat.DesktopPeer) error {
	if err := host.WriteControl(ctx, proto.CtrlHostInfo, proto.Blob([]byte("fixture host"))); err != nil {
		return err
	}
	displays := []proto.DisplayDesc{{ID: 41, Name: "Left", Width: 160, Height: 96}, {ID: 73, Name: "Main", Primary: 1, Width: 160, Height: 96}}
	if err := host.WriteControl(ctx, proto.CtrlDisplayList, proto.DisplayList(displays)); err != nil {
		return err
	}
	m, err := host.ReadControl(ctx)
	if err != nil {
		return err
	}
	if m.Type != proto.CtrlSelectDisplay || !bytes.Equal(m.Payload, proto.U32(1)) {
		return fmt.Errorf("expected primary display index 1, got type=%d payload=%x", m.Type, m.Payload)
	}
	info := proto.ServerInfo{Width: 160, Height: 96, FPS: 30, BitrateKbps: 8000}
	if err := host.WriteControl(ctx, proto.CtrlServerInfo, info.Marshal()); err != nil {
		return err
	}
	return host.WriteControl(ctx, proto.CtrlVideoCodecData, proto.Blob(nil))
}

// setup only uses loopback ICE host candidates and a local admission callback.
// It intentionally does not exercise the broker, account credentials or TURN.
type mobileWireFixture struct {
	ctx    context.Context
	host   *nat.DesktopPeer
	probe  *mobileWireProbe
	s      *mobilelive.Session
	events chan nat.DesktopMessage
	done   chan struct{}
	runErr error // only read after done closes
}

func mobileWirePeers(t *testing.T, ctx context.Context) (controller, host *nat.DesktopPeer) {
	t.Helper()
	key, err := nat.GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	peer := func(controller bool) *nat.DesktopPeer {
		p, err := nat.NewDesktopPeer(key, controller, nat.ProbeOptions{LoopbackOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	controller, host = peer(true), peer(false)
	offer, err := controller.Offer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := host.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.ApplyAnswer(answer); err != nil {
		t.Fatal(err)
	}
	if err := controller.WriteControl(ctx, proto.CtrlInputEvent, (proto.InputEvent{Type: proto.InKey, P1: 119, P3: 1}).Marshal()); !errors.Is(err, nat.ErrDesktopNotAdmitted) {
		t.Fatalf("pre-grant input: %v", err)
	}
	result := make(chan error, 1)
	authorized := false // synchronized by result, never shared with the media loop
	go func() { result <- host.Grant(ctx, func(context.Context) error { authorized = true; return nil }) }()
	if err := controller.WaitGrant(ctx); err != nil {
		t.Fatal(err)
	}
	if err, _ := mobileWireTake(t, ctx, "host grant", result); err != nil || !authorized {
		t.Fatalf("host grant callback=%v err=%v", authorized, err)
	}
	route, err := controller.Route()
	if err != nil || !route.ConfirmedDirect() || route.LocalCandidate != "host" || route.RemoteCandidate != "host" {
		t.Fatalf("expected loopback host candidate pair; route=%+v err=%v", route, err)
	}
	return controller, host
}

func mobileWireSetup(t *testing.T) *mobileWireFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	t.Cleanup(cancel)
	controller, host := mobileWirePeers(t, ctx)
	result := make(chan error, 1)
	probe := &mobileWireProbe{DesktopPeer: controller, audio: make(chan []byte, 1), video: make(chan mobileWireFragment, 16)}
	go func() { result <- mobileWireHandshake(ctx, host) }()
	s, err := mobilelive.Open(ctx, probe)
	if err != nil {
		t.Fatal(err)
	}
	if err, _ := mobileWireTake(t, ctx, "host handshake", result); err != nil {
		t.Fatal(err)
	}
	f := &mobileWireFixture{ctx: ctx, host: host, probe: probe, s: s, events: make(chan nat.DesktopMessage, 64), done: make(chan struct{})}
	go func() { defer close(f.done); f.runErr = s.Run(ctx) }()
	hostDone := make(chan struct{})
	go func() {
		defer close(hostDone)
		defer close(f.events)
		for {
			m, err := host.ReadControl(ctx)
			if err != nil {
				return
			}
			if m.Type == proto.CtrlPing {
				if err := host.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
					return
				}
				continue
			}
			select {
			case f.events <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		controller.Close()
		host.Close()
		for _, ch := range []<-chan struct{}{f.done, hostDone} {
			mobileWireTake(t, context.Background(), "loopback worker cleanup", ch)
		}
	})
	return f
}

func (f *mobileWireFixture) au(t *testing.T, id uint16, data []byte) int {
	t.Helper()
	if err := f.host.WriteVideoFrame(f.ctx, id, data); err != nil {
		t.Fatal(err)
	}
	seen := map[uint16]bool{}
	for {
		x, ok := mobileWireTake(t, f.ctx, "ingested fragment", f.probe.video)
		if !ok || x.id != id || x.index >= x.count || seen[x.index] {
			t.Fatalf("bad fragment for AU %d: %+v", id, x)
		}
		seen[x.index] = true
		if len(seen) == int(x.count) {
			return len(seen)
		}
	}
}

func (f *mobileWireFixture) nextEvent(t *testing.T) (nat.DesktopMessage, bool) {
	t.Helper()
	for {
		m, ok := mobileWireTake(t, f.ctx, "controller wire message/close", f.events)
		if !ok || m.Type != proto.CtrlKeyframe {
			return m, ok
		}
	}
}

func (f *mobileWireFixture) expectKey(t *testing.T, vk, down int32) {
	t.Helper()
	m, ok := f.nextEvent(t)
	want := (proto.InputEvent{Type: proto.InKey, P1: vk, P3: down}).Marshal()
	if !ok || m.Type != proto.CtrlInputEvent || !bytes.Equal(m.Payload, want) {
		t.Fatalf("wire key %d/%d: open=%v type=%d payload=%x", vk, down, ok, m.Type, m.Payload)
	}
}

func (f *mobileWireFixture) deny(t *testing.T, epoch int64) {
	t.Helper()
	if f.s.SetInput(epoch, true) || f.s.Input(epoch, "key", 119, 1) || f.s.State().InputEnabled {
		t.Fatal("input enabled before current display presentation")
	}
}

func (f *mobileWireFixture) frame(t *testing.T, data []byte, key bool) *mobilelive.Frame {
	t.Helper()
	v := f.s.NextFrame()
	if v == nil || v.Epoch <= 0 || v.TimeUs <= 0 || v.Width != 160 || v.Height != 96 || v.Key != key || !bytes.Equal(v.Data, data) {
		t.Fatalf("expected exact %d-byte AU key=%v on the current stream", len(data), key)
	}
	if key {
		for kind, csd := range map[byte][]byte{7: v.SPS, 8: v.PPS} {
			if len(csd) <= 5 || !bytes.HasPrefix(csd, []byte{0, 0, 0, 1}) || csd[4]&31 != kind || !bytes.Contains(data, csd[4:]) {
				t.Fatalf("bad CSD NAL %d", kind)
			}
		}
	}
	return v
}

func TestM1MobileControllerHandshakeDeadline(t *testing.T) {
	parent, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	controller, host := mobileWirePeers(t, parent)
	ctx, stop := context.WithTimeout(parent, 250*time.Millisecond)
	defer stop()
	// A real, admitted host goes silent after the first valid setup message.
	if err := host.WriteControl(ctx, proto.CtrlHostInfo, proto.Blob([]byte("waiting for display list"))); err != nil {
		t.Fatal(err)
	}
	s, err := mobilelive.Open(ctx, controller)
	if s != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("incomplete real handshake returned a usable session or wrong error: %v", err)
	}
	select {
	case <-controller.Done():
	default:
		t.Fatal("failed Open leaked its admitted transport")
	}
	mobileWireTake(t, parent, "peer closure after setup timeout", host.Done())
}

func TestM1MobileControllerDesktopWire(t *testing.T) {
	idr, err := base64.StdEncoding.DecodeString(mobileWireIDR)
	if err != nil {
		t.Fatal(err)
	}
	delta, err := base64.StdEncoding.DecodeString(mobileWireDelta)
	if err != nil {
		t.Fatal(err)
	}
	// Legal filler_data NAL (0xff bytes + rbsp_stop_one_bit) forces real v1
	// fragmentation and distinguishes the new IDR from stale pre-switch data.
	large := append(bytes.Clone(idr), 0, 0, 1, 12)
	large = append(large, bytes.Repeat([]byte{0xff}, 1400)...)
	large = append(large, 0x80)
	for _, mode := range []string{"switch", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			f := mobileWireSetup(t)
			s, state := f.s, f.s.State()
			e := state.Epoch
			if e <= 0 || state.ActiveDisplay != 1 || len(state.Displays) != 2 || state.Presented || state.InputEnabled || state.SwitchSupported {
				t.Fatalf("unexpected handshake state: %+v", state)
			}
			f.deny(t, e)
			if err := f.host.WriteControl(f.ctx, proto.CtrlPeerInfo, proto.Blob([]byte(`{"displaySwitchV1":true}`))); err != nil {
				t.Fatal(err)
			}
			mobileWireUntil(t, f.ctx, "displaySwitchV1", func() bool { return s.State().SwitchSupported })
			payload := codec.NewEncoder().EncodePacket(make([]int16, 2*codec.BlockSamples))
			audio := append(make([]byte, 6), payload...)
			binary.LittleEndian.PutUint16(audio, proto.AudioMagic)
			binary.LittleEndian.PutUint16(audio[2:], 7)
			binary.LittleEndian.PutUint16(audio[4:], uint16(len(payload)))
			if err := f.host.WriteAudioPacket(f.ctx, audio); err != nil {
				t.Fatal(err)
			}
			if got, ok := mobileWireTake(t, f.ctx, "mobile ADPCM drain", f.probe.audio); !ok || !bytes.Equal(got, audio) {
				t.Fatal("real audio DataChannel did not deliver the host packet")
			}
			f.au(t, 65532, delta)
			if s.NextFrame() != nil || s.Rendered(e, 1) {
				t.Fatal("dependent AU or fabricated receipt started a cold decoder")
			}
			if m, ok := mobileWireTake(t, f.ctx, "real keyframe request", f.events); !ok || m.Type != proto.CtrlKeyframe {
				t.Fatalf("expected keyframe request before input; got type=%d", m.Type)
			}
			if n := f.au(t, 65533, large); n < 2 {
				t.Fatal("fixture did not traverse v1 fragment assembly")
			}
			first := f.frame(t, large, true)
			if first.Epoch != e || s.Rendered(e, first.TimeUs) || s.Submitted(e, first.TimeUs+1) || !s.Submitted(e, first.TimeUs) {
				t.Fatal("invalid submit/present receipt correlation")
			}
			f.deny(t, e)
			if !s.Rendered(e, first.TimeUs) || s.Rendered(e, first.TimeUs) || !s.State().Presented || s.Input(e, "key", 119, 1) || s.State().InputEnabled {
				t.Fatal("presentation did not retain the manual input gate")
			}
			f.au(t, 65534, delta)
			v := f.frame(t, delta, false)
			if v.TimeUs <= first.TimeUs || !s.Submitted(e, v.TimeUs) || !s.Rendered(e, v.TimeUs) {
				t.Fatal("dependent AU was not correlated to its own time")
			}
			if !s.SetInput(e, true) || !s.Input(e, "key", 65, 1) {
				t.Fatal("manual input did not arm on a presented stream")
			}
			f.expectKey(t, 65, 1)
			start := make(chan struct{})
			additional, boundary := make(chan bool, 1), make(chan bool, 1)
			go func() { <-start; additional <- s.Input(e, "key", 66, 1) }()
			go func() {
				<-start
				if mode == "switch" {
					boundary <- s.SwitchDisplay(e, 0)
				} else {
					s.Close()
					boundary <- true
				}
			}()
			close(start)
			accepted, _ := mobileWireTake(t, f.ctx, "racing second key", additional)
			if ok, _ := mobileWireTake(t, f.ctx, "switch or graceful close", boundary); !ok {
				t.Fatal("display change was rejected")
			}
			req := f.balanced(t, mode, accepted)
			if mode == "disconnect" {
				mobileWireTake(t, f.ctx, "Run exit", f.done)
				if !errors.Is(f.runErr, context.Canceled) {
					t.Fatalf("graceful Run termination: %v", f.runErr)
				}
				if s.State().Epoch != 0 || s.NextFrame() != nil || s.Input(e, "key", 119, 1) || s.Rendered(e, v.TimeUs) {
					t.Fatal("closed session accepted callbacks or input")
				}
				return
			}
			state = s.State()
			if state.ActiveDisplay != 1 || state.Epoch == e || state.Presented || state.InputEnabled || s.Rendered(e, v.TimeUs) || s.Input(e, "key", 119, 1) {
				t.Fatalf("old display still authorized: %+v", state)
			}
			f.deny(t, state.Epoch)
			f.au(t, 65535, idr) // old boundary, despite being a perfectly valid IDR
			f.au(t, 0, large)   // eligible wraparound IDR, delivered BEFORE receipt
			if s.NextFrame() != nil || s.State().ActiveDisplay != 1 {
				t.Fatal("unordered video committed a switch without its ordered receipt")
			}
			reply := proto.DisplaySwitchResult{ID: req.ID, Index: req.Index, Status: proto.DisplaySwitchApplied, Width: 160, Height: 96, FirstFrame: 0}
			if err := f.host.WriteControl(f.ctx, proto.CtrlDisplaySwitched, reply.Marshal()); err != nil {
				t.Fatal(err)
			}
			var next *mobilelive.Frame
			mobileWireUntil(t, f.ctx, "eligible staged IDR", func() bool { next = s.NextFrame(); return next != nil })
			if !next.Key || !bytes.Equal(next.Data, large) || next.Epoch != state.Epoch || !s.Submitted(next.Epoch, next.TimeUs) || s.State().ActiveDisplay != 1 {
				t.Fatal("receipt selected stale media or prematurely committed the display")
			}
			f.deny(t, next.Epoch)
			if !s.Rendered(next.Epoch, next.TimeUs) || s.State().ActiveDisplay != 0 || s.Input(next.Epoch, "key", 119, 1) || !s.SetInput(next.Epoch, true) || !s.Input(next.Epoch, "key", 67, 1) {
				t.Fatal("switch did not require presentation and a new manual enable")
			}
			f.expectKey(t, 67, 1)
			if !s.SetInput(next.Epoch, false) {
				t.Fatal("failed to disable new display input")
			}
			f.expectKey(t, 67, 0)
			s.Close()
			mobileWireTake(t, f.ctx, "Run exit after switch", f.done)
			if !errors.Is(f.runErr, context.Canceled) {
				t.Fatalf("Run termination after switch: %v", f.runErr)
			}
		})
	}
}

// Do not infer remote delivery from Input or Close returning: consume exact
// host-side v1 controls until the switch request or the actual link closure.
func (f *mobileWireFixture) balanced(t *testing.T, mode string, accepted bool) proto.DisplaySwitchRequest {
	t.Helper()
	held := map[int32]bool{65: true}
	second := false
	for {
		m, open := f.nextEvent(t)
		if !open || m.Type == proto.CtrlDisplaySwitch {
			if open != (mode == "switch") || len(held) != 0 || second != accepted {
				t.Fatalf("unbalanced %s boundary: open=%v held=%v second=%v accepted=%v", mode, open, held, second, accepted)
			}
			if open {
				r, err := proto.ParseDisplaySwitchRequest(m.Payload)
				if err != nil || r.ID == 0 || r.Index != 0 {
					t.Fatalf("unexpected switch request %+v: %v", r, err)
				}
				return r
			}
			return proto.DisplaySwitchRequest{}
		}
		e, err := proto.ParseInputEvent(m.Payload)
		if err != nil || m.Type != proto.CtrlInputEvent || e.Type != proto.InKey || e.P2 != 0 || e.P4 != 0 {
			t.Fatalf("unexpected wire event: type=%d payload=%x: %v", m.Type, m.Payload, err)
		}
		switch {
		case e.P3 == 1 && e.P1 == 66 && !second && accepted:
			held[66], second = true, true
		case e.P3 == 0 && held[e.P1]:
			delete(held, e.P1)
		default:
			t.Fatalf("forbidden, duplicate or unpaired wire key: %+v", e)
		}
	}
}
