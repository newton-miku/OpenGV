//go:build ogv_traffic_test

package host

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/desktopcore"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Real ordered control and unordered media. No external candidates, accounts,
// screen duplication or user input. The test source is a private NV12 texture.
func TestPublicVideoNVLoopback(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("requires NVENC and MF/D3D11 decoders")
	}
	isolateTrafficLog(t)
	mask := media.PublicDecoderMask()
	t.Logf("device decoder mask: %d", mask)
	for _, tc := range []struct {
		name        string
		offer, want byte
	}{
		{"hevc", proto.HEVC, proto.HEVC},
		{"prefer-av1", proto.HEVC | proto.AV1, proto.AV1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if mask&tc.want == 0 {
				t.Skip("no device-backed decoder for this offer")
			}
			t.Run("1080p30", func(t *testing.T) { testPublicVideoNVLoopback(t, tc.offer&mask, tc.want, false) })
			t.Run("2160p144", func(t *testing.T) { testPublicVideoNVLoopback(t, tc.offer&mask, tc.want, true) })
		})
	}
}

func publicVideoPeers(t *testing.T, ctx context.Context) (*nat.SwitchLink, *nat.SwitchLink) {
	t.Helper()
	key, err := nat.GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	open := func(controller bool) *nat.DesktopPeer {
		p, err := nat.NewDesktopPeer(key, controller, nat.ProbeOptions{LoopbackOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	ctl, host := open(true), open(false)
	offer, err := ctl.Offer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := host.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctl.ApplyAnswer(answer); err != nil {
		t.Fatal(err)
	}
	grant := make(chan error, 1)
	go func() { grant <- host.Grant(ctx, func(context.Context) error { return nil }) }()
	if err := ctl.WaitGrant(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-grant; err != nil {
		t.Fatal(err)
	}
	sender, viewer := nat.NewSwitchLink(host, false), nat.NewSwitchLink(ctl, true)
	t.Cleanup(sender.Close)
	t.Cleanup(viewer.Close)
	return sender, viewer
}

func testPublicVideoNVLoopback(t *testing.T, mask, modern byte, uhd bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	sender, viewer := publicVideoPeers(t, ctx)
	s, _ := remoteProfile(t)
	s.desktop.ctx, s.desktop.peer, s.desktop.relayMaxKbps = ctx, sender, 0
	// Negotiated profile, not a real-time benchmark. Wait for each picture
	// so a missing or stale frame cannot pass as the next codec's output.
	width, height, fps := 1920, 1080, 30
	if uhd {
		width, height, fps = 3840, 2160, 144
		s.publishProfile(videoProfile{144, 60000})
		s.h.maxBitrate.Store(60000)
	}
	s.capW, s.capH = width, height
	s.cap, s.enc, s.frameID = &media.Capture{}, &media.Encoder{}, 65528
	s.pacing.start(true, false, false)
	done := make(chan error, 1)
	go func() { done <- s.desktopControlLoop(ctx) }()
	defer func() { cancel(); <-done }()
	read := func(typ uint32) nat.DesktopMessage {
		t.Helper()
		for {
			m, err := viewer.ReadControl(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if m.Type == proto.CtrlPunchAnswer {
				continue
			}
			if m.Type != typ {
				t.Fatalf("control=%d want=%d", m.Type, typ)
			}
			return m
		}
	}
	write := func(typ uint32, payload []byte) {
		t.Helper()
		if err := viewer.WriteControl(ctx, typ, payload); err != nil {
			t.Fatal(err)
		}
		// Pong is a barrier for processing the preceding ordered reply.
		if err := viewer.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
			t.Fatal(err)
		}
		read(proto.CtrlPong)
	}
	s.reportEncoder("fixture")
	if !decodePeerReport(t, read(proto.CtrlPeerInfo)).PublicVideoV1 {
		t.Fatal("missing public video offer")
	}
	var receiver desktopcore.Receiver
	queue := make(chan desktopcore.AccessUnit, 3)
	received := make(chan error, 1)
	go func() {
		for {
			b, err := viewer.ReadVideoFragment(ctx)
			if err != nil {
				received <- err
				return
			}
			receiver.Push(b, queue)
		}
	}()
	defer func() { cancel(); <-received }()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	end, err := media.OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if err := media.StartFoundation(); err != nil {
		t.Fatal(err)
	}
	defer media.StopFoundation()
	defer s.cap.Close()
	defer media.NvencClose()
	const frames = 8
	var order desktopcore.Order
	for phase, codec := range []byte{0, modern, 0} {
		switch phase {
		case 1:
			write(proto.CtrlClientInfo, proto.PublicVideoReply(mask))
		case 2:
			write(proto.CtrlVideoAVC, nil)
		}
		func() {
			var dec *media.Decoder
			if codec == 0 {
				dec, err = media.OpenDecoderPreferred(width, height, fps, true)
			} else {
				dec, err = media.OpenModernDecoder(width, height, fps, true, codec)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			decoded := 0
			for i := range frames {
				n := phase*frames + i
				if _, ok := media.TestRepaint(uhd, 1, n, true); !ok {
					t.Fatal("missing private test texture")
				}
				// choose tags each fresh capture; a codec restart retags it.
				prev := s.pacing.latest
				force := n == 0 || s.requestIDR.take(&s.pacing)
				if s.pacing.choose(time.Now(), true, false, frameDamage{}, true, force, false) != offerFrame || s.pacing.latest == prev {
					t.Fatal("dropped interactive frame")
				}
				data, seq := s.encodeVideo(s.cap.LastFrame(), force)
				if !s.nvenc || s.activeCodec != codec || len(data) == 0 || seq != s.pacing.latest {
					t.Fatalf("frame %d: encoder=%d expected=%d, bytes=%d: %s", n, s.activeCodec, codec, len(data), media.NvencErr())
				}
				id := s.frameID
				wire := proto.PackVideo(codec, s.codecKey, data)
				if !s.sendFragments(wire) || !s.pacing.written(seq) {
					t.Fatalf("frame %d: local write failed", n)
				}
				if s.codecKey {
					s.pacing.keyWritten()
					s.needsIDR = false
				}
				var u desktopcore.AccessUnit
				select {
				case u = <-queue:
				case <-ctx.Done():
					t.Fatalf("frame %d: missing %d-byte AU: %v", n, len(wire), ctx.Err())
				}
				got, key, body := proto.UnpackVideo(u.Data)
				ok, request := order.Accept(u.ID, key)
				if !ok || request || u.ID != id || got != codec || i == 0 && !key || !bytes.Equal(body, data) {
					t.Fatalf("frame %d: wrong codec, reference or payload", n)
				}
				dec.Feed(body)
				// Only Feed pumps the transform. A delayed output can be
				// delivered on the next submission, not by polling Pending.
				for dec.Pending() > 0 {
					p, w, h, size, ok := dec.NextRawSized()
					if !ok || p == nil || w != width || h != height || size != width*height*3/2 {
						t.Fatalf("invalid decoded NV12 at frame %d", n)
					}
					// The private source alternates a 64x24 patch between
					// Y=220 and Y=140 after its initial unmodified backdrop.
					// Check inside its edges, before Pop invalidates the loan.
					if tick := phase*frames + decoded; tick > 0 {
						plane := unsafe.Slice((*byte)(p), w*h)
						sum := 0
						for y := h/2 - 8; y < h/2+8; y++ {
							start := y*w + w/2 - 16
							for _, sample := range plane[start : start+32] {
								sum += int(sample)
							}
						}
						mean, target := sum/(16*32), 140+80*(tick%2)
						if mean < target-35 || mean > target+35 {
							t.Fatalf("stale or damaged patch on decoded frame %d: Y=%d want ~%d", tick, mean, target)
						}
					}
					decoded++
					dec.Pop()
				}
			}
			if decoded < frames-1 || decoded > frames || dec.ErrCount() != 0 || codec != 0 && dec.Path() != "d3d11" {
				t.Fatalf("codec=%d decoded=%d path=%s errors=%d", codec, decoded, dec.Path(), dec.ErrCount())
			}
			t.Logf("phase=%d codec=%d received=%d decoded=%d path=%s", phase, codec, frames, decoded, dec.Path())
		}()
		var want uint32
		if phase != 0 {
			want = uint32(s.frameID-1) + 1
		}
		checkVideoTail(t, s, want)
	}
}
