package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

func TestSessionDecoderLostWholeTail(t *testing.T) {
	for _, mode := range []string{"lost", "wrap", "arrives late", "old host", "stale", "untrusted jump", "wrong route", "unauthorized", "watch", "video only", "legacy report", "invalid", "partial and whole"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(mode == "watch", mode == "video only", true, d.open, func(l *liveLink) {
					l.presenter.model.quality.authorized = mode != "unauthorized"
					l.presenter.model.conn = directSessionConnection(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
					if mode != "wrong route" {
						l.gapTimer = time.NewTimer(time.Hour)
						l.gapTimer.Stop()
					}
				})
				defer r.cancel()
				base := uint16(65534)
				if mode == "wrap" {
					base++
				}
				r.send(base, true)
				tail := uint32(base+1) + 1
				switch mode {
				case "invalid":
					tail = 65537
				case "stale":
					tail = uint32(base)
				case "untrusted jump":
					tail = uint32(base+9) + 1
				case "old host":
					tail = 0
				}
				report := func() {
					r.link.applyPeerInfo([]byte(fmt.Sprintf("{\"videoTailV1\":%d}", tail)))
					synctest.Wait()
				}
				report()
				if mode == "partial and whole" {
					r.receive(t, liveTestFragment(base+1, 0, 2, []byte{0, 0, 1}))
				}
				decoderTicks(1)
				r.wire.keyframesOnly(t, 0)
				if mode == "arrives late" {
					r.send(base+1, false)
				}
				if mode == "legacy report" {
					r.link.applyPeerInfo([]byte("{}"))
				}
				decoderTicks(1)
				if mode != "lost" && mode != "wrap" && mode != "partial and whole" {
					decoderTicks(8)
					r.wire.keyframesOnly(t, 0)
					return
				}
				r.wire.keyframesOnly(t, 1)
				// A repeated or advancing watermark without decoder output
				// must not replenish the three-request idle allowance.
				for range 7 {
					report()
					decoderTicks(2)
				}
				r.wire.keyframesOnly(t, 3)
				if mode == "partial and whole" {
					r.receive(t, liveTestFragment(base+1, 1, 2, []byte{0x41}))
				} else {
					r.send(base+1, false)
				}
				if d.pops != 2 {
					t.Fatal("request invalidated an intact reference chain")
				}
				decoderTicks(3)
				r.wire.keyframesOnly(t, 3)
				tail = uint32(base+2) + 1
				report()
				decoderTicks(2)
				r.wire.keyframesOnly(t, 4)
			})
		})
	}
}

func TestSessionTailProbeExpiry(t *testing.T) {
	var p liveTailProbe
	now := time.Now()
	h := &liveHostTail{at: now, id: 12}
	for _, step := range []struct {
		ms         int
		last       uint16
		idle, want bool
	}{
		{0, 10, true, false}, {150, 10, true, false}, {500, 11, true, false},
		{999, 11, true, false}, {1000, 11, true, true}, {1250, 11, false, false},
		{1400, 11, true, false}, {2000, 11, true, true}, {3000, 11, true, false},
		{3200, 11, true, false},
	} {
		if got := p.missing(now.Add(time.Duration(step.ms)*time.Millisecond), h, step.last, step.idle); got != step.want {
			t.Fatalf("unexpected tail at %+v: %v", step, got)
		}
	}
}

func TestSessionLANWarmupQueue(t *testing.T) {
	l := &liveLink{}
	if l.queueCapacity(240) != 3 {
		t.Fatal("ordinary link had startup headroom")
	}
	l.decoderReady = make(chan struct{})
	for fps, want := range map[uint32]int{90: 7, 120: 9, 144: 10, 165: 11, 240: 16, ^uint32(0): 16} {
		if got := l.queueCapacity(fps); got != want {
			t.Fatalf("%d fps: cap=%d want %d", fps, got, want)
		}
	}
	for _, caughtUp := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			l := &liveLink{decoderReady: make(chan struct{})}
			q := make(chan sessionAccessUnit, l.queueCapacity(144))
			var id uint16
			err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
				id++
				if id == 11 {
					if len(q) != 10 || l.queueDrops.Load() != 0 {
						t.Fatal("lost the first reference during startup")
					}
					time.Sleep(liveWarmupWindow)
					if caughtUp {
						for range 8 {
							<-q
						}
					}
				}
				if id > 11 {
					return nil, io.EOF
				}
				nal := byte(0x41)
				if id == 1 {
					nal = 0x65
				}
				return liveTestFragment(id, 0, 1, []byte{0, 0, 1, nal}), nil
			}, q)
			want := uint64(8)
			if caughtUp {
				want = 0
			}
			if !errors.Is(err, io.EOF) || len(q) != 3 || (<-q).id != 9 || l.receiver.QueueLimit != 3 || l.queueDrops.Load() != want || l.receiver.TakePressureDrops() != want {
				t.Fatal("queue never returned to steady-state limit")
			}
		})
	}
}

type traceTestConn struct {
	net.Conn
	addr net.Addr
}

