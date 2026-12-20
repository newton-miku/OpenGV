package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

// The source is a tiny Go-owned NV12 buffer. No decoder, GPU, socket or desktop
// is opened. synctest.Wait puts the owner back at its select before each check.
type memoryDecoder struct {
	w, h         int
	path         string
	pix          []byte
	feeds, pops  int
	closes       int
	stall, ready bool
	rebuild      atomic.Bool
	borrowed     bool
	err          error
}

func decoderSample(w, h int, path string) *memoryDecoder {
	return &memoryDecoder{w: w, h: h, path: path, pix: make([]byte, w*h*3/2)}
}

func (d *memoryDecoder) Feed([]byte) {
	d.feeds++
	d.ready = !d.stall
}
func (d *memoryDecoder) NextRawSized() (unsafe.Pointer, int, int, int, bool) {
	if !d.ready {
		return nil, 0, 0, 0, false
	}
	d.borrowed = true
	return unsafe.Pointer(unsafe.SliceData(d.pix)), d.w, d.h, len(d.pix), true
}
func (d *memoryDecoder) Pop() {
	d.pops++
	d.ready, d.borrowed = false, false
}
func (d *memoryDecoder) Close()               { d.closes++ }
func (d *memoryDecoder) Path() string         { return d.path }
func (d *memoryDecoder) ErrCount() uint32     { return 0 }
func (d *memoryDecoder) RecoveryError() error { return d.err }
func (d *memoryDecoder) TakeRecoveryRequest() bool {
	if d.borrowed {
		panic("recovery attempted while an NV12 pointer was borrowed")
	}
	if !d.rebuild.Swap(false) {
		return false
	}
	d.stall, d.ready, d.path = false, false, "system-memory"
	return true
}

// The send path retains its real permission checks and proto.WriteMsg framing.
// Only the two net.Conn methods needed to write into memory are implemented.
type decodeWire struct {
	net.Conn
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *decodeWire) SetWriteDeadline(time.Time) error { return nil }
func (w *decodeWire) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *decodeWire) snapshot() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Clone(w.b.Bytes())
}

func (w *decodeWire) keyframesOnly(t *testing.T, want int) {
	t.Helper()
	data := w.snapshot()
	r := bytes.NewReader(data)
	for i := 0; i < want; i++ {
		if kind, err := proto.ReadType(r); err != nil || kind != proto.CtrlKeyframe {
			t.Fatalf("control #%d = %d, %v; want only IDR", i, kind, err)
		}
	}
	if r.Len() != 0 {
		t.Fatalf("unexpected trailing control bytes: %x", data[len(data)-r.Len():])
	}
}

func (s *liveDecodeStats) count() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.total
}

type decodeRig struct {
	link   *liveLink
	wire   *decodeWire
	units  chan sessionAccessUnit
	first  chan struct{}
	done   chan error
	cancel context.CancelFunc
}

func startDecodeRig(watch, videoOnly, prefer bool, open openLiveDecoder, setup ...func(*liveLink)) *decodeRig {
	server := proto.ServerInfo{Width: 4, Height: 4, FPS: 60}
	return startDecodeRigForServer(server, make(chan sessionAccessUnit, 8), watch, videoOnly, prefer, open, setup...)
}

