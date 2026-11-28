package main

import (
	"context"
	"errors"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

var errViewRevoked = errors.New("观看授权已失效，已停止共享")

func sameViewPair(a, b account.ViewInvitation) bool {
	return a.ID == b.ID && a.Viewer == b.Viewer && a.Receiver == b.Receiver
}

func matchesViewGrant(expected account.ViewInvitation, g account.ViewGrant) bool {
	return expected.State == account.ViewAccepted && g.Sharing && g.State == account.ViewAccepted && sameViewPair(expected, g.ViewInvitation) && g.ViewerKey == expected.ViewerKey && g.ReceiverKey == expected.ReceiverKey && time.Now().Before(g.ExpiresAt)
}

func cancelViewPair(api *account.Client, token, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), desktopRequestLimit)
	defer cancel()
	_ = api.CancelViewInvitation(ctx, token, id)
}

func waitViewSignal(ctx context.Context, api *account.Client, token, id string, kind account.ViewSignalKind) (string, error) {
	for {
		s, err := api.ViewSignal(ctx, token, id, kind)
		if err != nil || s != "" {
			return s, err
		}
		if err = desktopWait(ctx, desktopInvitePoll); err != nil {
			return "", err
		}
	}
}

// Wait only for the receiver's post-ack commit. A missing invitation, a login
// failure, and an unreachable broker are terminal, not reasons to keep playing.
func waitViewGrant(ctx context.Context, api *account.Client, token string, expected account.ViewInvitation) (account.ViewGrant, error) {
	for {
		g, err := api.ViewSharing(ctx, token, expected.ID)
		if err == nil {
			if !matchesViewGrant(expected, g) {
				return account.ViewGrant{}, errViewRevoked
			}
			return g, nil
		}
		if !errors.Is(err, account.ErrViewConflict) {
			return account.ViewGrant{}, err
		}
		if err = desktopWait(ctx, desktopInvitePoll); err != nil {
			return account.ViewGrant{}, err
		}
	}
}

// A media callback receives only a ViewPeer. Parent cancellation, peer loss,
// expiry and a failed recheck all stop the bridge; tear down the peer as well
// so neither a pending read nor a buffered video write can outlive the grant.
func useViewGrant(parent context.Context, api *account.Client, token string, expected account.ViewInvitation, g account.ViewGrant, peer *nat.ViewPeer, run func(context.Context) error) error {
	if !matchesViewGrant(expected, g) {
		return errViewRevoked
	}
	lease, expire := context.WithDeadlineCause(parent, g.ExpiresAt, errViewRevoked)
	defer expire()
	ctx, cancel := context.WithCancelCause(lease)
	defer cancel(nil)
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	select {
	case <-peer.Done():
		return nat.ErrViewClosed
	default:
	}
	stopClose := context.AfterFunc(ctx, peer.Close)
	defer stopClose()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(desktopGrantPoll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-peer.Done():
				cancel(nat.ErrViewClosed)
				return
			case <-tick.C:
				check, stop := context.WithTimeout(ctx, desktopRequestLimit)
				seen, err := api.ViewSharing(check, token, expected.ID)
				stop()
				if err != nil || !matchesViewGrant(expected, seen) || !seen.ExpiresAt.Equal(g.ExpiresAt) || seen.RelayMaxKbps != g.RelayMaxKbps {
					cancel(errViewRevoked)
					return
				}
			}
		}
	}()
	err := run(ctx)
	cancel(nil)
	<-finished
	if cause := context.Cause(ctx); errors.Is(cause, errViewRevoked) || err == nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

type viewMediaFunc func(context.Context, account.ViewGrant, *nat.ViewPeer, nat.ViewStreamInfo) error

