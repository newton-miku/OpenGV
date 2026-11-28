package main

import (
	"context"
	"errors"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

// A decision is scoped to its protocol as well as to this broker invitation.
type incomingOffer struct {
	ref     incomingRef
	desktop account.DesktopInvitation
	view    account.ViewInvitation
	file    account.FileInvitation
}

func (o incomingOffer) viewer() account.ViewDevice {
	if o.ref.kind == incomingFiles {
		return o.file.Sender
	}
	if o.ref.kind == incomingView {
		return o.view.Viewer
	}
	return o.desktop.Viewer
}
func (o incomingOffer) expiry() time.Time {
	if o.ref.kind == incomingFiles {
		return o.file.ExpiresAt
	}
	if o.ref.kind == incomingView {
		return o.view.ExpiresAt
	}
	return o.desktop.ExpiresAt
}

func (o incomingOffer) canDecide(viewLease, fileLease bool) bool {
	switch o.ref.kind {
	case incomingControl:
		return o.desktop.Access != account.DesktopIDPassword
	case incomingView:
		return viewLease
	case incomingFiles:
		return fileLease
	default:
		return false
	}
}

// Preserve the displayed prompt while it exists. Otherwise take the oldest
// valid invite from the bounded inboxes, without merging their authorities.
func (r *desktopReceiver) chooseIncoming(self string, shown incomingRef, controls []account.DesktopInvitation, views []account.ViewInvitation, files []account.FileInvitation) (next incomingOffer) {
	consider := func(o incomingOffer) {
		if o.ref.id == "" || next.ref == shown && shown.id != "" {
			return
		}
		if next.ref.id == "" || o.ref == shown || o.expiry().Before(next.expiry()) {
			next = o
		}
	}
	for _, v := range controls {
		if v.State != account.ViewPending || v.Receiver.ID != self || v.Viewer.ID == self || v.Access == account.DesktopDirectory && (r.guest || v.Mode != r.mode) {
			continue
		}
		consider(incomingOffer{ref: incomingRef{id: v.ID}, desktop: v})
	}
	if r.canReceiveView() {
		for _, v := range views {
			if v.State == account.ViewPending && v.Receiver.ID == self && v.Viewer.ID != self {
				consider(incomingOffer{ref: incomingRef{id: v.ID, kind: incomingView}, view: v})
			}
		}
	}
	if r.canReceiveFiles() {
		for _, f := range files {
			if f.State == account.ViewPending && f.Receiver.ID == self && f.Sender.ID != self {
				consider(incomingOffer{ref: incomingRef{id: f.ID, kind: incomingFiles}, file: f})
			}
		}
	}
	return next
}

// An incoming source is per invitation. Preparing may reserve the local role
// and describe the display, but must not acquire pixels. Only share opens it.
type incomingViewSource struct {
	prepare func(context.Context, account.ViewInvitation) (nat.ViewStreamInfo, func(), error)
	share   viewMediaFunc
}

// Both control and viewing must install the correct local Stop action before
// native work starts. A stale UI update, missing acknowledgement, or stop while
// the UI callback is queued never admits a media callback.
func awaitIncomingIndicator(ctx context.Context, activations chan<- *desktopActivation, session *desktopui.AssistanceSession, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if session == nil || session.Disconnect == nil {
		return errors.New("本机会话缺少断开操作")
	}
	wait, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	a := &desktopActivation{ctx: ctx, session: session, visible: make(chan struct{})}
	select {
	case activations <- a:
	case <-wait.Done():
		return wait.Err()
	}
	select {
	case <-a.visible:
		return wait.Err()
	case <-wait.Done():
		return wait.Err()
	}
}

// Only the account receiver calls this method, after a decision on this exact
// viewing invite. Neither the trusted desktop policy nor ID passwords enter
// this path. A guest lease can never act as an account viewing receiver.
func (r *desktopReceiver) answerView(ctx context.Context, cancel context.CancelFunc, v account.ViewInvitation, allow bool, activations chan<- *desktopActivation) error {
	if r.guest || r.login.token == "" || r.login.deviceID != v.Receiver.ID || v.State != account.ViewPending || v.Viewer.ID == v.Receiver.ID || !r.canReceiveView() {
		return account.ErrViewUnavailable
	}
	decline := func() error {
		req, stop := context.WithTimeout(ctx, desktopRequestLimit)
		defer stop()
		_, err := r.api.DecideViewInvitation(req, r.login.token, v.ID, false, nil)
		return err
	}
	if !allow {
		return decline()
	}
	options := r.options
	if r.resolve != nil {
		resolved, err := r.resolve(ctx)
		if err != nil {
			_ = decline()
			return err
		}
		options = resolved
	}
	return acceptAccountView(ctx, r.api, r.login.token, r.login.deviceID, v, options, r.view.prepare,
		func(link context.Context, grant account.ViewGrant, peer *nat.ViewPeer, info nat.ViewStreamInfo) error {
			session := &desktopui.AssistanceSession{Peer: desktopPeerLabel(grant.Viewer), Public: true, WatchOnly: true, Disconnect: cancel}
			if err := awaitIncomingIndicator(link, activations, session, desktopRequestLimit); err != nil {
				return err
			}
			return r.view.share(link, grant, peer, info)
		})
}

func (r *desktopReceiver) canReceiveView() bool {
	return !r.guest && (r.mode == account.DesktopAsk || r.mode == account.DesktopTrusted) && r.view != nil && r.view.prepare != nil && r.view.share != nil
}
