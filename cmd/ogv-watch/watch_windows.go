//go:build windows && mygo_retained

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"opengv/internal/desktopcore"
	"opengv/internal/ident"
	"opengv/internal/lanlink"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

const (
	firstTimeout = 18 * time.Second
	pongTimeout  = 12 * time.Second
)

var errDecode = errors.New("watch: decoder unavailable")

// Dial exactly once. lanlink requires WatchReady before authentication;
// never retry a failed watch handshake as an ordinary control session.
func dialWatch(ctx context.Context, opts *lanlink.Options, self func() ident.PeerInfo) (*lanlink.Link, error) {
	if opts == nil {
		return nil, lanlink.ErrIncompatible
	}
	password := opts.Password
	opts.Password = "" // don't retain it in the window's options, even on early errors
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	addr, err := watchAddr(opts.Addr)
	if err != nil || !opts.WatchOnly || len(password) > lanlink.MaxPasswordLen {
		return nil, lanlink.ErrIncompatible
	}
	// Announce only the capability this viewer implements, even if the
	// regular client starts advertising more features in SelfPeer.
	me := self()
	identity, err := json.Marshal(ident.PeerInfo{
		DeviceID: me.DeviceID, DeviceName: me.DeviceName, Version: me.Version, OS: me.OS,
		MediaBindingV1: true,
	})
	if err != nil {
		return nil, err
	}
	link, err := lanlink.Dial(ctx, lanlink.Options{
		Addr: addr, WatchOnly: true, Password: password, Identity: identity, OnWait: opts.OnWait,
	})
	if err != nil && ctx.Err() != nil {
		// Cancellation during consent closes the TCP connection.
		return nil, context.Cause(ctx)
	}
	return link, err
}

// Use the same consent flow, fragment assembler, three-slot queue and
// sequence gate as OpenGV. No input channel, clipboard, audio sink or tools.
func (f *feed) watch(parent context.Context, opts *lanlink.Options) error {
	link, err := dialWatch(parent, opts, ident.SelfPeer)
	if err != nil {
		return err
	}
	f.trace = newWatchTrace(link.Addr(), os.Stdout)
	return f.play(parent, link, link.Setup().Server, f.decode)
}

type watchLink interface {
	ReadVideoFragment(context.Context) ([]byte, error)
	ReadControl(context.Context) (nat.DesktopMessage, error)
	WriteControl(context.Context, uint32, []byte) error
	Close()
}

type watchDecoder func(context.Context, proto.ServerInfo, <-chan desktopcore.AccessUnit, func() error) error

func (f *feed) play(parent context.Context, link watchLink, server proto.ServerInfo, decode watchDecoder) error {
	if err := context.Cause(parent); err != nil {
		link.Close()
		return err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	var wg sync.WaitGroup
	queue := make(chan desktopcore.AccessUnit, 3)
	wg.Go(func() {
		for ctx.Err() == nil {
			data, err := link.ReadVideoFragment(ctx)
			if err != nil {
				cancel(err)
				return
			}
			valid, completed, evicted, _ := f.receiver.Push(data, queue)
			if valid {
				f.bytes.Add(uint64(len(data)))
			}
			if completed {
				f.completed.Add(1)
			}
			if evicted != 0 {
				f.evicted.Add(evicted)
			}
		}
	})
	pongs := make(chan time.Time, 1)
	wg.Go(func() {
		for ctx.Err() == nil {
			message, err := link.ReadControl(ctx)
			if err != nil {
				cancel(err)
				return
			}
			switch message.Type {
			case proto.CtrlPeerInfo:
				// Optional metadata cannot change the negotiated scope.
				continue
			case proto.CtrlPong:
				select {
				case pongs <- time.Now():
				default:
				}
			default:
				// This viewer never requests display switches or punch offers.
				cancel(lanlink.ErrIncompatible)
				return
			}
		}
	})
	send := func(typ uint32) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return link.WriteControl(ctx, typ, nil)
	}
	wg.Go(func() {
		if ctx.Err() == nil {
			cancel(decode(ctx, server, queue, func() error { return send(proto.CtrlKeyframe) }))
		}
	})
	wg.Go(func() {
		cancel(f.heartbeat(ctx, pongs, func() error { return send(proto.CtrlPing) }))
	})

	// A pending socket read or write does not wake on ctx.Done alone.
	// Keep the closer independent of both writers, then join every worker.
	<-ctx.Done()
	link.Close()
	wg.Wait()
	return context.Cause(ctx)
}

func (f *feed) heartbeat(ctx context.Context, pongs <-chan time.Time, ping func() error) error {
	start := time.Now()
	m := meter{start: start, at: start}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var sent time.Time
	var rtt time.Duration
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case received := <-pongs:
			if !sent.IsZero() && !received.Before(sent) {
				rtt = received.Sub(sent)
				sent = time.Time{}
			}
		case <-tick.C:
			now := time.Now()
			if !sent.IsZero() && now.Sub(sent) >= pongTimeout {
				return lanlink.ErrUnreachable
			}
			if f.decoded.Load() == 0 && now.Sub(start) >= firstTimeout {
				return context.DeadlineExceeded
			}
			if sent.IsZero() {
				sent = now
				if err := ping(); err != nil {
					return err
				}
			}
			if ctx.Err() == nil {
				f.report(m.sample(f, now, false, rtt))
			}
			rtt = 0
		}
	}
}

