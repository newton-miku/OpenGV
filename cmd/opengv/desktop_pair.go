package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

const (
	desktopInvitePoll   = 400 * time.Millisecond
	desktopGrantPoll    = time.Second
	desktopRequestLimit = 3 * time.Second
)

var errDesktopDeclined = errors.New("对方未同意本次远控")
var errDesktopRevoked = errors.New("公网会话授权已失效，连接已断开")

func sameDesktopPair(a, b account.DesktopInvitation) bool {
	return a.ID == b.ID && a.Viewer == b.Viewer && a.Receiver == b.Receiver && a.Mode == b.Mode && a.Access == b.Access
}

func desktopWait(ctx context.Context, period time.Duration) error {
	t := time.NewTimer(period)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func desktopSignal(ctx context.Context, api *account.Client, token, id string, kind account.ViewSignalKind) (string, error) {
	for {
		s, err := api.DesktopSignal(ctx, token, id, kind)
		if err != nil || s != "" {
			return s, err
		}
		if err := desktopWait(ctx, desktopInvitePoll); err != nil {
			return "", err
		}
	}
}

func clearDesktopInvite(api *account.Client, token, id string) {
	cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = api.CancelDesktopInvitation(cleanup, token, id)
}

// useDesktopGrant hands the bridge a verified, admitted invitation and keeps
// it tied to both live participants and to the receiver's policy. An
// unavailable broker also ends the grant.
func useDesktopGrant(parent context.Context, api *account.Client, token string, expected account.DesktopInvitation, peer *nat.DesktopPeer, run func(context.Context, account.DesktopInvitation) error) error {
	ctx, cancel := context.WithCancelCause(parent)
	peerDone := peer.Done()
	var watchers sync.WaitGroup
	defer func() {
		cancel(nil)
		watchers.Wait()
	}()
	// Observe a closed transport even while the initial grant check or a
	// later poll is waiting for HTTP. Neither can hold up local shutdown.
	watchers.Go(func() {
		select {
		case <-peerDone:
			cancel(nat.ErrDesktopClosed)
		case <-ctx.Done():
		}
	})
	terminal := func() error {
		// Also check synchronously at the boundary, in case the watcher has
		// not been scheduled yet.
		select {
		case <-peerDone:
			cancel(nat.ErrDesktopClosed)
		default:
		}
		return context.Cause(ctx)
	}
	check := func() (account.DesktopInvitation, error) {
		if cause := terminal(); cause != nil {
			return account.DesktopInvitation{}, cause
		}
		query, stop := context.WithTimeout(ctx, desktopRequestLimit)
		defer stop()
		v, err := api.DesktopInvitation(query, token, expected.ID)
		if cause := terminal(); cause != nil {
			return account.DesktopInvitation{}, cause
		}
		if err != nil || !sameDesktopPair(v, expected) || v.State != account.ViewAccepted || !v.Admitted ||
			v.ViewerKey != expected.ViewerKey || v.ReceiverKey != expected.ReceiverKey {
			return account.DesktopInvitation{}, errDesktopRevoked
		}
		return v, nil
	}
	grant, err := check()
	if err != nil {
		return err
	}
	watchers.Go(func() {
		tick := time.NewTicker(desktopGrantPoll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				seen, err := check()
				if err != nil {
					cancel(err)
					return
				}
				if seen.RelayMaxKbps != grant.RelayMaxKbps {
					cancel(errDesktopRevoked) // reconnect under the new server budget
					return
				}
			}
		}
	})
	if cause := terminal(); cause != nil {
		return cause
	}
	err = run(ctx, grant)
	// Preserve a concrete media error even when bridge cleanup closed the
	// peer. Only translate a cancellation caused by the link loss itself.
	cause := context.Cause(ctx)
	if errors.Is(cause, errDesktopRevoked) ||
		(err == nil && !errors.Is(cause, context.Canceled)) ||
		(errors.Is(err, context.Canceled) && errors.Is(cause, nat.ErrDesktopClosed)) {
		return cause
	}
	return err
}

// connectAccountDesktop preserves the explicitly selected same-account directory path.
func connectAccountDesktop(ctx context.Context, api *account.Client, token, self, target string, options nat.ProbeOptions,
	phase func(string), run func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error) error {
	return connectDesktop(ctx, api, token, self, target, options, account.DesktopDirectory, "", phase, run)
}

