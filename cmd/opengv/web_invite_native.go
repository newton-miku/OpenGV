package main

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"

	"opengv/internal/host"
	"opengv/internal/hostedinvite"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

var (
	errWebNativeBusy = errors.New("web invite: local role occupied")
	errWebNativeDown = errors.New("web invite: local assistance unavailable")
	errWebNativeDeny = errors.New("web invite: local assistance not approved")
)

// Only the loopback adapter sees the temporary native address and password.
// A native decision is bound to one concrete host.ConsentRequest, not an IP.
type webInviteNativeHost interface {
	AssistanceAddress() string
	Password() string
	decision() func(bool) bool
	roleBusy() bool
	seal()
	Close()
}

type loopbackInviteHost struct {
	*host.Host
	busy atomic.Bool
}

func (h *loopbackInviteHost) decision() func(bool) bool {
	r := h.PendingConsent()
	if r == nil || r.WatchOnly() {
		return nil
	}
	return r.Answer
}

func (h *loopbackInviteHost) roleBusy() bool { return h.busy.Load() }
func (h *loopbackInviteHost) seal()          { h.SetEnabled(false) }

func startWebInviteHost() (webInviteNativeHost, error) {
	w := new(loopbackInviteHost)
	h, err := host.StartWebInviteAssistance(func() (func(), error) {
		lease, err := acquireSessionRole(true) // native host calls only after consent
		if errors.Is(err, errSessionRoleBusy) {
			w.busy.Store(true)
		}
		return lease, err
	})
	if err != nil {
		return nil, errWebNativeDown
	}
	w.Host = h
	return w, nil
}

type inviteNativeDial func(context.Context, string, string, func()) (hostedinvite.Media, error)
type inviteAsk func(func(bool) bool)
type inviteLocal func(context.Context, func(), inviteAsk) (hostedinvite.Media, error)

func realWebInviteLocal(ctx context.Context, waiting func(), ask inviteAsk) (hostedinvite.Media, error) {
	return acquireWebInviteLocal(ctx, waiting, ask, startWebInviteHost, func(ctx context.Context, addr, pw string, wait func()) (hostedinvite.Media, error) {
		s, err := webnative.DialInvite(ctx, addr, pw, wait)
		if err != nil {
			return nil, err
		}
		return s, nil
	})
}

func acquireWebInviteLocal(ctx context.Context, waiting func(), ask inviteAsk, start func() (webInviteNativeHost, error), dial inviteNativeDial) (hostedinvite.Media, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := start()
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			h.Close()
		}
	}()
	addr, pw := h.AssistanceAddress(), h.Password()
	ep, err := netip.ParseAddrPort(addr)
	if err != nil || ep.Addr().String() != "127.0.0.1" || ep.Port() == 0 || pw == "" || pw == "-" {
		return nil, errWebNativeDown
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	admit, cancel := context.WithCancel(ctx)
	defer cancel()
	var gate sync.Mutex
	var sawWait, answered, allowed bool
	m, dialErr := dial(admit, addr, pw, func() {
		decide := h.decision() // native host installs this pointer before AuthWait
		if sawWait || decide == nil || waiting == nil || ask == nil || admit.Err() != nil {
			cancel()
			return
		}
		sawWait = true
		waiting() // genuine AuthWait, not an approval
		ask(func(yes bool) bool {
			gate.Lock()
			defer gate.Unlock()
			if admit.Err() != nil || answered || !decide(yes) {
				return false
			}
			answered, allowed = true, yes
			return true
		})
	})
	gate.Lock()
	ok := answered && allowed
	gate.Unlock()
	if dialErr != nil || !sawWait || !ok || admit.Err() != nil || m == nil {
		if m != nil {
			m.Close()
		}
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case h.roleBusy():
			return nil, errWebNativeBusy
		case !sawWait || !ok:
			return nil, errWebNativeDeny
		default:
			return nil, errWebNativeDown
		}
	}
	h.seal() // refuse additional admissions, without revoking the admitted session
	owned = false
	ownedMedia := &ownedInviteMedia{Media: m, h: h}
	if start, ok := m.(hostedinvite.VideoStarter); ok {
		return &stagedInviteMedia{ownedMedia, start}, nil
	}
	return ownedMedia, nil
}

type stagedInviteMedia struct {
	*ownedInviteMedia
	starter hostedinvite.VideoStarter
}

func (m *stagedInviteMedia) StartVideo(ctx context.Context, tier proto.InviteVideoTier) error {
	return m.starter.StartVideo(ctx, tier)
}

type ownedInviteMedia struct {
	hostedinvite.Media
	h    webInviteNativeHost
	once sync.Once
}

func (m *ownedInviteMedia) Close() {
	m.once.Do(func() {
		m.Media.Close()
		m.h.Close() // joins capture/input handlers, releases role and listeners
	})
}
