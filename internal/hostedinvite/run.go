package hostedinvite

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

const (
	approvalLimit    = 90 * time.Second
	negotiationLimit = 90 * time.Second
	activeLimit      = 30 * time.Minute
	maxAccessUnit    = 8 << 20
)

// Run is one round per explicit local create action. It never reconnects or
// grants native admission. Every worker and the native lease are closed before
// the terminal event; only invited carries the fragment, never a diagnostic.
func Run(parent context.Context, c Config, acquire Acquire, update func(Event)) (err error) {
	if update == nil {
		return errConfig
	}
	defer func() {
		err = publicError(err)
		update(Event{State: "closed", Message: eventReason(err)})
		if err == errClosed {
			err = nil
		}
	}()
	if parent == nil || acquire == nil || c.Validate() != nil {
		return errConfig
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(errClosed)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	update(Event{State: "creating"})
	s, err := dialSignal(ctx, c, cancel)
	if err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	defer func() { cancel(err); s.close(signalReason(err)) }()
	fragment, parts, ttl, err := s.invite(ctx)
	if err != nil {
		return err
	}
	defer clear(parts.Key[:])
	expires := time.Now().Add(time.Duration(ttl) * time.Second)
	update(Event{State: "invited", ExpiresAt: expires, Done: ctx.Done(), URL: c.ViewerBase + fragment})
	fragment, parts.Ticket = "", ""
	join, err := s.next(ctx, "joined", expires)
	if err != nil {
		return err
	}
	if !verify(parts.Key[:], "join", parts.Room, "", join.proof) {
		return errInvalid
	}
	m, release, err := admit(ctx, cancel, acquire, update)
	if err != nil {
		return err
	}
	return serve(ctx, cancel, m, release, s, parts.Room, parts.Key[:], update)
}

func publicError(e error) error {
	switch e {
	case nil, errConfig, errInvalid, errSignal, errDenied, errExpired, errMedia, errRTC, errClosed, errBusy:
		return e
	}
	if errors.Is(e, context.DeadlineExceeded) {
		return errExpired
	}
	return errClosed
}

// During admission, cancel must unblock native Dial immediately. Once admitted,
// detach the interrupt until orderly release so Reset can reach the native host
// before its sockets (and the UI's ephemeral listener) are destroyed.
func admit(ctx context.Context, cancel context.CancelCauseFunc, acquire Acquire, update func(Event)) (Media, func(), error) {
	if ctx.Err() != nil {
		return nil, nil, context.Cause(ctx)
	}
	lease, release := context.WithCancel(context.WithoutCancel(ctx))
	interrupt := context.AfterFunc(ctx, release)
	timer := time.AfterFunc(approvalLimit, func() { cancel(errExpired) })
	var waiting atomic.Bool
	m, e := acquire(lease, func() {
		if ctx.Err() == nil && waiting.CompareAndSwap(false, true) {
			update(Event{State: "waiting"})
		}
	})
	timedOut := !timer.Stop()
	interrupt()
	if e != nil || m == nil || !waiting.Load() || ctx.Err() != nil || timedOut {
		if m != nil {
			m.Close()
		}
		release()
		if timedOut {
			return nil, nil, errExpired
		}
		if ctx.Err() != nil {
			return nil, nil, context.Cause(ctx)
		}
		return nil, nil, errDenied
	}
	return m, release, nil
}

func validInfo(info webnative.Info) bool {
	return info.Width > 0 && info.Width <= 8192 && info.Height > 0 && info.Height <= 8192 && proto.ValidNV12Dimensions(uint32(info.Width), uint32(info.Height)) && info.FPS > 0 && info.FPS <= 240
}

func serve(ctx context.Context, cancel context.CancelCauseFunc, m Media, release func(), s *signalConn, room string, key []byte, update func(Event)) (err error) {
	gate := &inputGate{ctx: ctx, send: m.Input}
	var sink atomic.Pointer[peerConn]
	var pump sync.WaitGroup
	profile := make(chan streamProfile, 1)
	pumpCtx, pumpEnd := context.WithCancel(context.WithoutCancel(ctx))
	defer func() {
		cancel(err)
		gate.stop()
		pumpEnd()
		m.Close()
		release()
		if p := sink.Load(); p != nil {
			p.close()
		}
		pump.Wait()
	}()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if s.request("approve", "approved") != nil {
		return errSignal
	}
	until := time.Now().Add(negotiationLimit)
	neg, stop := context.WithDeadlineCause(ctx, until, errExpired)
	defer stop()
	approved, e := s.next(neg, "approved", until)
	if e != nil {
		return e
	}
	offer, e := s.next(neg, "offer", until)
	if e != nil {
		return e
	}
	if !verify(key, "offer", room, offer.sdp, offer.proof) {
		return errInvalid
	}
	if start, ok := m.(VideoStarter); ok {
		tier, e := offerTier(offer.sdp)
		if e != nil {
			return e
		}
		if e := start.StartVideo(neg, tier); e != nil {
			if neg.Err() != nil {
				return context.Cause(neg)
			}
			return errMedia
		}
	}
	info := m.Info()
	if !validInfo(info) {
		return errMedia
	}
	pump.Add(1)
	go func() {
		defer pump.Done()
		var observed streamProfile
		var observedKey bool
		_ = m.Pump(pumpCtx, func(key bool, au []byte) error {
			if ctx.Err() != nil {
				return nil
			}
			if len(au) == 0 || len(au) > maxAccessUnit || key != proto.HasAnnexBIDR(au) {
				cancel(errMedia)
				return nil
			}
			if key {
				p, ok := keyProfile(au)
				if !ok || (observedKey && p != observed) {
					cancel(errMedia)
					return nil
				}
				if !observedKey {
					observed, observedKey = p, true
					profile <- p
				}
			}
			if p := sink.Load(); p != nil {
				if e := p.frame(key, au); e != nil {
					cancel(e)
				}
			}
			return nil
		})
		cancel(errMedia)
	}()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}

	var src streamProfile
	select {
	case <-neg.Done():
		return context.Cause(neg)
	case src = <-profile:
	}
	codec, e := parseOffer(offer.sdp, src, info)
	if e != nil {
		return e
	}
	p, e := newPeer(ctx, cancel, m, gate, codec, approved.servers, s.loop)
	if e != nil {
		return e
	}
	sink.Store(p)
	answer, e := p.answer(neg, offer.sdp, codec)
	if e != nil {
		return e
	}
	if neg.Err() != nil {
		return context.Cause(neg)
	}
	if s.send(map[string]string{"type": "answer", "sdp": answer, "mac": rawURL.EncodeToString(mac(key, "answer", room, answer))}) != nil {
		return errSignal
	}
	activeUntil := time.Now().Add(activeLimit)
	select {
	case <-p.connected:
	case <-neg.Done():
		return context.Cause(neg)
	}
	p.live.Store(true)
	if e = p.requestIDR(); e != nil {
		return e
	}
	for _, ready := range []<-chan struct{}{p.channel, p.first} {
		select {
		case <-ready:
		case <-neg.Done():
			return context.Cause(neg)
		}
	}
	if neg.Err() != nil {
		return context.Cause(neg)
	}
	stop()
	update(Event{State: "connected"})
	active := time.NewTimer(time.Until(activeUntil))
	defer active.Stop()
	select {
	case <-active.C:
		return errExpired
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func payloadString(pt webrtc.PayloadType) string { return strconv.Itoa(int(pt)) }
