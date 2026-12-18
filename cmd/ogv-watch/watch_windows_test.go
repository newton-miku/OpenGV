//go:build windows && mygo_retained

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"opengv/internal/desktopcore"
	"opengv/internal/lanlink"
	"opengv/internal/nat"
	"opengv/internal/proto"
	"opengv/internal/streamhud"
)

// Like a socket already inside Read/Write, these calls only unblock on
// Close, not just because their context was cancelled.
type stalledWatchLink struct {
	closed  chan struct{}
	video   chan []byte
	control chan nat.DesktopMessage
	writes  chan uint32
}

func (l *stalledWatchLink) Close() { close(l.closed) }

func (l *stalledWatchLink) ReadVideoFragment(context.Context) ([]byte, error) {
	select {
	case pkt := <-l.video:
		return pkt, nil
	case <-l.closed:
		return nil, io.EOF
	}
}

func (l *stalledWatchLink) ReadControl(context.Context) (nat.DesktopMessage, error) {
	select {
	case m := <-l.control:
		return m, nil
	case <-l.closed:
		return nat.DesktopMessage{}, io.EOF
	}
}

func (l *stalledWatchLink) WriteControl(_ context.Context, typ uint32, body []byte) error {
	if len(body) != 0 {
		return errors.New("unexpected control payload")
	}
	l.writes <- typ
	if typ == proto.CtrlPing {
		<-l.closed
		return io.ErrClosedPipe
	}
	return nil
}

func TestWatchShutdownInterruptsBlockedIO(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"window closes", context.Canceled},
		{"unsolicited switch", lanlink.ErrIncompatible},
		{"decoder stops", errDecode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				link := &stalledWatchLink{
					closed: make(chan struct{}), video: make(chan []byte, 1),
					control: make(chan nat.DesktopMessage, 1), writes: make(chan uint32, 3),
				}
				link.control <- nat.DesktopMessage{Type: proto.CtrlPeerInfo}
				idr := []byte{0, 0, 1, 0x65}
				hdr := proto.VideoFragHdr{FrameID: 7, FragCount: 1, PayloadLen: uint16(len(idr))}
				link.video <- append(hdr.Marshal(), idr...)
				failed, stopped := make(chan struct{}), make(chan struct{})
				decode := func(ctx context.Context, _ proto.ServerInfo, q <-chan desktopcore.AccessUnit, request func() error) error {
					defer close(stopped)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case au := <-q:
						if au.ID != 7 || !bytes.Equal(au.Data, idr) {
							return errors.New("unexpected access unit")
						}
					}
					if err := request(); err != nil {
						return err
					}
					select {
					case <-failed:
						return errDecode
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				f := &feed{report: func(streamhud.Sample) { t.Error("late HUD update") }}
				done := make(chan error, 1)
				go func() { done <- f.play(ctx, link, proto.ServerInfo{}, decode) }()
				synctest.Wait()
				time.Sleep(time.Second)
				synctest.Wait()
				if len(link.writes) != 2 || <-link.writes != proto.CtrlKeyframe || <-link.writes != proto.CtrlPing {
					t.Fatal("expected just keyframe request and blocked ping")
				}
				switch tc.want {
				case context.Canceled:
					cancel()
				case lanlink.ErrIncompatible:
					link.control <- nat.DesktopMessage{Type: proto.CtrlDisplaySwitched}
				case errDecode:
					close(failed)
				}
				synctest.Wait()
				select {
				case err := <-done:
					if !errors.Is(err, tc.want) || len(link.writes) != 0 {
						t.Fatalf("wrong shutdown cause or extra write: %v", err)
					}
				default:
					t.Fatal("shutdown waited for a socket deadline")
				}
				select {
				case <-stopped:
				default:
					t.Fatal("decoder still running")
				}
			})
		})
	}
}

func TestWatchHeartbeatDeadlines(t *testing.T) {
	const runFor = firstTimeout + time.Second/2
	finished := errors.New("finished")
	for _, tc := range []struct {
		reply, picture bool
		want           error
		after          time.Duration
	}{
		{false, false, lanlink.ErrUnreachable, time.Second + pongTimeout},
		{true, false, context.DeadlineExceeded, firstTimeout},
		{true, true, finished, runFor}, // A static picture is not a lost link.
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeoutCause(t.Context(), runFor, finished)
			defer cancel()
			video := new(testRenderer)
			defer video.Close()
			f := &feed{submit: video.Submit, ready: func() {}, report: func(streamhud.Sample) {}}
			if tc.picture {
				f.publish(2, 2, watchFrame{pixels: make([]byte, 6)})
			}
			pongs := make(chan time.Time, 1)
			start := time.Now()
			sent := 0
			err := f.heartbeat(ctx, pongs, func() error {
				sent++
				if tc.reply {
					pongs <- time.Now()
				}
				return nil
			})
			if !errors.Is(err, tc.want) || time.Since(start) != tc.after || !tc.reply && sent != 1 {
				t.Fatalf("reply=%t picture=%t: %d pings, %v at %s", tc.reply, tc.picture, sent, err, time.Since(start))
			}
		})
	}
}

