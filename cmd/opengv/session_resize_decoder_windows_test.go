package main

import (
	"bytes"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

func TestSessionResizeTracksVideoViewport(t *testing.T) {
	var s desktopui.Session
	layout := bindVideoLayout(&s)
	s.OnVideoLayout(40, ui.Contain, 1.5)
	s.OnVideoViewport(ui.Size{Width: 1280, Height: 760})
	p := &livePresenter{}
	layout.watchViewport(p)
	stream := &p.model.stream
	if stream.windowW != 1920 || stream.windowH != 1080 {
		t.Fatal("initial layout lost or DPI applied twice")
	}
	first := stream.moved
	s.OnVideoViewport(layout.size)
	if stream.moved != first {
		t.Fatal("redundant update extended resize cooldown")
	}
	s.OnVideoLayout(0, ui.Contain, 2)
	s.OnVideoViewport(ui.Size{Width: 1280, Height: 720})
	if stream.windowW != 2560 || stream.windowH != 1440 {
		t.Fatal("fullscreen or DPI transition ignored")
	}
	p.minimized = true
	s.OnVideoViewport(ui.Size{Width: 100, Height: 60})
	if stream.windowW != 2560 || stream.windowH != 1440 {
		t.Fatal("minimized window changed target")
	}
}

// A tiny 4x4 -> 8x6 source keeps the test independent of GPU, DPI and memory
// pressure. Holding a real (unserviced) input queue proves that stream-only
// requests do not wait on or reset the physical display release barrier.
func startResizeRig(t *testing.T, manual bool) (*decodeRig, proto.DisplaySwitchRequest, *[]*memoryDecoder) {
	t.Helper()
	var decs []*memoryDecoder
	r := startDecodeRig(false, false, true, func(w, h, fps int, prefer bool) (liveVideoDecoder, error) {
		if !prefer || fps != 60 {
			t.Error("decoder preference or cadence changed")
		}
		d := decoderSample(w, h, "d3d11")
		decs = append(decs, d)
		return d, nil
	}, func(l *liveLink) {
		l.input = newLiveInputQueue(40)
		m := &l.presenter.model
		m.quality.authorized, m.stream.enabled = true, true
		m.stream.sources = []proto.DisplayDesc{{Width: 8, Height: 6}, {Width: 12, Height: 8}}
	})
	t.Cleanup(r.cancel)
	r.send(65533, true)
	p := r.link.presenter
	p.update(func(m *liveSessionModel) {
		if !p.queueStreamSizeLocked(720, manual) {
			t.Error("could not queue resize")
		}
	})
	synctest.Wait()
	b := bytes.NewBuffer(r.wire.snapshot())
	typ, err := proto.ReadType(b)
	req, parseErr := proto.ParseStreamSizeRequest(b.Bytes())
	if err != nil || typ != proto.CtrlStreamSize || parseErr != nil || req.Index != 0 || req.Tier != 720 ||
		p.requestDisplay(1) || r.link.input.resetAck != nil || p.model.displayBusy {
		t.Fatalf("bad stream transaction or interrupted input: typ=%d req=%+v errors=%v/%v", typ, req, err, parseErr)
	}
	return r, req, &decs
}

func TestSessionResizeCommitsOnlyWithMatchingPixels(t *testing.T) {
	for _, mode := range []string{"manual", "automatic", "early key", "rejected", "restored", "wrong index", "wrong pixels"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manual := mode != "automatic"
				r, req, decs := startResizeRig(t, manual)
				defer r.cancel()
				p := r.link.presenter
				r.link.applyPeerInfo([]byte(`{"displaySwitchId":1,"captureDisplay":1,"activeVideoKbps":6600,"encoder":"AV1"}`))
				reply := proto.DisplaySwitchResult{ID: req.ID, Index: 0, Status: proto.DisplaySwitchApplied, Width: 8, Height: 6, FirstFrame: 0}
				if p.model.quality.applied == 6600 || p.model.stream.manual != 0 {
					t.Fatal("early report published before pixels")
				}
				r.send(65534, false)
				switch mode {
				case "early key":
					r.send(1, false)
					r.send(0, true)
				case "rejected":
					reply.Status = proto.DisplaySwitchRejected
				case "restored":
					reply.Status, reply.Width, reply.Height = proto.DisplaySwitchRestored, 4, 4
				case "wrong index":
					reply.Index = 1
				}
				r.link.displayResults <- reply
				synctest.Wait()
				if mode == "wrong index" {
					if err := <-r.done; err == nil || !strings.Contains(err.Error(), "显示屏") {
						t.Fatal("wrong screen was accepted", err)
					}
					return
				}
				if mode == "rejected" {
					if len(*decs) != 1 || (*decs)[0].pops != 2 || p.model.stream.pending != 0 ||
						p.model.stream.manual != 0 || p.model.quality.applied == 6600 || p.model.stats.Resolution != "4 × 4" {
						t.Fatal("rejected request disrupted original stream")
					}
					return
				}
				if len(*decs) != 2 || (*decs)[0].pops != 1 {
					t.Fatal("did not establish one clean decoder epoch")
				}
				if mode != "early key" {
					r.send(65535, true)
					r.send(0, false)
					if p.model.stream.manual != 0 || p.model.stream.pending == 0 || p.model.stats.Resolution != "4 × 4" || (*decs)[1].feeds != 0 {
						t.Fatal("accepted stale/partial pictures")
					}
					if mode == "wrong pixels" {
						*(*decs)[1] = *decoderSample(6, 4, "d3d11")
					}
					r.send(0, true)
				}
				if mode == "wrong pixels" {
					if err := <-r.done; err == nil || p.model.stream.manual != 0 {
						t.Fatal("committed mismatched pixels")
					}
					return
				}
				m := decoderModel(p)
				if m.displayIndex != 0 || m.stream.pending != 0 || m.displayBusy || m.quality.sourceID != req.ID {
					t.Fatal("transaction not settled on original screen")
				}
				if mode == "restored" {
					if m.stats.Resolution != "4 × 4" || m.stream.manual != 0 || !strings.Contains(m.displayNotice, "恢复") {
						t.Fatal("restored stream committed failed preference")
					}
					return
				}
				if m.stats.Resolution != "8 × 6" || m.quality.applied != 6600 || (m.stream.manual == 720) != manual ||
					mode == "early key" && (*decs)[1].pops != 2 {
					t.Fatalf("unexpected resize: %s, rate=%d manual=%d outputs=%d", m.stats.Resolution, m.quality.applied, m.stream.manual, (*decs)[1].pops)
				}
			})
		})
	}
}