func connectDesktop(ctx context.Context, api *account.Client, token, self, target string, options nat.ProbeOptions, access account.DesktopAccess, password string,
	phase func(string), run func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error) error {
	return connectDesktopWithICE(ctx, api, token, self, target, func(context.Context) (nat.ProbeOptions, error) {
		return options, nil
	}, access, password, phase, run)
}

// The option source runs only for a verified acceptance, within the existing
// setup budget, before creating a peer or gathering any candidates.
func connectDesktopWithICE(ctx context.Context, api *account.Client, token, self, target string, resolve func(context.Context) (nat.ProbeOptions, error), access account.DesktopAccess, password string,
	phase func(string), run func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error) error {
	if self == target || self == "" || target == "" {
		return account.ErrDesktopUnavailable
	}
	request, cancel := context.WithTimeout(ctx, 95*time.Second)
	defer cancel()
	key, err := account.NewViewKey()
	if err != nil {
		return err
	}
	var expected account.DesktopInvitation
	if access == account.DesktopDirectory {
		expected, err = api.CreateDesktopInvitation(request, token, target, key)
	} else {
		var paired *account.DesktopInvitation
		paired, err = api.CreateDesktopIDInvitation(request, token, self, target, key, password)
		if paired != nil {
			expected = *paired
		}
	}
	password = ""
	if err != nil {
		return err
	}
	defer clearDesktopInvite(api, token, expected.ID)
	if expected.Viewer.ID != self || expected.Access != access {
		return account.ErrDesktopConflict
	}
	if expected.Access == account.DesktopIDPassword {
		phase("等待对方验证设备密码…")
	} else if expected.Mode == account.DesktopAsk {
		phase("等待被控端确认…")
	} else {
		phase("等待同账号设备就绪…")
	}
	var accepted account.DesktopInvitation
	for {
		accepted, err = api.DesktopInvitation(request, token, expected.ID)
		if err != nil {
			return fmt.Errorf("等待对方接收：%w", err)
		}
		if !sameDesktopPair(expected, accepted) {
			return account.ErrDesktopConflict
		}
		if accepted.State == account.ViewDeclined {
			return errDesktopDeclined
		}
		if accepted.State == account.ViewAccepted && !accepted.Admitted {
			break
		}
		if accepted.State != account.ViewPending {
			return account.ErrDesktopConflict
		}
		if err := desktopWait(request, desktopInvitePoll); err != nil {
			return fmt.Errorf("等待对方接收：%w", err)
		}
	}
	cancel()
	phase("正在协商公网连接…")
	setup, stop := context.WithTimeout(ctx, 53*time.Second)
	defer stop()
	if accepted.ViewerKey != key.Public() {
		return account.ErrDesktopConflict
	}
	secret, err := key.DeriveDesktop(accepted)
	if err != nil {
		return account.ErrDesktopConflict
	}
	defer clear(secret[:])
	if err := setup.Err(); err != nil {
		return err
	}
	options, err := resolve(setup)
	// Closing the window is not a failure to fetch configuration.
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if err != nil {
		return &desktopSetupFailure{sessionEndICEConfigFailed, err}
	}
	if err := setup.Err(); err != nil {
		return err
	}
	peer, err := nat.NewDesktopPeer(nat.ProbeKey(secret), true, options)
	clear(secret[:])
	if err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, err}
	}
	// A punch answers STUN on its own socket, so it needs the same servers.
	setPunchSTUN(stunServersFrom(options))
	defer peer.Close()
	offer, err := peer.Offer(setup)
	if err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, fmt.Errorf("收集本机 ICE 路径：%w", err)}
	}
	if err := api.PublishDesktopSignal(setup, token, accepted.ID, account.ViewOffer, offer); err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, fmt.Errorf("发布本机 ICE 路径：%w", err)}
	}
	answer, err := desktopSignal(setup, api, token, accepted.ID, account.ViewAnswer)
	if err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, fmt.Errorf("等待对方 ICE 应答：%w", err)}
	}
	if err := peer.ApplyAnswer(answer); err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, fmt.Errorf("验证对方 ICE 应答：%w", err)}
	}
	if err := peer.WaitGrant(setup); err != nil {
		return desktopICESetupFailure(peer, fmt.Errorf("建立已授权的 ICE 链路：%w", err))
	}
	stop()
	return useDesktopGrant(ctx, api, token, accepted, peer, func(ctx context.Context, grant account.DesktopInvitation) error {
		return run(ctx, grant, peer)
	})
}