// A prefilled FIFO makes decode pressure deterministic before the worker starts.
func startDecodeRigForServer(server proto.ServerInfo, units chan sessionAccessUnit, watch, videoOnly, prefer bool, open openLiveDecoder, setup ...func(*liveLink)) *decodeRig {
	p := &livePresenter{
		schedule:        func(f func()) { f() },
		apply:           func(liveSessionModel, liveFrame) []byte { return nil },
		displayRequests: make(chan int, 1),
		model:           liveSessionModel{displays: []string{"A", "B"}, displayName: "A", displaySwitchV1: true},
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &decodeRig{wire: &decodeWire{}, units: units, first: make(chan struct{}), done: make(chan error, 1), cancel: cancel}
	r.link = &liveLink{ctrl: r.wire, presenter: p, watchOnly: watch, videoOnly: videoOnly, displayCount: 2, displayResults: make(chan proto.DisplaySwitchResult, 1)}
	for _, f := range setup {
		f(r.link)
	}
	go func() {
		r.done <- r.link.decodeOnWorker(ctx, server, r.units, r.first, prefer, open)
	}()
	synctest.Wait()
	return r
}

func (d *memoryDecoder) open(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }

func (r *decodeRig) send(id uint16, idr bool) {
	nal := byte(0x41)
	if idr {
		nal = 0x65
	}
	r.units <- sessionAccessUnit{id: id, data: []byte{0, 0, 1, nal}}
	synctest.Wait()
}

func (r *decodeRig) receive(t *testing.T, packets ...[]byte) {
	t.Helper()
	err := r.link.readVideo(context.Background(), func(context.Context) ([]byte, error) {
		if len(packets) == 0 {
			return nil, io.EOF
		}
		p := packets[0]
		packets = packets[1:]
		return p, nil
	}, r.units)
	if !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	synctest.Wait()
}

func decoderTicks(n int) {
	time.Sleep(time.Duration(n) * liveDisplayIDRInterval)
	synctest.Wait()
}

func decoderModel(p *livePresenter) liveSessionModel {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.model
}

func (r *decodeRig) checkPath(t *testing.T, want string, first bool) {
	t.Helper()
	m := decoderModel(r.link.presenter)
	gotFirst := false
	select {
	case <-r.first:
		gotFirst = true
	default:
	}
	if m.conn.DecoderPath != want || m.videoReady != first || gotFirst != first {
		t.Fatalf("model path=%q ready=%t first=%t; want path=%q first=%t", m.conn.DecoderPath, m.videoReady, gotFirst, want, first)
	}
}

func TestSessionDecoderIdleRecoveryByPermission(t *testing.T) {
	for _, mode := range []struct {
		name        string
		watch, view bool
		requests    int
	}{{"control", false, false, 1}, {"LAN watch", true, false, 1}, {"video only", true, true, 0}} {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				d.stall = true // Even a claimed path is not evidence before a valid picture.
				r := startDecodeRig(mode.watch, mode.view, true, d.open)
				defer r.cancel()
				var input *liveInputQueue
				if !mode.watch {
					input = newLiveInputQueue(1)
					r.link.input = input
				}
				r.send(7, true)
				r.checkPath(t, "pending", false)
				r.wire.keyframesOnly(t, 0)
				d.rebuild.Store(true)
				time.Sleep(liveDisplayIDRInterval) // Single AU, then a static picture.
				synctest.Wait()
				r.checkPath(t, "pending", false)
				r.wire.keyframesOnly(t, mode.requests)
				r.send(7, true)  // Duplicate IDR from the old epoch.
				r.send(8, false) // The rebuilt transform has no reference picture.
				if d.feeds != 1 || d.pops != 0 {
					t.Fatalf("fed stale/dependent AU: feeds=%d pops=%d", d.feeds, d.pops)
				}
				r.send(9, true)
				r.checkPath(t, "system-memory", true)
				r.wire.keyframesOnly(t, mode.requests)
				if d.feeds != 2 || d.pops != 1 || r.link.decodeStats.count() != 1 || r.link.input != input || r.link.watchOnly != mode.watch || r.link.videoOnly != mode.view {
					t.Fatal("fallback changed input permissions or counted an unvalidated frame")
				}
			})
		})
	}
}

func TestSessionDecoderLANReorderDeadline(t *testing.T) {
	for _, mode := range []string{"repair", "idle loss", "late older frame", "key overtakes", "video only"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, mode == "video only", true, d.open, func(l *liveLink) {
					l.gapTimer = time.NewTimer(time.Hour)
					l.gapTimer.Stop()
				})
				defer r.cancel()
				defer r.link.gapTimer.Stop()
				r.send(65534, true)
				r.receive(t, liveTestFragment(65535, 0, 2, []byte{0, 0}),
					liveTestFragment(0, 0, 1, []byte{0, 0, 1, 0x41}))
				time.Sleep(lanReorderGrace - time.Millisecond)
				synctest.Wait()
				r.wire.keyframesOnly(t, 0)
				if d.feeds != 1 {
					t.Fatal("submitted dependent before reference")
				}
				tail := liveTestFragment(65535, 1, 2, []byte{1, 0x41})
				want, feeds := 0, 1
				switch mode {
				case "repair":
					r.receive(t, tail)
					feeds = 3
				case "idle loss":
					want = 1
				case "late older frame":
					// This stale completion at +2ms must not restart the
					// original grace period or release the held picture.
					r.receive(t, liveTestFragment(65533, 0, 1, []byte{0, 0, 1, 0x41}))
					time.Sleep(time.Millisecond)
					synctest.Wait()
					r.wire.keyframesOnly(t, 1)
					want = 1
				case "key overtakes":
					r.receive(t, liveTestFragment(1, 0, 1, []byte{0, 0, 1, 0x65}))
					feeds = 2
				}
				time.Sleep(2 * lanReorderGrace)
				synctest.Wait()
				r.wire.keyframesOnly(t, want)
				if d.feeds != feeds {
					t.Fatalf("feeds=%d want %d", d.feeds, feeds)
				}
				if mode == "idle loss" {
					r.receive(t, tail)
					if d.feeds != 3 {
						t.Fatal("request broke recoverable reference chain")
					}
					decoderTicks(2)
					r.wire.keyframesOnly(t, 1)
				}
			})
		})
	}
}

