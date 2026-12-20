package main

import (
	"context"
	"sync/atomic"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

// Each prompt names one distinct permission on this connection.
type desktopExtraConsent struct {
	windows, terminal func(context.Context) bool
}
type desktopServeFunc func(context.Context, *nat.DesktopPeer, string, string, uint32, desktopExtraConsent) error

// Carry the activation pointer, not just the viewer ID: a stale decision
// must not match a later grant, even for the same device and account.
type desktopWindowPrompt struct {
	ctx     context.Context
	session *desktopui.AssistanceSession
	request *desktopui.AssistanceRequest
	remove  bool
	ack     chan bool
}

func desktopExtraAllowed(s *desktopui.AssistanceSession) bool {
	return s != nil && s.Public && !s.WatchOnly && !s.FilesOnly && !s.WebInvite
}

func (state *desktopReceiverState) acceptWindowPrompt(p desktopWindowPrompt) (changed bool) {
	// Receiving a channel send is not acceptance: another prompt may already
	// occupy the receiver, or this activation may have just been replaced.
	if p.ack != nil {
		defer func() { p.ack <- changed && state.active.ctx != nil && state.active.ctx.Err() == nil }()
	}
	if state.active == nil || p.session != state.active.session || p.session == nil || p.request == nil {
		return false
	}
	if p.remove {
		if state.request != p.request {
			return false
		}
		state.request = nil
		return true
	}
	r := p.request
	if p.ctx == nil || p.ctx.Err() != nil || !desktopExtraAllowed(p.session) ||
		state.active.ctx == nil || state.active.ctx.Err() != nil || state.request != nil ||
		r.AppWindows == r.Terminal || !r.Public || r.WatchOnly || r.FilesOnly || r.WebInvite || r.Decide == nil ||
		r.Peer != p.session.Peer || r.ByID != p.session.ByID {
		return false
	}
	state.request = p.request
	return true
}

func askDesktopPermission(ctx, link context.Context, session *desktopui.AssistanceSession, prompts chan<- desktopWindowPrompt, terminal bool) bool {
	if !desktopExtraAllowed(session) || prompts == nil || ctx.Err() != nil || link.Err() != nil {
		return false
	}
	var answered atomic.Bool
	decision := make(chan bool, 1)
	req := &desktopui.AssistanceRequest{AppWindows: !terminal, Terminal: terminal, Public: true, Peer: session.Peer, ByID: session.ByID, Decide: func(allow bool) bool {
		if ctx.Err() != nil || link.Err() != nil || !answered.CompareAndSwap(false, true) {
			return false
		}
		decision <- allow
		return true
	}}
	p := desktopWindowPrompt{ctx: ctx, session: session, request: req, ack: make(chan bool, 1)}
	select {
	case prompts <- p:
	case <-ctx.Done():
		return false
	case <-link.Done():
		return false
	}
	var allow bool
	defer answered.Store(true)
	select {
	case ok := <-p.ack:
		if !ok {
			return false
		}
	case <-ctx.Done(): // The receiver may already be displaying this request.
	case <-link.Done():
		return false
	}
	select {
	case allow = <-decision:
	case <-ctx.Done():
	case <-link.Done():
	}
	answered.Store(true)
	// Withdraw even on consent timeout. Allow for the receiver's heartbeat,
	// but never keep a shutting-down link waiting for a UI acknowledgement.
	p.remove = true
	p.ack = make(chan bool, 1)
	cleanup := time.NewTimer(2 * desktopRequestLimit)
	defer cleanup.Stop()
	select {
	case <-cleanup.C:
		return false
	case prompts <- p:
	case <-link.Done():
		return false
	}
	select {
	case removed := <-p.ack:
		return removed && allow && ctx.Err() == nil && link.Err() == nil
	case <-cleanup.C:
	case <-link.Done():
	}
	return false
}
