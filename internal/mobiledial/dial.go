// Package mobiledial connects a signed-in controller to one explicitly chosen
// desktop receiver. It is viewer-only: a guest receiver lease is not a login.
package mobiledial

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// Stable, redacted categories; no invitation, signal or credential is an error detail.
var (
	ErrInvalidRequest = errors.New("invalid desktop request")
	ErrDenied         = errors.New("desktop request declined")
	ErrExpired        = errors.New("desktop invitation expired or withdrawn")
	ErrICE            = errors.New("desktop ICE setup failed")
	ErrRevoked        = errors.New("desktop grant is no longer valid")
	ErrPeerClosed     = errors.New("desktop peer closed")
)

const (
	pairPoll   = 400 * time.Millisecond
	grantPoll  = time.Second
	queryLimit = 3 * time.Second
)

type iceSource func(context.Context, *account.Client, string) (nat.ProbeOptions, error)

// Run waits for real acceptance, a transport challenge/grant and current broker
// admission before calling connected. The callback borrows the peer only for
// its duration and must return on ctx.Done(). Cancellation closes the peer
// even while the callback unwinds; Run joins its watchers before returning.
// Methods are exactly directory, password and consent. A bare ID grants nothing.
func Run(ctx context.Context, api *account.Client, token, self, target, method, credential string, phase func(string), connected func(context.Context, *nat.DesktopPeer) error) error {
	return run(ctx, api, token, self, target, method, credential, phase, connected, resolveICE)
}

func deviceID(id string) bool {
	if len(id) != 9 || id[0] == '0' {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

// ValidDevicePassword is the PC request contract (bytes, not runes). It is
// shared with the mobile account facade and never trims or normalizes a proof.
func ValidDevicePassword(password string) bool {
	return len(password) > 0 && len(password) <= 128 && utf8.ValidString(password) &&
		strings.IndexFunc(password, unicode.IsControl) < 0
}

func requestedAccess(method, credential string) (account.DesktopAccess, bool) {
	switch method {
	case "directory":
		return account.DesktopDirectory, credential == ""
	case "consent":
		return account.DesktopIDAsk, credential == ""
	case "password":
		return account.DesktopIDPassword, ValidDevicePassword(credential)
	default:
		return "", false
	}
}

func run(ctx context.Context, api *account.Client, token, self, target, method, credential string, phase func(string), connected func(context.Context, *nat.DesktopPeer) error, resolve iceSource) (result error) {
	access, ok := requestedAccess(method, credential)
	if !ok || ctx == nil || api == nil || connected == nil || !deviceID(self) || !deviceID(target) || self == target {
		return ErrInvalidRequest
	}
	if !account.ValidSecret(token) {
		return account.ErrSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if err := ctx.Err(); err != nil {
			result = err // distinguish caller stop from an internal setup/poll deadline
		}
	}()
	key, err := account.NewViewKey()
	if err != nil {
		return ErrICE
	}
	public := key.Public()
	request, finish := context.WithTimeout(ctx, 95*time.Second)
	defer finish()
	var created account.DesktopInvitation
	if access == account.DesktopDirectory {
		created, err = api.CreateDesktopInvitation(request, token, target, key)
	} else {
		var idInvite *account.DesktopInvitation
		idInvite, err = api.CreateDesktopIDInvitation(request, token, self, target, key, credential)
		if idInvite != nil {
			created = *idInvite
		}
	}
	credential = ""
	if err != nil {
		if request.Err() != nil {
			return ErrExpired
		}
		return err // account client redacts HTTP details
	}
	if created.State != account.ViewPending || created.Admitted || created.Viewer.ID != self || created.Receiver.ID != target ||
		created.Access != access || (access != account.DesktopDirectory && created.Mode != account.DesktopAsk) {
		return account.ErrDesktopConflict
	}
	bound := created
	defer func() { cancelBound(api, token, bound, public) }()
	if phase != nil {
		phase("waiting")
	}
	accepted, err := awaitAcceptance(request, api, token, created, public)
	finish()
	if err != nil {
		return err
	}
	bound = accepted
	secret, err := key.DeriveDesktop(accepted)
	key = nil
	if err != nil {
		return account.ErrDesktopConflict
	}
	defer clear(secret[:])
	if phase != nil {
		phase("connecting")
	}
	setup, stop := context.WithTimeout(ctx, 53*time.Second)
	defer stop()
	options, err := resolve(setup, api, token)
	if err != nil {
		return setupError(err)
	}
	peer, err := nat.NewDesktopPeer(nat.ProbeKey(secret), true, options)
	clear(secret[:])
	options = nat.ProbeOptions{}
	if err != nil {
		return ErrICE
	}
	defer peer.Close()
	offer, err := peer.Offer(setup)
	if err != nil {
		return ErrICE
	}
	if err := api.PublishDesktopSignal(setup, token, accepted.ID, account.ViewOffer, offer); err != nil {
		return setupError(err)
	}
	answer, err := awaitSignal(setup, api, token, accepted.ID, account.ViewAnswer)
	if err != nil {
		return setupError(err)
	}
	if err := peer.ApplyAnswer(answer); err != nil {
		return ErrICE
	}
	if err := peer.WaitGrant(setup); err != nil {
		return ErrICE
	}
	stop()
	return useGrant(ctx, api, token, accepted, peer, connected)
}

func setupError(err error) error {
	switch {
	case errors.Is(err, account.ErrSession):
		return account.ErrSession
	case errors.Is(err, account.ErrPolicyBlocked):
		return account.ErrPolicyBlocked
	case errors.Is(err, account.ErrBusy):
		return account.ErrBusy
	case errors.Is(err, account.ErrDesktopUnavailable):
		return ErrExpired
	default:
		return ErrICE
	}
}

func samePair(a, b account.DesktopInvitation) bool {
	return a.ID == b.ID && a.Viewer == b.Viewer && a.Receiver == b.Receiver && a.Mode == b.Mode && a.Access == b.Access
}

func awaitAcceptance(ctx context.Context, api *account.Client, token string, created account.DesktopInvitation, public string) (account.DesktopInvitation, error) {
	var none account.DesktopInvitation
	for {
		v, err := api.DesktopInvitation(ctx, token, created.ID)
		if errors.Is(err, account.ErrDesktopUnavailable) || ctx.Err() != nil {
			return none, ErrExpired
		}
		if err != nil {
			return none, err
		}
		if !samePair(created, v) || v.Admitted {
			return none, account.ErrDesktopConflict
		}
		if !time.Now().Before(v.ExpiresAt) {
			return none, ErrExpired
		}
		switch v.State {
		case account.ViewDeclined:
			return none, ErrDenied
		case account.ViewAccepted:
			if v.ViewerKey != public {
				return none, account.ErrDesktopConflict
			}
			return v, nil
		case account.ViewPending:
			if v.Access == account.DesktopIDPassword && (v.SenderKey != public || v.IDKey != created.IDKey) {
				return none, account.ErrDesktopConflict
			}
		default:
			return none, account.ErrDesktopConflict
		}
		if err := wait(ctx, pairPoll); err != nil {
			return none, ErrExpired
		}
	}
}

func awaitSignal(ctx context.Context, api *account.Client, token, id string, kind account.ViewSignalKind) (string, error) {
	for {
		blob, err := api.DesktopSignal(ctx, token, id, kind)
		if err != nil || blob != "" {
			return blob, err
		}
		if err := wait(ctx, pairPoll); err != nil {
			return "", err
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