func TestSessionDecoderSecondIndependentGap(t *testing.T) {
	for _, mode := range []string{"fast LAN", "WAN", "slow", "unmeasured", "stale", "watch", "video only", "no output", "too soon"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(mode == "watch", mode == "video only", true, d.open, func(l *liveLink) {
					ip := net.IPv4(192, 168, 0, 23)
					if mode == "WAN" {
						ip = net.IPv4(203, 0, 113, 23)
					}
					l.presenter.model.conn = directSessionConnection(&net.TCPAddr{IP: ip})
					l.rtt, l.lastPong = 4*time.Millisecond, time.Now()
					switch mode {
					case "slow":
						l.rtt = 80 * time.Millisecond
					case "unmeasured":
						l.lastPong = time.Time{}
					case "stale":
						l.lastPong = l.lastPong.Add(-liveRTTFreshness)
					}
				})
				defer r.cancel()
				r.send(1, true)
				r.send(3, false) // a gap requests a new reference immediately
				d.stall = mode == "no output"
				r.send(4, true)
				for id := uint16(5); id <= 12; id++ {
					r.send(id, false)
				}
				delay := 140 * time.Millisecond
				if mode == "too soon" {
					delay = 99 * time.Millisecond
				}
				time.Sleep(delay)
				r.send(14, false) // a second, independent gap
				want := 1
				if mode == "fast LAN" {
					want = 2
				}
				if mode == "video only" {
					want = 0
				}
				r.wire.keyframesOnly(t, want)
				if r.link.rttUsed {
					t.Fatal("consumed the quality sampler's RTT")
				}
				if mode != "fast LAN" {
					return
				}
				for id := uint16(15); id <= 25; id++ {
					r.send(id, false)
				}
				if d.feeds != 10 {
					t.Fatalf("submitted a dependent after a gap: %d", d.feeds)
				}
				// Even a successful second recovery cannot start a rapid loop.
				r.send(26, true)
				for id := uint16(27); id <= 34; id++ {
					r.send(id, false)
				}
				time.Sleep(140 * time.Millisecond)
				r.send(36, false)
				r.wire.keyframesOnly(t, 2)
				time.Sleep(360 * time.Millisecond)
				r.send(37, false)
				r.wire.keyframesOnly(t, 3)
			})
		})
	}
}

func TestSessionDecoderEarlyRequestBudget(t *testing.T) {
	l := &liveLink{presenter: &livePresenter{}}
	l.presenter.model.conn = directSessionConnection(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	now := time.Now()
	l.rtt, l.lastPong = 0, now // a measured same-tick reply
	b := liveKeyframeBudget{last: now, pictures: fastRecoveryPictures - 1}
	now = now.Add(100 * time.Millisecond)
	if b.admit(l, now, true) {
		t.Fatal("insufficient confirmed outputs")
	}
	b.pictures++
	if b.admit(l, now, false) || !b.admit(l, now, true) {
		t.Fatal("only gaps can use the early budget")
	}
	if b.admit(l, now.Add(200*time.Millisecond), true) {
		t.Fatal("unanswered request repeated")
	}
	if !b.admit(l, now.Add(liveDisplayIDRInterval), false) {
		t.Fatal("ordinary retries must still work")
	}
	b.last = now.Add(1850 * time.Millisecond)
	b.pictures = fastRecoveryPictures
	if b.admit(l, now.Add(1999*time.Millisecond), true) || !b.admit(l, now.Add(2*time.Second), true) {
		t.Fatal("early budget must replenish once per two seconds")
	}
}

func TestSessionDecoderRetriesThrottledIDRWithoutMoreInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := decoderSample(4, 4, "d3d11")
		r := startDecodeRig(false, false, true, d.open)
		defer r.cancel()
		r.send(1, true)
		r.checkPath(t, "d3d11", true)
		r.send(3, false) // Gap: consumes the current keyframe-request allowance.
		d.rebuild.Store(true)
		r.send(4, true) // Rebuild clears this queued output, but keeps the displayed picture.
		r.checkPath(t, "pending", true)
		r.wire.keyframesOnly(t, 1)
		time.Sleep(liveDisplayIDRInterval)
		synctest.Wait()
		r.wire.keyframesOnly(t, 2)
		time.Sleep(2 * liveDisplayIDRInterval)
		synctest.Wait()
		r.wire.keyframesOnly(t, 2) // No unsolicited control loop.
		r.send(5, true)
		r.checkPath(t, "system-memory", true)
		if r.link.decodeStats.count() != 2 {
			t.Fatalf("stale output survived rebuild: decoded=%d", r.link.decodeStats.count())
		}
	})
}

