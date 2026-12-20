package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/proto"
)

func publicVideoRig(l *liveLink) {
	l.presenter.model.quality.authorized = !l.watchOnly && !l.videoOnly
	l.desktop = viewerClipboardDesktop{wire: l.ctrl.(*decodeWire)}
	l.desktopCtx = context.Background()
	l.codecMask = proto.AV1 | proto.HEVC
}

func TestSessionPublicVideoLateProbe(t *testing.T) {
	for _, mode := range []string{"ready", "late", "timeout", "revoke", "cancel", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ready := make(chan struct{})
				probe := newSessionDecoderProbe(func() byte {
					<-ready
					return proto.HEVC | 0x80 // ignore future bits
				})
				probe.start(ctx)
				defer func() {
					select {
					case <-ready:
					default:
						close(ready)
					}
				}()
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, false, true, d.open, publicVideoRig, func(l *liveLink) {
					l.desktopCtx, l.codecMask = ctx, 0
					l.publicProbe, l.publicOffer = probe, make(chan struct{}, 1)
				})
				defer r.cancel()
				l := r.link
				done := make(chan error, 1)
				go func() { done <- l.answerPublicOffer(ctx) }()
				if mode == "ready" {
					close(ready)
					synctest.Wait()
				}
				r.send(1, true)
				time.Sleep(2 * time.Second) // no offer yet, so the budget has not started
				if err := l.applyDesktopPeerInfo([]byte(`{}`)); err != nil || len(r.wire.snapshot()) != 0 {
					t.Fatal("sent an unsolicited reply", err)
				}
				if mode == "legacy" {
					cancel()
					if !errors.Is(<-done, context.Canceled) {
						t.Fatal("offer worker did not retire")
					}
					return
				}
				offer := func() {
					t.Helper()
					if err := l.applyDesktopPeerInfo([]byte(`{"publicVideoV1":true}`)); err != nil {
						t.Fatal(err)
					}
				}
				begin := time.Now()
				offer()
				offer()
				r.send(2, false)
				if d.pops != 2 || time.Since(begin) != 0 {
					t.Fatal("probe blocked control or AVC playback")
				}
				if mode != "ready" {
					if l.negotiatedCodecs() != 0 || len(r.wire.snapshot()) != 0 {
						t.Fatal("committed before probe completed")
					}
					switch mode {
					case "timeout":
						time.Sleep(time.Second)
						synctest.Wait()
					case "revoke":
						l.presenter.update(func(m *liveSessionModel) { m.quality.authorized = false })
					case "cancel":
						cancel()
					case "late":
						time.Sleep(900 * time.Millisecond)
					}
					close(ready)
				}
				err := <-done
				synctest.Wait()
				offer()
				if mode == "cancel" || mode == "revoke" {
					if len(r.wire.snapshot()) != 0 || l.publicVideo.Load() != 0 {
						t.Fatal("negotiated after end of authorization")
					}
					return
				}
				want := proto.HEVC
				if mode == "timeout" {
					want = 0
				}
				b := bytes.NewBuffer(r.wire.snapshot())
				typ, readErr := proto.ReadType(b)
				if err != nil || readErr != nil || typ != proto.CtrlClientInfo || !bytes.Equal(b.Bytes(), proto.PublicVideoReply(want)) ||
					l.negotiatedCodecs() != want || l.publicVideo.Load() == 0 {
					t.Fatalf("reply=%x mask=%d err=%v read=%v", r.wire.snapshot(), l.negotiatedCodecs(), err, readErr)
				}
			})
		})
	}
}

func answerVideoOffer(t *testing.T, r *decodeRig) {
	t.Helper()
	for range 2 {
		if err := r.link.applyDesktopPeerInfo([]byte(`{"publicVideoV1":true}`)); err != nil {
			t.Fatal(err)
		}
	}
	b := bytes.NewBuffer(r.wire.snapshot())
	typ, err := proto.ReadType(b)
	if err != nil || typ != proto.CtrlClientInfo || !bytes.Equal(b.Bytes(), proto.PublicVideoReply(r.link.codecMask)) {
		t.Fatalf("expected exactly one video reply; %x, %v", r.wire.snapshot(), err)
	}
	r.wire.mu.Lock()
	r.wire.b.Reset()
	r.wire.mu.Unlock()
}