func (c traceTestConn) RemoteAddr() net.Addr { return c.addr }
func TestSessionLoopbackMetricsScope(t *testing.T) {
	l := &liveLink{ctrl: traceTestConn{addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}}
	t.Setenv("OGV_LOOPBACK_METRICS", "")
	if l.traceLoopback() {
		t.Fatal("trace enabled by default")
	}
	t.Setenv("OGV_LOOPBACK_METRICS", "1")
	if !l.traceLoopback() {
		t.Fatal("loopback trace disabled")
	}
	l.watchOnly = true
	if l.traceLoopback() {
		t.Fatal("watch trace enabled")
	}
	l.watchOnly = false
	for _, addr := range []net.Addr{nil, &net.TCPAddr{IP: net.IPv4(192, 168, 1, 1)}, &net.TCPAddr{IP: net.IPv4(203, 0, 113, 22)}, &net.UDPAddr{IP: net.IPv6loopback}} {
		l.ctrl = traceTestConn{addr: addr}
		if l.traceLoopback() {
			t.Fatalf("trace enabled for %v", addr)
		}
	}
}

// Exercise only the sender's encoder lifecycle, without a client or sockets.
// $env:OGV_TEST_TAIL_FIXTURE='1'; go test -v -count=20 -run '^TestMyGoTailFixture$' ./cmd/opengv
func TestMyGoTailFixture(t *testing.T) {
	if os.Getenv("OGV_TEST_TAIL_FIXTURE") != "1" {
		t.Skip("set OGV_TEST_TAIL_FIXTURE=1 to generate synthetic H.264 IDRs")
	}
	t.Chdir(t.TempDir()) // Keep native media.log out of the checkout.
	initial, replacement := encodeMyGoLiveStill(t)
	if !sessionHasIDR(initial) || !sessionHasIDR(replacement) || bytes.Equal(initial, replacement) {
		t.Fatalf("expected distinct synthetic IDRs: initial=%d replacement=%d bytes", len(initial), len(replacement))
	}
}

// Leave absolutely no fragment of ID 0 on the UDP socket. The independent
// control report must elicit an IDR; a repeat report after repair must not.
func TestMyGoWholeTailLoopback(t *testing.T) {
	testWholeTailLoopback(t, 16)
}

// No later submission can help the decoder drain this one replacement.
func TestMyGoSingleTailLoopback(t *testing.T) {
	testWholeTailLoopback(t, 1)
}

func testWholeTailLoopback(t *testing.T, replacements int) {
	t.Helper()
	if os.Getenv("OGV_TEST_TAIL") != "1" || os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Skip("set OGV_TEST_TAIL=1 and OGV_MYGO_TEST_CLIENT for the loopback video build")
	}
	exe, err := filepath.Abs(os.Getenv("OGV_MYGO_TEST_CLIENT"))
	if err != nil {
		t.Fatal(err)
	}
	var watermark atomic.Uint32
	var requests atomic.Uint32
	hooks := &mygoFixtureSwitch{
		onHeartbeat: func(ctrl net.Conn) error {
			b, err := json.Marshal(ident.PeerInfo{LimitedAssist: true, VideoTailV1: watermark.Load()})
			if err != nil {
				return err
			}
			return proto.WriteMsg(ctrl, proto.CtrlPeerInfo, proto.Blob(b))
		},
		onKeyframe: func() { requests.Add(1) },
	}
	initial, replacement := encodeMyGoLiveStill(t)
	s := startMinimizeSession(t, exe, hooks)
	burst := func(start uint16, au []byte, n int) {
		t.Logf("fixture pid=%d child pid=%d burst start=%d frames=%d", os.Getpid(), s.child.Pid, start, n)
		for i := range n {
			s.checkRunning(t, "sending tail burst")
			if err := sendMyGoFixtureAU(s.video, s.dst, start+uint16(i), au); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second / fixtureFPS)
		}
	}
	burst(65520, initial, 16)
	watermark.Store(65536)
	before := s.wait(t, "initial stream ended at ID 65535", func(a, b loopbackReading) bool {
		return b.Received == 16 && b.Presented > 0 && sameMinimizeFrames(a, b)
	})
	count := requests.Load()
	start := time.Now()
	watermark.Store(1)
	const recovery = "lost ID 0 detected without any video datagram"
	waitIsolation(t, recovery, 4*time.Second, func() bool {
		s.checkRunning(t, recovery)
		return requests.Load() > count
	})
	t.Logf("whole-tail recovery request after %v including periodic heartbeat", time.Since(start).Round(time.Millisecond))
	burst(1, replacement, replacements)
	watermark.Store(uint32(replacements) + 1)
	after := s.wait(t, "replacement actually presented", func(a, b loopbackReading) bool {
		return b.Received == 16+uint64(replacements) && b.Decoded > before.Decoded && b.Presented > before.Presented && sameMinimizeFrames(a, b)
	})
	if replacements == 1 && (after.Decoded != before.Decoded+1 || after.Presented != before.Presented+1) {
		t.Fatalf("expected one decoded and presented replacement: decoded=%d presented=%d", after.Decoded-before.Decoded, after.Presented-before.Presented)
	}
	t.Logf("replacement: received=%d decoded=%d presented=%d", after.Received-before.Received, after.Decoded-before.Decoded, after.Presented-before.Presented)
	if got := requests.Load() - count; got != 1 {
		t.Fatalf("wanted one repair request, got %d", got)
	}
	s.close(t)
}