func TestSessionDecoderStreamChangeInvalidatesOldHardwarePath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := decoderSample(4, 4, "d3d11")
		r := startDecodeRig(true, true, true, d.open)
		defer r.cancel()
		r.send(1, true)
		r.checkPath(t, "d3d11", true)
		d.path, d.stall = "pending", true // MF changed its output type, no new picture.
		r.send(2, false)
		r.checkPath(t, "pending", true)
		r.wire.keyframesOnly(t, 0)
		d.path, d.stall = "d3d11", false
		r.send(3, false)
		r.checkPath(t, "d3d11", true)
	})
}

func TestSessionDecoderSwitchKeepsPreferenceAndResetsEvidence(t *testing.T) {
	for _, tc := range []struct {
		path   string
		prefer bool
	}{{"system-memory", false}, {"d3d11", true}} {
		t.Run(tc.path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var decs []*memoryDecoder
				var opts []bool
				r := startDecodeRig(false, false, tc.prefer, func(w, h, fps int, prefer bool) (liveVideoDecoder, error) {
					if fps != 60 {
						return nil, errors.New("wrong negotiated frame rate")
					}
					path := tc.path
					if len(decs) != 0 {
						path = "system-memory" // Preference is not evidence for the new screen.
					}
					d := decoderSample(w, h, path)
					decs, opts = append(decs, d), append(opts, prefer)
					return d, nil
				})
				defer r.cancel()
				r.send(1, true)
				r.checkPath(t, tc.path, true)
				p := r.link.presenter
				if !p.requestDisplay(1) {
					t.Fatal("switch request was not queued")
				}
				synctest.Wait()
				reader := bytes.NewReader(r.wire.snapshot())
				typ, err := proto.ReadType(reader)
				if typ != proto.CtrlDisplaySwitch || err != nil {
					t.Fatalf("switch type=%d error=%v", typ, err)
				}
				b, err := io.ReadAll(reader)
				req, parseErr := proto.ParseDisplaySwitchRequest(b)
				if err != nil || parseErr != nil || req.Index != 1 {
					t.Fatalf("switch request=%+v error=%v/%v", req, err, parseErr)
				}
				r.link.displayResults <- proto.DisplaySwitchResult{ID: req.ID, Index: 1, Status: proto.DisplaySwitchApplied, Width: 6, Height: 4, FirstFrame: 10}
				synctest.Wait()
				r.checkPath(t, "pending", true)
				r.send(9, true)
				r.send(10, false)
				m := decoderModel(p)
				if m.displayIndex != 0 || m.stats.Resolution != "4 × 4" || !slices.Equal(opts, []bool{tc.prefer, tc.prefer}) || decs[1].feeds != 0 {
					t.Fatalf("switched without valid pixels or lost preference: model=%+v opts=%v", m, opts)
				}
				r.send(10, true)
				r.checkPath(t, "system-memory", true)
				r.cancel()
				if err := <-r.done; err != nil || p.model.displayIndex != 1 || p.model.stats.Resolution != "6 × 4" || decs[0].closes != 0 || decs[1].closes != 1 {
					t.Fatalf("commit/epoch cleanup: err=%v display=%d res=%q closes=%d/%d", err, p.model.displayIndex, p.model.stats.Resolution, decs[0].closes, decs[1].closes)
				}
			})
		})
	}
}

func TestSessionDecoderInvalidOutputAndRecoveryError(t *testing.T) {
	for _, tc := range []struct {
		name, match string
		setup       func(*memoryDecoder)
		pops        int
	}{
		{"bad NV12", "NV12", func(d *memoryDecoder) { d.pix = d.pix[:4] }, 1},
		{"nil output", "NV12", func(d *memoryDecoder) { d.pix = nil }, 1},
		{"recovery failure without IDR request", "synthetic recovery error", func(d *memoryDecoder) { d.err = errors.New("synthetic recovery error") }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(true, true, true, d.open)
				defer r.cancel()
				tc.setup(d)
				r.send(1, true)
				err := <-r.done
				if err == nil || !strings.Contains(err.Error(), tc.match) || d.pops != tc.pops || d.closes != 1 || r.link.decodeStats.count() != 0 {
					t.Fatalf("err=%v pops=%d closes=%d decoded=%d", err, d.pops, d.closes, r.link.decodeStats.count())
				}
				r.checkPath(t, "pending", false)
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

func TestSessionDecoderFirstSizeSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := decoderSample(4, 4, "d3d11")
		r := startDecodeRig(false, false, true, d.open)
		defer r.cancel()
		r.send(1, true)
		r.checkPath(t, "d3d11", true)
		d.w, d.h, d.pix = 8, 6, make([]byte, 8*6*3/2)
		r.send(2, true)
		if r.link.firstWidth != 4 || r.link.firstHeight != 4 || decoderModel(r.link.presenter).stats.Resolution != "8 × 6" {
			t.Fatal("the first-frame diagnostic must not depend on when the UI or logger runs")
		}
	})
}