func TestWatchUnitRejectsUnnegotiatedCodec(t *testing.T) {
	var order desktopcore.Order
	idr := []byte{0, 0, 1, 0x65}
	for _, data := range [][]byte{nil, []byte("OGV"), proto.PackVideo(proto.AV1, true, idr), proto.PackVideo(proto.HEVC, true, idr)} {
		body, key, request, err := watchUnit(&order, desktopcore.AccessUnit{ID: 1, Data: data})
		if !errors.Is(err, lanlink.ErrIncompatible) || body != nil || key || request {
			t.Fatal("unexpected data reached the H.264 decoder or triggered a keyframe request")
		}
	}
	body, key, request, err := watchUnit(&order, desktopcore.AccessUnit{ID: 1, Data: idr})
	if err != nil || !key || request || !bytes.Equal(body, idr) {
		t.Fatal("rejected data advanced the sequence gate")
	}
	body, key, request, err = watchUnit(&order, desktopcore.AccessUnit{ID: 3, Data: []byte{0, 0, 1, 0x41}})
	if err != nil || key || !request || body != nil {
		t.Fatal("a lost reference picture should still request a keyframe")
	}
}

// A single in-memory 2x2 NV12 picture. An accepted IDR need not immediately
// result in output, e.g. while the decoder is buffering.
type stillWatchCodec struct {
	pixels                 [6]byte
	sharing, buffer, ready bool
}

func (c *stillWatchCodec) ShareFrames(on bool)     { c.sharing = on }
func (c *stillWatchCodec) Feed([]byte)             { c.ready = !c.buffer }
func (c *stillWatchCodec) Pop()                    { c.ready = false }
func (*stillWatchCodec) TakeRecoveryRequest() bool { return false }
func (*stillWatchCodec) RecoveryError() error      { return nil }

func (*stillWatchCodec) TakeTexture() (uintptr, uint64, int, int) {
	return 0, 0, 0, 0
}

func (c *stillWatchCodec) NextRawSized() (unsafe.Pointer, int, int, int, bool) {
	return unsafe.Pointer(&c.pixels[0]), 2, 2, len(c.pixels), c.ready
}

func TestWatchStopWithQueuedWork(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	hidden := make(chan bool, 1)
	hidden <- false
	queue := make(chan desktopcore.AccessUnit, 1)
	queue <- desktopcore.AccessUnit{ID: 1, Data: []byte{0, 0, 1, 0x65}}
	cancel() // Both a restore and a frame are ready when the session ends.
	f := feed{hidden: hidden}
	err := f.decodeFrames(ctx, queue, nil, new(stillWatchCodec), 2, 2, false)
	if !errors.Is(err, context.Canceled) || len(queue) != 1 || len(hidden) != 1 {
		t.Fatal("decoder consumed queued work after cancellation", err)
	}
}

type stillWatchLink struct {
	stalledWatchLink
	requests []time.Time
}

func (l *stillWatchLink) WriteControl(_ context.Context, typ uint32, body []byte) error {
	if len(body) != 0 {
		return errors.New("unexpected watch payload")
	}
	switch typ {
	case proto.CtrlPing:
		l.control <- nat.DesktopMessage{Type: proto.CtrlPong}
	case proto.CtrlKeyframe:
		l.requests = append(l.requests, time.Now())
	default:
		return errors.New("unexpected watch control")
	}
	return nil
}