// acceptAccountDesktop may only be called after a local decision for this
// exact invite (or by the currently enabled, locally selected trusted mode).
// The broker-confirmed decision permits signaling, not desktop traffic.
// authorize still takes the local desktop role after the DTLS challenge has
// been acknowledged and before admission.
func acceptAccountDesktop(ctx context.Context, api *account.Client, token, self string, mode account.DesktopMode,
	expected account.DesktopInvitation, directOnly bool, resolve func(context.Context) (nat.ProbeOptions, error), authorize func(context.Context) (func(), error),
	run func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error) error {
	if ctx.Err() != nil || mode == account.DesktopOff || (expected.Access == account.DesktopDirectory && expected.Mode != mode) || expected.Receiver.ID != self ||
		expected.State != account.ViewPending || resolve == nil || authorize == nil {
		return account.ErrDesktopConflict
	}
	setup, stop := context.WithTimeout(ctx, 53*time.Second)
	defer stop()
	key, err := account.NewViewKey()
	if err != nil {
		return err
	}
	accepted, err := api.DecideDesktopInvitation(setup, token, expected.ID, true, key)
	if err != nil {
		return err
	}
	defer clearDesktopInvite(api, token, expected.ID)
	if !sameDesktopPair(expected, accepted) || accepted.State != account.ViewAccepted || accepted.ReceiverKey != key.Public() || accepted.Admitted {
		return account.ErrDesktopConflict
	}
	secret, err := key.DeriveDesktop(accepted)
	if err != nil {
		return err
	}
	defer clear(secret[:])
	// Acceptance permits signaling, not media. Authenticate this invitation's
	// offer and its connection policy before any ICE configuration request.
	offer, err := desktopSignal(setup, api, token, accepted.ID, account.ViewOffer)
	if err != nil {
		return err
	}
	if err := setup.Err(); err != nil {
		return err
	}
	if err := nat.ValidateDesktopOffer(nat.ProbeKey(secret), offer, directOnly); err != nil {
		return &desktopSetupFailure{sessionEndICESetupFailed, fmt.Errorf("验证对方 ICE 提议：%w", err)}
	}
	options, err := resolve(setup)
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if err != nil {
		return &desktopSetupFailure{sessionEndICEConfigFailed, err}
	}
	if err := setup.Err(); err != nil {
		return err
	}
	if options.DirectOnly != directOnly {
		return nat.ErrDesktopICEPolicyMismatch
	}
	peer, err := nat.NewDesktopPeer(nat.ProbeKey(secret), false, options)
	clear(secret[:])
	if err != nil {
		return err
	}
	var release func()
	defer func() {
		peer.Close()
		if release != nil {
			release()
		}
	}()
	answer, err := peer.Answer(setup, offer)
	if err != nil {
		return err
	}
	if err := api.PublishDesktopSignal(setup, token, accepted.ID, account.ViewAnswer, answer); err != nil {
		return err
	}
	if err := peer.Grant(setup, func(ctx context.Context) error {
		var err error
		release, err = authorize(ctx)
		if err != nil {
			return err
		}
		if release == nil || ctx.Err() != nil {
			return account.ErrDesktopConflict
		}
		grant, err := api.AdmitDesktopInvitation(ctx, token, accepted.ID)
		if err != nil {
			return err
		}
		if !sameDesktopPair(grant, accepted) || grant.ViewerKey != accepted.ViewerKey || grant.ReceiverKey != accepted.ReceiverKey {
			return account.ErrDesktopConflict
		}
		return nil
	}); err != nil {
		return err
	}
	stop()
	return useDesktopGrant(ctx, api, token, accepted, peer, func(ctx context.Context, grant account.DesktopInvitation) error {
		return run(ctx, grant, peer)
	})
}