func TestSessionMediaSampleBeforeFirstAndWhenIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := &livePresenter{schedule: func(f func()) { f() }, apply: func(liveSessionModel, liveFrame) []byte { return nil }}
		l := &liveLink{presenter: p, videoOnly: true, watchOnly: true, started: time.Now()}
		go func() { _ = l.sample(ctx, nil) }()
		synctest.Wait()
		sample := func() {
			time.Sleep(time.Second)
			synctest.Wait()
		}
		sample()
		if s := decoderModel(p).stats; s.FPS != "" || s.SubmitFPS != "" || s.CoalescedFPS != "" || s.Bitrate != "" || s.Loss != "" || s.Duration != "00:00:01" {
			t.Fatalf("unobserved rates = %+v", s)
		}
		l.bytes.Add(125000)
		l.completed.Add(4)
		l.lost.Add(1)
		l.decodeStats.add(4, 8*time.Millisecond)
		p.mu.Lock()
		p.submitted, p.coalesced = 3, 1
		p.mu.Unlock()
		sample()
		if s := decoderModel(p).stats; s.FPS != "4.0 fps" || s.SubmitFPS != "3.0 fps" || s.CoalescedFPS != "1.0 帧/秒" || s.Bitrate != "1.0 Mbps" || s.Loss != "20.0%" || s.RTT != "" || s.FrameInterval != "250.0 ms" {
			t.Fatalf("counter-based rates = %+v", s)
		}
		sample()
		if s := decoderModel(p).stats; s.FPS != "0.0 fps" || s.SubmitFPS != "0.0 fps" || s.Bitrate != "0.0 Kbps" || s.FrameInterval != "" || s.Loss != "" || s.RTT != "" {
			t.Fatalf("idle observed interval = %+v", s)
		}
		l.bytes.Add(79925)
		sample()
		if got := decoderModel(p).stats.Bitrate; got != "639.4 Kbps" {
			t.Fatalf("sub-megabit rate lost precision: %q", got)
		}
	})
}

func TestDesktopCodecFallback(t *testing.T) {
	for _, mode := range []string{"open", "stall", "success"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				avc := decoderSample(4, 4, "system-memory")
				modern := decoderSample(4, 4, "d3d11")
				modern.stall = mode == "stall"
				r := startDecodeRig(false, false, false, avc.open, func(l *liveLink) {
					l.codecMask = proto.AV1
					l.openModern = func(w, h, fps int, gpu bool, codec byte) (liveVideoDecoder, error) {
						if mode == "open" {
							return nil, errors.New("unavailable")
						}
						return modern, nil
					}
				})
				defer r.cancel()
				r.units <- sessionAccessUnit{id: 1, data: proto.PackVideo(proto.AV1, true, []byte{42})}
				synctest.Wait()
				if mode == "stall" {
					time.Sleep(3 * time.Second)
					synctest.Wait()
				}
				if mode == "success" {
					if modern.pops != 1 || len(r.wire.snapshot()) != 0 {
						t.Fatal("unexpected fallback")
					}
				} else if k, err := proto.ReadType(bytes.NewReader(r.wire.snapshot())); err != nil || k != proto.CtrlVideoAVC {
					t.Fatal(k, err)
				}
				r.send(2, true)
				if avc.pops != 1 {
					t.Fatal("AVC recovery failed")
				}
			})
		})
	}
}

func TestSessionDecoderIdlePFrameRefresh(t *testing.T) {
	for _, mode := range []struct {
		name        string
		watch, view bool
		requests    int
	}{{"control", false, false, 3}, {"LAN watch", true, false, 3}, {"video only", true, true, 0}} {
		t.Run(mode.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "system-memory")
				r := startDecodeRig(mode.watch, mode.view, true, d.open)
				defer r.cancel()
				r.receive(t, liveTestFragment(65534, 0, 1, []byte{0, 0, 1, 0x65}))
				r.checkPath(t, "system-memory", true)

				// Both P pictures arrive intact across wrap. No gap, missing
				// fragment, decoder rebuild or further packet can trigger recovery.
				time.Sleep(liveDisplayIDRInterval / 2)
				d.stall = true
				p := []byte{0, 0, 1, 0x41}
				r.receive(t, liveTestFragment(65535, 0, 1, p), liveTestFragment(0, 0, 1, p))
				decoderTicks(1) // First tick is only half an interval after the tail.
				r.wire.keyframesOnly(t, 0)
				decoderTicks(1)
				r.wire.keyframesOnly(t, min(1, mode.requests))
				decoderTicks(10)
				r.wire.keyframesOnly(t, mode.requests)
				if d.feeds != 3 || d.pops != 1 || r.link.completed.Load() != 3 || r.link.decodeStats.count() != 1 || r.link.queueDrops.Load() != 0 {
					t.Fatal("idle refresh lost, replayed or counted a buffered picture")
				}

				// Another buffered P must not refill the exhausted budget.
				r.send(1, false)
				decoderTicks(6)
				r.wire.keyframesOnly(t, mode.requests)
				// A request is not a loss: the next dependent picture is valid.
				d.stall = false
				r.send(2, false)
				if d.pops != 2 || r.link.decodeStats.count() != 2 {
					t.Fatal("idle refresh broke the reference chain")
				}
				decoderTicks(6)
				r.wire.keyframesOnly(t, mode.requests)
			})
		})
	}
}