func TestSessionResizeLostReplyPreservesDesktop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, req, decs := startResizeRig(t, true)
		defer r.cancel()
		p := r.link.presenter
		r.send(65534, true) // unbound picture: never replay without an ACK
		time.Sleep(liveDisplayAckTimeout + time.Millisecond)
		synctest.Wait()
		r.link.applyPeerInfo([]byte(`{"streamSizeV1":true,"displaySwitchV1":true}`))
		m := decoderModel(p)
		if m.stream.enabled || !m.stream.timedOut || m.stream.manual != 0 || m.stream.pending != 0 ||
			m.displayBusy || m.ended || m.stats.Resolution != "4 × 4" {
			t.Fatal("missing resize receipt disabled the desktop or re-enabled automatic resizing")
		}
		r.link.displayResults <- proto.DisplaySwitchResult{ID: req.ID, Width: 8, Height: 6, FirstFrame: 65534}
		synctest.Wait()
		r.send(65534, true)
		r.send(65535, false)
		if len(*decs) != 1 || (*decs)[0].pops != 1 {
			t.Fatal("unconfirmed reference or late receipt revived transaction")
		}
		r.send(0, true)
		if (*decs)[0].pops != 2 || p.model.quality.sourceID != 0 {
			t.Fatal("fresh reference could not resume the current desktop")
		}
		r.link.input = nil
		if !p.requestDisplay(1) {
			t.Fatal("physical display switching blocked by abandoned resize")
		}
		synctest.Wait()
		r.link.displayResults <- proto.DisplaySwitchResult{ID: req.ID, Width: 8, Height: 6, FirstFrame: 65534}
		synctest.Wait()
		if len(*decs) != 1 || !p.model.displayBusy {
			t.Fatal("late resize receipt hijacked physical switch")
		}
		time.Sleep(liveDisplayAckTimeout + time.Millisecond)
		synctest.Wait()
		if err := <-r.done; err == nil || !strings.Contains(err.Error(), "切屏") {
			t.Fatal("physical switch did not retain strict timeout", err)
		}
	})
}
