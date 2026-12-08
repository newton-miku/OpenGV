package mobiledial

import (
	"context"
	"errors"
	"sync"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// Cleanup is independent of an expired setup or canceled callback. Refuse
// to DELETE even a syntactically valid ID if its snapshot no longer names
// this pair/key. Availability of cleanup still depends on the broker.
func cancelBound(api *account.Client, token string, expected account.DesktopInvitation, public string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, err := api.DesktopInvitation(ctx, token, expected.ID)
	if err != nil || !samePair(expected, v) {
		return
	}
	switch v.State {
	case account.ViewAccepted:
		if v.ViewerKey != public || (expected.State == account.ViewAccepted && v.ReceiverKey != expected.ReceiverKey) {
			return
		}
	case account.ViewPending:
		if expected.State != account.ViewPending || (v.Access == account.DesktopIDPassword && (v.SenderKey != public || v.IDKey != expected.IDKey)) {
			return
		}
	case account.ViewDeclined:
		if expected.State != account.ViewPending {
			return
		}
	default:
		return
	}
	_ = api.CancelDesktopInvitation(ctx, token, v.ID)
}

func useGrant(parent context.Context, api *account.Client, token string, accepted account.DesktopInvitation, peer *nat.DesktopPeer, connected func(context.Context, *nat.DesktopPeer) error) error {
	ctx, cancel := context.WithCancelCause(parent)
	var watchers sync.WaitGroup
	defer func() {
		cancel(nil)
		watchers.Wait()
	}()
	// Close immediately on revocation, local stop or link loss; do not keep
	// an admitted channel alive while application cleanup finishes.
	watchers.Go(func() {
		select {
		case <-ctx.Done():
		case <-peer.Done():
			cancel(ErrPeerClosed)
		}
		peer.Close()
	})
	terminal := func(life context.Context) error {
		if cause := context.Cause(life); cause != nil {
			return cause
		}
		select {
		case <-peer.Done():
			cancel(ErrPeerClosed)
		default:
		}
		return context.Cause(life)
	}
	check := func(life context.Context) (account.DesktopInvitation, error) {
		var none account.DesktopInvitation
		if cause := terminal(life); cause != nil {
			return none, cause
		}
		query, stop := context.WithTimeout(life, queryLimit)
		defer stop()
		v, err := api.DesktopInvitation(query, token, accepted.ID)
		if cause := terminal(life); cause != nil {
			return none, cause
		}
		if errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrPolicyBlocked) {
			return none, err
		}
		if err != nil || !samePair(accepted, v) || v.State != account.ViewAccepted || !v.Admitted ||
			v.ViewerKey != accepted.ViewerKey || v.ReceiverKey != accepted.ReceiverKey || !time.Now().Before(v.ExpiresAt) {
			return none, ErrRevoked
		}
		return v, nil
	}
	grant, err := check(ctx) // authenticated admission, independent of successful ICE/DTLS
	if err != nil {
		return err
	}
	// Admission replaces the shorter pre-authorization expiry. Never extend
	// this lease in place, even if a poll stalls or a later reply says otherwise.
	life, stopLease := context.WithDeadlineCause(ctx, grant.ExpiresAt, ErrRevoked)
	defer stopLease()
	watchers.Go(func() {
		<-life.Done()
		cancel(context.Cause(life)) // wake the independent close watcher, not the HTTP poll
	})
	watchers.Go(func() {
		tick := time.NewTicker(grantPoll)
		defer tick.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-tick.C:
				seen, err := check(life)
				if err != nil {
					cancel(err)
					return
				}
				if seen.RelayMaxKbps != grant.RelayMaxKbps || seen.ExpiresAt.Before(grant.ExpiresAt) {
					cancel(ErrRevoked) // reconnect under the new grant
					return
				}
			}
		}
	})
	if cause := terminal(life); cause != nil {
		return cause
	}
	err = connected(life, peer)
	cause := terminal(life)
	if errors.Is(cause, ErrRevoked) || errors.Is(cause, account.ErrSession) || errors.Is(cause, account.ErrPolicyBlocked) {
		return cause // an expired grant or invalid identity outranks application teardown errors
	}
	if cause != nil && (err == nil || errors.Is(err, context.Canceled) || errors.Is(err, nat.ErrDesktopClosed)) {
		return cause
	}
	return err
}
