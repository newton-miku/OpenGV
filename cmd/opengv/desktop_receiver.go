package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

type desktopLogin struct{ token, deviceID string }

type incomingKind uint8

const (
	incomingControl incomingKind = iota
	incomingView
	incomingFiles
)

type incomingRef struct {
	id   string
	kind incomingKind
}
type desktopDecision struct {
	ref   incomingRef
	allow bool
}

type desktopActivation struct {
	session *desktopui.AssistanceSession
	ctx     context.Context
	visible chan struct{}
}

type desktopReceiverState struct {
	request      *desktopui.AssistanceRequest
	active       *desktopActivation
	elapsed      time.Duration
	notice       string
	guestID      string
	guestProfile *profileTarget // controller only; never projected into desktopui
	temporary    string
}

type desktopReceiver struct {
	api           *account.Client
	login         desktopLogin
	username      string // Controller's authenticated account at lease creation.
	guest         bool
	mode          account.DesktopMode
	options       nat.ProbeOptions
	resolve       func(context.Context) (nat.ProbeOptions, error)
	resolveDirect func(context.Context) (nat.ProbeOptions, error)
	decisions     chan desktopDecision
	authorize     func(context.Context) (func(), error)
	serve         desktopServeFunc
	view          *incomingViewSource
	files         fileExchange
	idKey         *account.ViewKey
	passwords     *idPasswords
	webID         *webIDRelay // nil disables answering browser ID requests
	webIDRetry    time.Time
}

const desktopIncomingPoll = 600 * time.Millisecond

func desktopPeerLabel(p account.ViewDevice) string {
	return fmt.Sprintf("%s（%s）", p.Name, p.ID)
}

// Recheck membership with this receiver's live login before skipping consent.
// Neither a displayed ID nor the UI's possibly stale device list is authority.
func (r *desktopReceiver) trustedDirectoryInvite(ctx context.Context, v account.DesktopInvitation) bool {
	if r.guest || r.api == nil || r.mode != account.DesktopTrusted || v.Access != account.DesktopDirectory || v.Mode != r.mode ||
		v.ID == "" || v.State != account.ViewPending || v.Admitted || v.Receiver.ID != r.login.deviceID || v.Viewer.ID == v.Receiver.ID ||
		!account.ValidSecret(r.login.token) || !desktopDeviceID(v.Viewer.ID) || !desktopDeviceID(v.Receiver.ID) {
		return false
	}
	req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
	defer cancel()
	snapshot, err := r.api.Devices(req, r.login.token)
	if err != nil || snapshot.Username == "" || snapshot.DeviceID != r.login.deviceID ||
		(r.username != "" && snapshot.Username != r.username) {
		return false
	}
	var viewer, receiver bool
	for _, device := range snapshot.Devices {
		switch device.ID {
		case v.Viewer.ID:
			viewer = device.Online
		case v.Receiver.ID:
			receiver = device.Online
		}
	}
	return viewer && receiver && req.Err() == nil && time.Now().Before(v.ExpiresAt)
}