func startDelayedLANFixture(codec byte, mode string) (*decodeRig, func(uint16, bool, bool)) {
	d := decoderSample(4, 4, "d3d11")
	if mode == "software" {
		d.path = "system-memory"
	}
	r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
		if mode != "legacy" {
			l.repair = newLANRepair()
			l.repair.enabled.Store(mode != "unnegotiated")
		}
		l.codecMask = codec
		l.openModern = func(int, int, int, bool, byte) (liveVideoDecoder, error) { return d, nil }
	})
	return r, func(id uint16, key, stall bool) {
		d.stall = stall
		if codec == 0 {
			r.send(id, key)
		} else {
			r.units <- sessionAccessUnit{id: id, data: proto.PackVideo(codec, key, []byte{42})}
			synctest.Wait()
		}
	}
}

// With a delayed transform, receipt of P3 and display of P2 can happen in
// the same call. Neither the local sequence nor the host watermark can
// distinguish this from a completed static desktop.
func TestSessionDecoderDelayedLANUpdate(t *testing.T) {
	for _, codec := range []byte{0, proto.HEVC, proto.AV1} {
		for _, mode := range []string{"delayed", "regular", "legacy", "software", "unnegotiated"} {
			t.Run(fmt.Sprintf("%d/%s", codec, mode), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, send := startDelayedLANFixture(codec, mode)
					defer r.cancel()
					send(65534, true, false)
					send(65535, false, mode != "regular")
					send(0, false, false)
					send(1, false, false)
					r.wire.keyframesOnly(t, 0)
					decoderTicks(1)
					requests := 0
					if mode == "delayed" {
						requests = 1
					}
					r.wire.keyframesOnly(t, requests)
					send(2, true, false)
					send(3, false, false)
					decoderTicks(6)
					r.wire.keyframesOnly(t, requests)
				})
			})
		}
	}
}

func TestSessionDecoderBufferedKeyTail(t *testing.T) {
	for _, codec := range []byte{0, proto.HEVC, proto.AV1} {
		for _, mode := range []string{"first", "refresh", "key and dependent", "software", "legacy", "unnegotiated"} {
			t.Run(fmt.Sprintf("%d/%s", codec, mode), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, send := startDelayedLANFixture(codec, mode)
					defer r.cancel()
					if mode == "refresh" {
						send(65534, true, false)
					}
					// The first output after this IDR may be the key itself,
					// not the final dependent picture submitted to drain it.
					send(65535, true, true)
					send(0, false, mode == "key and dependent")
					send(1, false, false)
					r.link.hostTail.Store(&liveHostTail{at: time.Now(), id: 1})
					r.wire.keyframesOnly(t, 0)
					decoderTicks(1)
					want := 0
					if mode == "first" || mode == "refresh" || mode == "key and dependent" {
						want = 1
					}
					r.wire.keyframesOnly(t, want)
					send(2, true, false)
					decoderTicks(6)
					r.wire.keyframesOnly(t, want)
				})
			})
		}
	}
}

func TestSessionDecoderDelimiterDrainsDelayedPicture(t *testing.T) {
	for _, mode := range []string{"caught up", "two owed", "still buffered", "delimiter and slice"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
					l.repair = newLANRepair()
					l.repair.enabled.Store(true)
				})
				defer r.cancel()
				r.send(1, true)
				d.stall = mode == "two owed"
				r.send(2, false)
				d.stall = true
				r.send(3, false)
				aud := []byte{0, 0, 1, 9, 0xf0}
				if mode == "delimiter and slice" {
					aud = append(aud, 0, 0, 0, 1, 0x41, 0xe0)
				}
				d.stall = mode == "still buffered"
				r.units <- sessionAccessUnit{id: 4, data: aud}
				synctest.Wait()
				decoderTicks(8)
				n := 3
				if mode == "caught up" {
					n = 0
				}
				r.wire.keyframesOnly(t, n)
			})
		})
	}
}