func TestWatchRefreshOnStillDesktop(t *testing.T) {
	for _, scenario := range []string{
		"missing first frame", "incomplete last frame", "late completion",
		"buffered recovery", "renderer fallback", "throttled gap", "buffered key",
		"incomplete replies", "buffered replies", "normal stream", "restore idle desktop",
	} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				hidden := make(chan bool, 1)
				video := new(testRenderer)
				defer video.Close()
				f := &feed{submit: video.Submit, hidden: hidden, ready: func() {}, report: func(streamhud.Sample) {}}
				dec := new(stillWatchCodec)
				var codec watchCodec = dec
				if scenario == "renderer fallback" {
					shared := new(traceWatchCodec)
					codec, dec = shared, &shared.stillWatchCodec
				}
				link := &stillWatchLink{stalledWatchLink: stalledWatchLink{
					closed: make(chan struct{}), video: make(chan []byte, 1), control: make(chan nat.DesktopMessage, 1),
				}}
				done := make(chan error, 1)
				decode := func(ctx context.Context, _ proto.ServerInfo, queue <-chan desktopcore.AccessUnit, request func() error) error {
					return f.decodeFrames(ctx, queue, request, codec, 2, 2, true)
				}
				go func() { done <- f.play(ctx, link, proto.ServerInfo{}, decode) }()
				synctest.Wait()
				fragment := func(id, index, count uint16, nal byte) {
					hdr := proto.VideoFragHdr{FrameID: id, FragIdx: index, FragCount: count, PayloadLen: 4}
					link.video <- append(hdr.Marshal(), 0, 0, 1, nal)
					synctest.Wait()
				}
				push := func(id uint16, nal byte) { fragment(id, 0, 1, nal) }
				advance := func(n int) { time.Sleep(time.Duration(n) * 500 * time.Millisecond); synctest.Wait() }
				want := 2 // Two retry ticks without any new access units.
				switch scenario {
				case "missing first frame":
					fragment(1, 0, 2, 0x65)
				case "incomplete last frame", "late completion":
					// An older duplicate after wrap must not hide a missing tail.
					push(65535, 0x65)
					fragment(0, 0, 2, 0x41)
					push(65535, 0x65)
					want = 1
					if scenario == "late completion" {
						time.Sleep(550 * time.Millisecond)
						fragment(0, 1, 2, 0x41)
						if f.decoded.Load() != 2 {
							t.Fatal("late fragment did not complete the picture")
						}
						want = 0
					}
				case "buffered recovery":
					push(1, 0x65)
					push(3, 0x41) // Gap: request an IDR immediately.
					dec.buffer = true
					push(4, 0x65)
					want++
				case "renderer fallback":
					push(1, 0x65)
					push(2, 0x41)
					if !dec.sharing || video.latest.Handle == 0 {
						t.Fatal("expected sharing after the first frame")
					}
					video.latest.OnFailure(errors.New("texture import failed"))
					if !f.fallback.Load() {
						t.Fatal("shared import failure did not request NV12")
					}
				case "throttled gap":
					advance(1)
					push(1, 0x65)
					push(3, 0x41)
					advance(1) // Expect both requests, one full interval apart.
					push(4, 0x65)
				case "buffered key":
					push(1, 0x65)
					dec.buffer = true
					push(2, 0x65)
				case "incomplete replies", "buffered replies":
					push(65528, 0x65)
					fragment(65529, 0, 2, 0x41)
					advance(2)
					if len(link.requests) != 1 {
						t.Fatal("expected a single request after the incomplete tail")
					}
					dec.buffer = true
					count := uint16(2)
					if scenario == "buffered replies" {
						count = 1
					}
					for id := 65530; id <= 65535; id++ {
						fragment(uint16(id), 0, count, 0x65)
						advance(2)
					}
					if f.decoded.Load() != 1 {
						t.Fatal("replacement unexpectedly produced pixels")
					}
					want = 3
				case "restore idle desktop":
					push(65532, 0x65)
					first := video.draw(t)
					hidden <- true
					synctest.Wait()
					for id := 65533; id <= 65535; id++ {
						dec.pixels[0] = byte(id)
						push(uint16(id), 0x41)
					}
					if f.decoded.Load() != 1 || video.latest != first {
						t.Fatal("hidden decoder kept publishing to the renderer")
					}
					dec.pixels[0] = 0 // Pop permits the decoder to reuse its bytes.
					hidden <- false
					synctest.Wait()
					last := video.draw(t)
					if f.decoded.Load() != 2 || last == first || len(last.NV12) != 6 || last.NV12[0] != 255 {
						t.Fatal("restore did not deliver the newest NV12 picture without a new packet")
					}
					want = 0
				case "normal stream":
					for id := 65528; id <= 65535; id++ {
						nal := byte(0x41)
						if id%4 == 0 {
							nal = 0x65
						}
						push(uint16(id), nal)
						advance(1)
					}
					want = 0
				}
				time.Sleep(1100 * time.Millisecond)
				synctest.Wait()
				if len(link.requests) != want {
					t.Fatalf("got %d refresh requests, want %d", len(link.requests), want)
				}
				for i := 1; i < len(link.requests); i++ {
					if link.requests[i].Sub(link.requests[i-1]) < 500*time.Millisecond {
						t.Fatal("unthrottled refresh")
					}
				}
				before := f.decoded.Load()
				dec.buffer = false
				push(5, 0x65)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if f.decoded.Load() != before+1 || len(link.requests) != want ||
					f.fallback.Load() && (dec.sharing || video.latest.Handle != 0 || len(video.latest.NV12) != 6) {
					t.Fatal("did not settle on a usable still picture")
				}
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal("decoder did not stop on cancellation")
				}
			})
		})
	}
}