func TestSessionPublicVideoOfferScope(t *testing.T) {
	for _, mode := range []string{"watch", "view", "legacy", "not admitted", "closed", "malformed", "LAN"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(mode == "watch", mode == "view", true, d.open, publicVideoRig)
				defer r.cancel()
				offer := `{"publicVideoV1":true,"videoTailV1":3}`
				switch mode {
				case "legacy":
					offer = `{"desktopCodecsV1":3,"videoTailV1":3}`
				case "malformed":
					offer = `{"publicVideoV1":true,"limitedAssist":"yes"}`
				case "not admitted":
					r.link.presenter.model.quality.authorized = false
				case "closed":
					r.link.presenter.model.ended = true
				case "LAN":
					r.link.desktop = nil
				}
				if err := r.link.applyDesktopPeerInfo([]byte(offer)); err != nil || r.link.publicVideo.Load() != 0 ||
					len(r.wire.snapshot()) != 0 || r.link.hostTail.Load() != nil {
					t.Fatal("unexpected capabilities", err)
				}
			})
		})
	}
}

func TestSessionPublicVideoNegotiationAndQuietFallback(t *testing.T) {
	for _, mode := range []string{"HEVC", "AV1", "open failed", "stall"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				codec := proto.AV1
				if mode == "HEVC" {
					codec = proto.HEVC
				}
				avc, modern := decoderSample(4, 4, "system-memory"), decoderSample(4, 4, "d3d11")
				modern.stall = mode == "stall"
				opens := 0
				r := startDecodeRig(false, false, true, avc.open, publicVideoRig, func(l *liveLink) {
					l.openModern = func(w, h, fps int, gpu bool, got byte) (liveVideoDecoder, error) {
						opens++
						if got != codec || !gpu || w != 4 || h != 4 {
							t.Error("unexpected codec or format")
						}
						if mode == "open failed" {
							return nil, errors.New("not available")
						}
						return modern, nil
					}
				})
				defer r.cancel()
				send := func(id uint16) {
					r.units <- sessionAccessUnit{id: id, data: proto.PackVideo(codec, true, []byte{42})}
					synctest.Wait()
				}
				r.send(1, true)
				send(2)
				if opens != 0 || avc.pops != 1 {
					t.Fatal("tagged video before opt-in disturbed AVC")
				}
				answerVideoOffer(t, r)
				send(2)
				decoderTicks(12)
				if opens != 1 {
					t.Fatal("modern codec not opened exactly once")
				}
				if mode == "HEVC" || mode == "AV1" {
					if modern.pops != 1 || len(r.wire.snapshot()) != 0 {
						t.Fatal("successful decode triggered fallback")
					}
					return
				}
				b := bytes.NewReader(r.wire.snapshot())
				for _, want := range []uint32{proto.CtrlVideoAVC, proto.CtrlKeyframe, proto.CtrlKeyframe, proto.CtrlKeyframe} {
					if got, err := proto.ReadType(b); err != nil || got != want {
						t.Fatalf("quiet downgrade: want %d, got %d: %v (%x)", want, got, err, r.wire.snapshot())
					}
				}
				if b.Len() != 0 {
					t.Fatal("unbounded quiet retries")
				}
				send(3) // late packet from the retired codec
				r.send(4, true)
				if avc.pops != 2 || opens != 1 {
					t.Fatal("lost downgrade or accepted late modern packet")
				}
			})
		})
	}
}

func TestSessionPublicVideoTailRecovery(t *testing.T) {
	for _, mode := range []string{"lost", "late", "delayed output"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, false, true, d.open, publicVideoRig, func(l *liveLink) { l.codecMask = 0 })
				defer r.cancel()
				answerVideoOffer(t, r)
				r.send(65535, true)
				if mode == "delayed output" {
					d.stall = true
					r.send(0, false)
					d.stall = false
					r.send(1, false)
				} else {
					if err := r.link.applyDesktopPeerInfo([]byte(`{"publicVideoV1":true,"videoTailV1":1,"videoRepairV1":true}`)); err != nil {
						t.Fatal(err)
					}
					decoderTicks(1)
					r.wire.keyframesOnly(t, 0)
					if mode == "late" {
						r.send(0, false)
					}
				}
				decoderTicks(9)
				want := 3
				if mode == "late" {
					want = 0
				}
				r.wire.keyframesOnly(t, want)
				if r.link.repair != nil || r.link.gapTimer != nil {
					t.Fatal("public recovery leaked into LAN repair")
				}
			})
		})
	}
}