// One runner owns the local policy for one login and one mode. The controller
// joins it before starting a different mode for the same token. Stop cancels
// the local transport first; the broker lease is then revoked best-effort.
func (r *desktopReceiver) run(ctx context.Context, publish func(desktopReceiverState, chan struct{})) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	token, self := r.login.token, r.login.deviceID
	if r.guest && (token != "" || self != "" || r.mode != account.DesktopAsk) {
		return account.ErrDesktopConflict
	}
	if !r.guest && (!account.ValidSecret(token) || !desktopDeviceID(self) || (r.mode != account.DesktopAsk && r.mode != account.DesktopTrusted)) {
		return account.ErrDesktopConflict
	}
	var err error
	if r.idKey == nil {
		r.idKey, err = account.NewViewKey()
		if err != nil {
			return err
		}
	}
	var state desktopReceiverState
	var endProfile context.CancelFunc
	if r.guest {
		start := time.Now()
		req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
		lease, err := r.api.OpenGuestDesktopReceiver(req, r.idKey)
		cancel()
		if err != nil {
			return err
		}
		token, self = lease.Token, lease.DeviceID
		state.guestID = self
		var profileCtx context.Context
		profileCtx, endProfile = context.WithDeadline(ctx, lease.ExpiresAt)
		state.guestProfile = &profileTarget{ctx: profileCtx, token: token, guestKey: r.idKey, expires: lease.ExpiresAt}
		state.guestProfile.renewed(start)
	}
	var viewLease, fileLease bool
	var activeKind incomingKind
	var cancelAttempt context.CancelFunc
	results := make(chan error, 1)
	activations := make(chan *desktopActivation)
	prompts := make(chan desktopWindowPrompt)
	defer func() {
		if endProfile != nil {
			endProfile()
		} // invalidate before guest cleanup/network waits
		if cancelAttempt != nil {
			cancelAttempt()
			<-results
		}
		cleanup, cancel := context.WithTimeout(context.Background(), desktopRequestLimit)
		defer cancel()
		if r.guest {
			_ = r.api.CloseGuestDesktopReceiver(cleanup, token)
		} else {
			_ = r.api.SetDesktopReceiver(cleanup, token, account.DesktopOff)
			if r.canReceiveView() {
				end, stop := context.WithTimeout(context.Background(), desktopRequestLimit)
				_ = r.api.SetViewReceiver(end, token, false)
				stop()
			}
			if r.canReceiveFiles() {
				end, stop := context.WithTimeout(context.Background(), desktopRequestLimit)
				_ = r.api.SetFileReceiver(end, token, false)
				stop()
			}
		}
	}()
	setPolicy := func() error {
		req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
		defer cancel()
		if r.guest {
			start := time.Now()
			err := r.api.RenewGuestDesktopReceiver(req, token)
			if err == nil {
				state.guestProfile.renewed(start)
			}
			return err
		}
		if err := r.api.SetDesktopIDReceiver(req, token, r.mode, r.idKey); err != nil {
			return err
		}
		if r.canReceiveView() {
			vr, stop := context.WithTimeout(ctx, desktopRequestLimit)
			err := r.api.SetViewReceiver(vr, token, true)
			stop()
			viewLease = err == nil
			if !viewLease && activeKind == incomingView && cancelAttempt != nil {
				cancelAttempt()
			}
			if errors.Is(err, account.ErrSession) {
				return err
			}
		}
		if r.canReceiveFiles() {
			fr, stop := context.WithTimeout(ctx, desktopRequestLimit)
			err := r.api.SetFileReceiver(fr, token, true)
			stop()
			fileLease = err == nil
			if !fileLease && activeKind == incomingFiles && cancelAttempt != nil {
				cancelAttempt()
			}
			if errors.Is(err, account.ErrSession) {
				return err
			}
		}
		return nil
	}
	if !r.guest {
		if err := setPolicy(); err != nil {
			return err
		}
	}
	emit := func(ready chan struct{}) {
		if r.passwords != nil {
			state.temporary = r.passwords.Temporary()
		}
		publish(state, ready)
	}
	var pending incomingOffer
	var started time.Time
	emit(nil)

	start := func(offer incomingOffer, allow bool) {
		attempt, cancel := context.WithCancel(ctx)
		cancelAttempt, activeKind = cancel, offer.ref.kind
		pending, state.request = incomingOffer{}, nil
		state.notice = "正在协商公网会话…"
		if !allow {
			state.notice = "正在回复连接请求…"
		}
		emit(nil)
		go func() {
			switch offer.ref.kind {
			case incomingFiles:
				results <- r.answerFiles(attempt, cancel, offer.file, allow, activations)
				return
			case incomingView:
				results <- r.answerView(attempt, cancel, offer.view, allow, activations)
				return
			case incomingControl:
				// Only the control scope can reach the desktop handshakes below.
			default:
				results <- account.ErrDesktopConflict
				return
			}
			v := offer.desktop
			if allow {
				switch v.Access {
				case account.DesktopDirectory:
					if r.mode == account.DesktopTrusted {
						allow = r.trustedDirectoryInvite(attempt, v)
					}
				case account.DesktopIDAsk:
					// Already approved by the local prompt for this exact invitation.
				case account.DesktopIDPassword:
					password, err := r.idKey.OpenIDPassword(v)
					allow = err == nil && r.passwords != nil && r.passwords.Verify(password)
					password = ""
				default:
					allow = false
				}
			}
			if !allow {
				req, stop := context.WithTimeout(attempt, desktopRequestLimit)
				defer stop()
				_, err := r.api.DecideDesktopInvitation(req, token, v.ID, false, nil)
				results <- err
				return
			}
			directOnly := r.resolveDirect != nil
			resolve := r.resolve
			if directOnly {
				resolve = r.resolveDirect
			} else if resolve == nil {
				resolve = func(context.Context) (nat.ProbeOptions, error) { return r.options, nil }
			}
			results <- acceptAccountDesktop(attempt, r.api, token, self, r.mode, v, directOnly, resolve, r.authorize,
				func(link context.Context, grant account.DesktopInvitation, peer *nat.DesktopPeer) error {
					session := &desktopui.AssistanceSession{Peer: desktopPeerLabel(grant.Viewer), Public: true, ByID: grant.Access != account.DesktopDirectory, Disconnect: cancel}
					if err := awaitIncomingIndicator(link, activations, session, desktopRequestLimit); err != nil {
						return err
					}
					return r.serve(link, peer, grant.Receiver.ID, grant.Receiver.Name, grant.RelayMaxKbps, desktopExtraConsent{
						windows:  func(ask context.Context) bool { return askDesktopPermission(ask, link, session, prompts, false) },
						terminal: func(ask context.Context) bool { return askDesktopPermission(ask, link, session, prompts, true) },
					})
				})
		}()
	}

	poll := time.NewTicker(desktopIncomingPoll)
	heartbeat := time.NewTicker(account.DesktopReceiverHeartbeat)
	clock := time.NewTicker(time.Second)
	defer poll.Stop()
	defer heartbeat.Stop()
	defer clock.Stop()
	webIDTicks := 0
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			if err := setPolicy(); err != nil {
				return err
			}
		case <-poll.C:
			if webIDTicks++; webIDTicks%webIDPollEvery == 0 {
				r.answerWebIDs(ctx, token, self, time.Now())
			}
			if cancelAttempt != nil {
				continue
			}
			req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
			invites, err := r.api.IncomingDesktopInvitations(req, token)
			cancel()
			if err != nil {
				return err
			}
			var views []account.ViewInvitation
			if viewLease {
				vr, stop := context.WithTimeout(ctx, desktopRequestLimit)
				views, err = r.api.IncomingViewInvitations(vr, token)
				stop()
				if errors.Is(err, account.ErrSession) {
					return err
				}
				if err != nil {
					viewLease, views = false, nil
				} // Older brokers leave control functional.
			}
			var files []account.FileInvitation
			if fileLease {
				fr, stop := context.WithTimeout(ctx, desktopRequestLimit)
				files, err = r.api.IncomingFileInvitations(fr, token)
				stop()
				if errors.Is(err, account.ErrSession) {
					return err
				}
				if err != nil {
					fileLease, files = false, nil
				}
			}
			next := r.chooseIncoming(self, pending.ref, invites, views, files)
			if next.ref == pending.ref {
				continue
			}
			pending, state.request = next, nil
			if ref := next.ref; ref.id != "" {
				if ref.kind == incomingControl && (next.desktop.Access == account.DesktopIDPassword || (next.desktop.Access == account.DesktopDirectory && r.mode == account.DesktopTrusted)) {
					start(next, true)
					continue
				}
				state.notice = ""
				state.request = &desktopui.AssistanceRequest{Peer: desktopPeerLabel(next.viewer()), Public: true, WatchOnly: ref.kind == incomingView, FilesOnly: ref.kind == incomingFiles, ByID: ref.kind == incomingControl && next.desktop.Access != account.DesktopDirectory, Decide: func(allow bool) bool {
					if ctx.Err() != nil {
						return false
					}
					select {
					case r.decisions <- desktopDecision{ref, allow}:
						return true
					default:
						return false
					}
				}}
			}
			emit(nil)
		case decision := <-r.decisions:
			if ctx.Err() == nil && cancelAttempt == nil && pending.ref.id != "" && pending.ref == decision.ref && pending.canDecide(viewLease, fileLease) {
				start(pending, decision.allow)
			}
		case prompt := <-prompts:
			if state.acceptWindowPrompt(prompt) {
				emit(nil)
			}
		case activation := <-activations:
			started = time.Now()
			state.active, state.elapsed, state.notice = activation, 0, ""
			emit(activation.visible)
		case err := <-results:
			cancelAttempt()
			kind := activeKind
			cancelAttempt, activeKind = nil, incomingControl
			state.active, state.elapsed, state.notice, state.request = nil, 0, "", nil
			if errors.Is(err, account.ErrSession) {
				return err
			}
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, nat.ErrDesktopClosed) {
				state.notice = "公网会话已结束：" + err.Error()
				if kind == incomingControl {
					switch reason := desktopEndBeforeRender(err); reason {
					case sessionEndICEConfigFailed, sessionEndICENoCandidates, sessionEndICEPolicyMismatch, sessionEndICENonDirect:
						state.notice = reason.notice()
					}
				}
			}
			emit(nil)
		case <-clock.C:
			if r.passwords != nil {
				code := r.passwords.Temporary()
				if state.temporary != code {
					emit(nil)
				}
			}
			if state.active != nil {
				since := time.Since(started).Truncate(time.Second)
				if since != state.elapsed {
					state.elapsed = since
					emit(nil)
				}
			}
		}
	}
	return ctx.Err()
}
