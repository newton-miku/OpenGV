package host

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"testing"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestAppWindowPublicConsent(t *testing.T) {
	for _, action := range []string{"allow", "deny", "local", "peer", "worker", "link", "watch", "invite", "limited", "busy", "missing"} {
		t.Run(action, func(t *testing.T) {
			s, log := newShutdownSession(false)
			s.h, s.apps = &Host{}, newAppWindowHub()
			link, cancel := context.WithCancel(t.Context())
			defer cancel()
			local, peer := make(chan struct{}), make(chan struct{})
			s.inputLocalDone, s.inputPeerDone = local, peer
			s.inputOps.text = func(string) { t.Fatal("desktop text admitted during consent") }
			calls := 0
			s.desktop = &desktopMediaLink{ctx: link, approveApps: func(ctx context.Context) bool {
				calls++
				pressShutdownInputs(s)
				s.typeText("blocked")
				if !s.apps.prompt || ctx.Err() != nil || len(log.snapshot()) != 0 {
					t.Fatal("prompt not isolated")
				}
				switch action {
				case "deny":
					return false
				case "local":
					close(local)
				case "peer":
					close(peer)
				case "worker":
					close(s.apps.done)
				case "link":
					cancel()
				}
				return true
			}}
			s.watchOnly, s.h.webInvite, s.limitedAssist, s.extraPrompt = action == "watch", action == "invite", action == "limited", action == "busy"
			if action == "missing" {
				s.desktop.approveApps = nil
			}
			expected := !s.watchOnly && !s.h.webInvite && !s.limitedAssist && !s.extraPrompt && action != "missing"
			if s.allowAppWindows(false) || s.approveAppWindows() != (action == "allow") || s.apps.prompt || (calls == 1) != expected {
				t.Fatalf("incorrect prompt scope or lifetime: %d callbacks", calls)
			}
		})
	}
}

type appReplyPeer struct {
	nat.DesktopLink
	write func(uint32, []byte) error
}

func (p appReplyPeer) WriteControl(_ context.Context, typ uint32, data []byte) error {
	return p.write(typ, data)
}

func TestAppWindowPublicPartsStopAtCancellation(t *testing.T) {
	s, _ := newShutdownSession(false)
	s.apps = newAppWindowHub()
	count := 0
	s.desktop = &desktopMediaLink{ctx: t.Context(), peer: appReplyPeer{write: func(typ uint32, data []byte) error {
		if typ != proto.CtrlAppWindowPart || !proto.ValidAppWindowPart(data) {
			t.Fatal("unframed public reply")
		}
		count++
		if count == 2 {
			close(s.apps.done)
		}
		return nil
	}}}
	if err := s.sendAppReply(proto.CtrlAppWindowFrame, make([]byte, proto.MaxAppWindowFrame)); !errors.Is(err, context.Canceled) || count != 2 {
		t.Fatalf("sent %d parts: %v", count, err)
	}
}

func TestAppWindowOwnershipBeforeFocusAndWorkerExit(t *testing.T) {
	s, log := newShutdownSession(false)
	s.h, s.apps = &Host{}, newAppWindowHub()
	c := &appCapture{WindowStream: proto.WindowStream{ID: 10, Stream: 1}, size: image.Pt(800, 600)}
	s.apps.open[c.ID] = c
	click := proto.AppWindowRequest{WindowStream: c.WindowStream, Op: proto.WindowInput, Event: proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}}
	prepare := func(image.Point, int32, int32, bool, bool) bool { log.add("focus"); return true }
	s.appInput(c, click, prepare) // no grant
	s.apps.allowed = true
	stale := *c
	s.appInput(&stale, click, prepare) // not the active capture
	pressShutdownInputs(s)
	s.mouseTarget = proto.InputEvent{Type: proto.InMouseAbs, P1: 300}
	s.appInput(c, click, prepare)
	if s.inputOwner != c.WindowStream || s.mouseTarget != (proto.InputEvent{}) {
		t.Fatal("desktop mouse target leaked into app")
	}
	// A failed reply can terminate the worker before the desktop stops.
	s.desktop = &desktopMediaLink{ctx: t.Context(), peer: appReplyPeer{write: func(uint32, []byte) error { return errors.New("closed") }}}
	s.apps.enqueue(proto.AppWindowRequest{Op: proto.WindowPull, WindowStream: proto.WindowStream{ID: 99, Stream: 5}})
	s.serveAppWindows()
	if s.apps.allowed || len(s.apps.open) != 0 || s.inputOwner != (proto.WindowStream{}) || c.size != (image.Point{}) {
		t.Fatal("worker retained a grant, capture or input owner")
	}
	blockShutdownInput(t, log, []string{"key 13 28 true true", "button 1 true", "key 13 28 false true", "button 1 false", "focus", "button 1 true", "button 1 false"})
}

func TestAppWindowShutdownDuringApprovedPrepare(t *testing.T) {
	s, log := newShutdownSession(false)
	s.apps = newAppWindowHub()
	c := &appCapture{WindowStream: proto.WindowStream{ID: 12, Stream: 1}, size: image.Pt(300, 200)}
	s.apps.allowed, s.apps.open[c.ID] = true, c
	click := proto.AppWindowRequest{WindowStream: c.WindowStream, Op: proto.WindowInput, Event: proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}}
	prepared := false
	s.appInput(c, click, func(image.Point, int32, int32, bool, bool) bool {
		prepared = true
		close(s.apps.done)
		return true
	})
	if !prepared || s.inputOwner != (proto.WindowStream{}) || len(log.snapshot()) != 0 {
		t.Fatal("click survived closure during native focus check")
	}
}

func TestAppWindowBusyImageFitsWire(t *testing.T) {
	const edge = proto.MaxAppWindowEdge
	pic := image.NewRGBA(image.Rect(0, 0, edge, edge))
	rng := rand.New(rand.NewPCG(9, 11))
	for i := 0; i < len(pic.Pix); i += 4 {
		v := uint8(rng.Uint32()&1) * 255
		pic.Pix[i], pic.Pix[i+1], pic.Pix[i+2], pic.Pix[i+3] = v, v, v, 255
	}
	data := encodeAppWindow(pic)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(data) > proto.MaxAppWindowJPEG || cfg.Width != cfg.Height || cfg.Width <= 0 || cfg.Width >= edge {
		t.Fatalf("expected a bounded, scaled image, got %d bytes %dx%d, err=%v", len(data), cfg.Width, cfg.Height, err)
	}
}