// Only untagged H.264 was negotiated. Reject a foreign or malformed tag
// before inspecting its payload for an IDR or advancing the sequence gate.
func watchUnit(order *desktopcore.Order, au desktopcore.AccessUnit) (body []byte, key, request bool, err error) {
	codec, key, body := proto.UnpackVideo(au.Data)
	if codec != 0 || len(body) == 0 {
		return nil, false, false, lanlink.ErrIncompatible
	}
	if decode, request := order.Accept(au.ID, key); !decode {
		return nil, false, request, nil
	}
	return body, key, false, nil
}

func (f *feed) decode(ctx context.Context, s proto.ServerInfo, queue <-chan desktopcore.AccessUnit, keyframe func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	uninit, err := media.OpenCOM()
	if err != nil {
		return errDecode
	}
	defer uninit()
	if media.StartFoundation() != nil {
		return errDecode
	}
	defer media.StopFoundation()
	w, h := int(s.Width), int(s.Height)
	dec, err := media.OpenDecoderPreferred(w, h, int(s.FPS), true)
	if err != nil {
		return errDecode
	}
	defer dec.Close()
	share := os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1" && os.Getenv("MYGO_GPU") != "0"
	return f.decodeFrames(ctx, queue, keyframe, dec, w, h, share)
}

// Keep the entire decode loop on the owning thread. Tests can exercise its
// timers and output handling without starting COM, Media Foundation or a GPU.
type watchCodec interface {
	ShareFrames(bool)
	Feed([]byte)
	TakeRecoveryRequest() bool
	RecoveryError() error
	TakeTexture() (uintptr, uint64, int, int)
	NextRawSized() (unsafe.Pointer, int, int, int, bool)
	Pop()
}

func (f *feed) decodeFrames(ctx context.Context, queue <-chan desktopcore.AccessUnit, keyframe func() error,
	dec watchCodec, w, h int, allowShared bool) error {
	const refreshInterval = 500 * time.Millisecond
	var order desktopcore.Order
	var requested time.Time
	var refresh desktopcore.IdleRefresh
	var needKey, shared bool
	out := watchOutput{
		closeTexture: func(handle uintptr) { syscall.CloseHandle(syscall.Handle(handle)) },
		present: func(frame watchFrame) {
			if f.trace != nil {
				f.pool.OnPresented = f.trace.onPresented(frame.serial)
			}
			if frame.handle == 0 {
				f.publish(f.pool.NV12(w, h, frame.pixels, &f.drawn, &f.presented))
				return
			}
			f.publish(f.pool.New(w, h, frame.handle, frame.id, &f.drawn, &f.presented, func() { f.fallback.Store(true) }))
			if !shared {
				shared = true
				log.Print("OpenGV shared D3D11 video")
			}
		},
	}
	defer out.discard()
	retry := time.NewTicker(refreshInterval)
	defer retry.Stop()
	for ctx.Err() == nil {
		var body []byte
		var retryNow, requestNow bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case hidden := <-f.hidden:
			if ctx.Err() == nil {
				out.setHidden(hidden)
				if f.trace != nil {
					f.trace.hidden.Store(hidden)
				}
			}
			continue
		case au := <-queue:
			data, key, request, err := watchUnit(&order, au)
			if err != nil {
				return err
			}
			body = data
			needKey = needKey || request || key
			requestNow = request
		case <-retry.C:
			retryNow = true
		}
		// A failed texture restore also needs a replacement on an idle
		// desktop. Switch to NV12 once; the fallback flag stays set.
		if allowShared && f.fallback.Load() {
			allowShared, needKey, requestNow = false, true, true
		}
		if body != nil {
			dec.ShareFrames(allowShared && f.decoded.Load() != 0)
			dec.Feed(body)
		}
		if dec.TakeRecoveryRequest() {
			order.Lost()
			needKey, requestNow = true, true
		}
		if dec.RecoveryError() != nil {
			return errDecode
		}
		for ctx.Err() == nil {
			var frame watchFrame
			handle, id, tw, th := dec.TakeTexture()
			if handle != 0 {
				if tw != w || th != h {
					out.closeTexture(handle)
					dec.Pop()
					return errDecode
				}
				frame = watchFrame{handle: handle, id: id}
			} else {
				ptr, rw, rh, n, ok := dec.NextRawSized()
				if !ok {
					break
				}
				if ptr == nil || rw != w || rh != h || n != w*h*3/2 {
					dec.Pop()
					return errDecode
				}
				frame = watchFrame{pixels: unsafe.Slice((*byte)(ptr), n)}
			}
			if f.trace != nil {
				f.trace.decodedFrame(&frame)
			}
			out.put(frame)
			dec.Pop()
			// Feeding an IDR is not proof of output: it may be buffered.
			needKey, requestNow = false, false
			refresh = desktopcore.IdleRefresh{}
		}
		if time.Since(requested) < refreshInterval {
			continue // Don't spend the idle budget on an unsendable request.
		}
		if retryNow && refresh.Due(&f.receiver, needKey || f.decoded.Load() == 0) {
			requestNow = true
		}
		if requestNow && ctx.Err() == nil {
			requested = time.Now()
			if err := keyframe(); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