// A standalone codec delimiter can flush a previous picture without
// introducing a new one. Only recognize complete, unambiguous delimiters.
func TestSessionDecoderModernDelimiterDrainsKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		codec byte
		data  []byte
		want  int
	}{
		{"HEVC short prefix", proto.HEVC, []byte{0, 0, 1, 0x46, 1, 0x30}, 0},
		{"HEVC long prefix", proto.HEVC, []byte{0, 0, 0, 1, 0x46, 1, 0x10}, 0},
		{"HEVC and slice", proto.HEVC, []byte{0, 0, 1, 0x46, 1, 0x30, 0, 0, 1, 2, 1, 0xd0}, 1},
		{"HEVC unknown", proto.HEVC, []byte{0, 0, 1, 0x46, 1}, 1},
		{"AV1", proto.AV1, []byte{0x12, 0}, 0},
		{"AV1 and frame", proto.AV1, []byte{0x12, 0, 0x32, 1, 0x22}, 1},
		{"AV1 unknown", proto.AV1, []byte{0x12, 1}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
					l.repair = newLANRepair()
					l.repair.enabled.Store(true)
					l.codecMask = tc.codec
					l.openModern = func(int, int, int, bool, byte) (liveVideoDecoder, error) { return d, nil }
				})
				defer r.cancel()
				d.stall = true
				r.units <- sessionAccessUnit{id: 1, data: proto.PackVideo(tc.codec, true, []byte{42})}
				synctest.Wait()
				d.stall = false
				r.units <- sessionAccessUnit{id: 2, data: proto.PackVideo(tc.codec, false, tc.data)}
				synctest.Wait()
				if d.pops != 1 {
					t.Fatal("delayed key did not emerge")
				}
				decoderTicks(1)
				r.wire.keyframesOnly(t, tc.want)
			})
		})
	}
}

// A delimiter with no output must not start the modern codec watchdog.
// Conversely, if both the old P and a new key were buffered, a single
// output on the following delimiter cannot prove the key was displayed.
func TestSessionDecoderDelimiterAcrossKeys(t *testing.T) {
	for _, tc := range []struct {
		codec byte
		aud   []byte
	}{
		{0, []byte{0, 0, 1, 9, 0xf0}},
		{proto.HEVC, []byte{0, 0, 1, 0x46, 1, 0x10}},
		{proto.AV1, []byte{0x12, 0}},
	} {
		for _, delayed := range []bool{false, true} {
			t.Run(fmt.Sprintf("codec%d/delayed%t", tc.codec, delayed), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					d := decoderSample(4, 4, "d3d11")
					r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
						l.repair = newLANRepair()
						l.repair.enabled.Store(true)
						l.codecMask = tc.codec
						l.openModern = func(int, int, int, bool, byte) (liveVideoDecoder, error) { return d, nil }
					})
					defer r.cancel()
					send := func(id uint16, key, stall bool, au []byte) {
						d.stall = stall
						if tc.codec != 0 {
							au = proto.PackVideo(tc.codec, key, au)
						}
						r.units <- sessionAccessUnit{id: id, data: au}
						synctest.Wait()
					}
					idr := []byte{0, 0, 1, 0x65, 0xe0}
					send(1, true, false, idr)
					if !delayed {
						send(2, false, true, tc.aud)
						decoderTicks(7)
						r.wire.keyframesOnly(t, 0)
						return
					}
					send(2, false, true, []byte{0, 0, 1, 0x41, 0xe0})
					send(3, true, true, idr)
					send(4, false, false, tc.aud)
					decoderTicks(1)
					r.wire.keyframesOnly(t, 1)
					send(5, false, false, tc.aud)
					decoderTicks(7)
					r.wire.keyframesOnly(t, 1)
					if d.pops != 3 {
						t.Fatalf("wanted initial key, old P and new key, got %d outputs", d.pops)
					}
				})
			})
		}
	}
}

func TestSessionDecoderPFrameProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := decoderSample(4, 4, "system-memory")
		r := startDecodeRig(false, false, false, d.open, func(l *liveLink) {
			l.codecMask = proto.AV1 // AVC remains Annex B on a codec-negotiating link.
		})
		defer r.cancel()
		r.send(1, true)
		for id := uint16(2); id <= 20; id++ {
			// The decoder buffers several inputs across tick boundaries.
			time.Sleep(2 * liveDisplayIDRInterval / 5)
			d.stall = id%5 != 0
			r.send(id, false)
		}
		decoderTicks(6) // Last P produced pixels; a healthy still picture is quiet.
		r.wire.keyframesOnly(t, 0)
		if d.feeds != 20 || d.pops != 5 {
			t.Fatalf("stream feeds=%d pops=%d, want 20/5", d.feeds, d.pops)
		}
		d.stall = true
		r.send(21, false)
		decoderTicks(2)
		r.wire.keyframesOnly(t, 1)
		d.stall = false
		r.send(22, false)
		decoderTicks(6) // Real output cancels the remaining retries.
		r.wire.keyframesOnly(t, 1)

		d.stall = true
		aud := []byte{0, 0, 0, 1, 0x09, 0xf0}
		r.receive(t, liveTestFragment(23, 0, 1, aud))
		decoderTicks(6) // An access unit delimiter alone has no pixels to recover.
		r.wire.keyframesOnly(t, 1)
		r.receive(t, liveTestFragment(24, 0, 1, append(aud, 0, 0, 0, 1, 0x41)))
		decoderTicks(6)
		r.wire.keyframesOnly(t, 4) // A later stalled picture has a fresh budget.
	})
}

func TestSessionDecoderStillPictureRefresh(t *testing.T) {
	for _, mode := range []string{
		"startup", "LAN watch", "video only", "incomplete tail", "late tail", "buffered", "fallback",
		"throttled gap", "off-tick gap", "incomplete replies", "buffered replies", "normal stream",
	} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "system-memory")
				videoOnly := mode == "video only"
				r := startDecodeRig(mode == "LAN watch" || videoOnly, videoOnly, false, d.open)
				defer r.cancel()
				advance := decoderTicks
				receive := func(id, index, count uint16) {
					r.receive(t, liveTestFragment(id, index, count, []byte{0, 0, 1, 0x65}))
				}
				want := 3
				switch mode {
				case "video only":
					want = 0
				case "incomplete tail", "late tail":
					receive(65535, 0, 1)
					receive(0, 0, 2)
					advance(1)
					r.wire.keyframesOnly(t, 0)
					if mode == "late tail" {
						receive(0, 1, 2)
						want = 0
					}
				case "buffered":
					r.send(65535, true)
					d.stall = true
					r.send(0, true)
				case "fallback":
					r.send(0, true)
					r.link.presenter.fallbackGPU.Store(true)
				case "throttled gap":
					advance(1) // The startup request used this interval's allowance.
					r.send(65532, true)
					r.send(65534, false)
					r.wire.keyframesOnly(t, 1)
					advance(1) // No more packets: the suppressed gap request must survive.
					r.wire.keyframesOnly(t, 2)
					r.send(65535, true)
					want = 2
				case "off-tick gap":
					r.send(65532, true)
					time.Sleep(liveDisplayIDRInterval / 2)
					r.send(65534, false) // Immediate IDR request between ticker edges.
					advance(1)
					r.wire.keyframesOnly(t, 1)
					want = 4 // One loss request plus three actual idle retries.
				case "incomplete replies", "buffered replies":
					receive(65528, 0, 1)
					receive(65529, 0, 2)
					advance(2)
					r.wire.keyframesOnly(t, 1)
					d.stall = true
					count := uint16(2)
					if mode == "buffered replies" {
						count = 1
					}
					for id := 65530; id <= 65535; id++ {
						receive(uint16(id), 0, count)
						advance(2)
					}
					if d.pops != 1 {
						t.Fatal("replacement unexpectedly produced pixels")
					}
				case "normal stream":
					for id := 65528; id <= 65535; id++ {
						r.send(uint16(id), id%4 == 0)
						advance(1)
					}
					want = 0
				}
				advance(9)
				r.wire.keyframesOnly(t, want)
				d.stall = false
				receive(1, 0, 1)
				r.checkPath(t, "system-memory", true)
				advance(5)
				r.wire.keyframesOnly(t, want)
			})
		})
	}
}

func TestSessionLANBoundedDecoderWarmup(t *testing.T) {
	for _, mode := range []string{"started", "timeout", "cancel", "off"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				l := &liveLink{}
				if mode != "off" {
					l.decoderReady = make(chan struct{})
				}
				started := time.Now()
				want := time.Duration(0)
				switch mode {
				case "timeout":
					want = 120 * time.Millisecond
				case "started":
					d := decoderSample(4, 4, "d3d11")
					want = 15 * time.Millisecond
					go func() {
						time.Sleep(want)
						link := startDecodeRig(false, false, true, d.open, func(b *liveLink) { b.decoderReady = l.decoderReady })
						defer link.cancel()
					}()
				case "cancel":
					cancel()
				}
				err := l.waitDecoderReady(ctx)
				if (mode == "cancel") != errors.Is(err, context.Canceled) || time.Since(started) != want {
					t.Fatalf("registration waited %v, want %v: %v", time.Since(started), want, err)
				}
			})
		})
	}
}