// connectAccountView uses the same-account viewing directory, not the desktop
// invitation API. A failed request is never retried with control permissions.
func connectAccountView(ctx context.Context, api *account.Client, token, self, target string, options nat.ProbeOptions, phase func(string), play viewMediaFunc) error {
	if !desktopDeviceID(self) || !desktopDeviceID(target) || self == target || play == nil {
		return account.ErrViewUnavailable
	}
	request, stopRequest := context.WithTimeout(ctx, 95*time.Second)
	defer stopRequest()
	key, err := account.NewViewKey()
	if err != nil {
		return err
	}
	pending, err := api.CreateViewInvitation(request, token, target, key)
	if err != nil {
		return err
	}
	defer cancelViewPair(api, token, pending.ID)
	if pending.Viewer.ID != self || pending.Receiver.ID != target {
		return account.ErrViewConflict
	}
	if phase != nil {
		phase("等待对方同意仅观看…")
	}
	var accepted account.ViewInvitation
	for {
		accepted, err = api.ViewInvitation(request, token, pending.ID)
		if err != nil {
			return err
		}
		if !sameViewPair(accepted, pending) {
			return account.ErrViewConflict
		}
		if accepted.State == account.ViewDeclined {
			return nat.ErrViewDeclined
		}
		if accepted.State == account.ViewAccepted {
			break
		}
		if accepted.State != account.ViewPending {
			return account.ErrViewConflict
		}
		if err = desktopWait(request, desktopInvitePoll); err != nil {
			return err
		}
	}
	stopRequest()
	if accepted.ViewerKey != key.Public() {
		return account.ErrViewConflict
	}
	setup, stop := context.WithTimeout(ctx, 53*time.Second)
	defer stop()
	if phase != nil {
		phase("正在建立只读观看连接…")
	}
	secret, err := key.Derive(accepted)
	if err != nil {
		return err
	}
	peer, err := nat.NewViewPeer(nat.ProbeKey(secret), true, options)
	clear(secret[:])
	if err != nil {
		return err
	}
	defer peer.Close()
	offer, err := peer.Offer(setup)
	if err != nil {
		return err
	}
	if err = api.PublishViewSignal(setup, token, pending.ID, account.ViewOffer, offer); err != nil {
		return err
	}
	answer, err := waitViewSignal(setup, api, token, pending.ID, account.ViewAnswer)
	if err != nil {
		return err
	}
	if err = peer.ApplyAnswer(answer); err != nil {
		return err
	}
	info, err := peer.WaitForSharing(setup)
	if err != nil {
		return err
	}
	g, err := waitViewGrant(setup, api, token, accepted)
	if err != nil {
		return err
	}
	stop()
	info.DeviceID, info.DeviceName = g.Receiver.ID, g.Receiver.Name
	return useViewGrant(ctx, api, token, accepted, g, peer, func(link context.Context) error { return play(link, g, peer, info) })
}

// Call only on an explicit local acceptance of this particular invitation.
// prepare acquires the local incoming role and describes a display, without
// opening a capture. The caller must make the sharing indicator and stop action
// visible before opening native capture in share.
func acceptAccountView(ctx context.Context, api *account.Client, token, self string, pending account.ViewInvitation, options nat.ProbeOptions, prepare func(context.Context, account.ViewInvitation) (nat.ViewStreamInfo, func(), error), share viewMediaFunc) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !desktopDeviceID(self) || pending.Receiver.ID != self || pending.Viewer.ID == self || pending.State != account.ViewPending || prepare == nil || share == nil {
		return account.ErrViewConflict
	}
	setup, stop := context.WithTimeout(ctx, 53*time.Second)
	defer stop()
	key, err := account.NewViewKey()
	if err != nil {
		return err
	}
	accepted, err := api.DecideViewInvitation(setup, token, pending.ID, true, key)
	if err != nil {
		return err
	}
	defer cancelViewPair(api, token, pending.ID)
	if !sameViewPair(accepted, pending) || accepted.ReceiverKey != key.Public() {
		return account.ErrViewConflict
	}
	secret, err := key.Derive(accepted)
	if err != nil {
		return err
	}
	peer, err := nat.NewViewPeer(nat.ProbeKey(secret), false, options)
	clear(secret[:])
	if err != nil {
		return err
	}
	defer peer.Close()
	offer, err := waitViewSignal(setup, api, token, pending.ID, account.ViewOffer)
	if err != nil {
		return err
	}
	answer, err := peer.Answer(setup, offer)
	if err != nil {
		return err
	}
	if err = api.PublishViewSignal(setup, token, pending.ID, account.ViewAnswer, answer); err != nil {
		return err
	}
	info, release, err := prepare(setup, accepted)
	if release != nil {
		defer release()
	}
	if err != nil {
		return err
	}
	if release == nil {
		return account.ErrViewConflict
	}
	info.DeviceID, info.DeviceName = accepted.Receiver.ID, accepted.Receiver.Name
	if err = peer.DecideSharing(setup, true, info); err != nil {
		return err
	}
	g, err := api.ConfirmViewSharing(setup, token, pending.ID)
	if err != nil {
		return err
	}
	stop()
	return useViewGrant(ctx, api, token, accepted, g, peer, func(link context.Context) error { return share(link, g, peer, info) })
}
