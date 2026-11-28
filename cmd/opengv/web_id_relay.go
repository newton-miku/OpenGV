package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"opengv/internal/account"
)

// webIDRelay publishes the fragment of the one live, user-started web invite
// so the account receiver can answer browsers that typed this device ID. It
// never creates an invite by itself, and the local consent prompt still gates
// every session that uses the link.
type webIDRelay struct {
	mu       sync.Mutex
	owner    any
	fragment string
	until    time.Time
}

// liveWebInvite is shared by the main window's invite controller and the
// account receiver of the same process.
var liveWebInvite = &webIDRelay{}

func (w *webIDRelay) publish(owner any, fragment string, until time.Time) {
	w.mu.Lock()
	w.owner, w.fragment, w.until = owner, fragment, until
	w.mu.Unlock()
}

// retire removes the fragment only if owner still holds it, so a late
// teardown of an old round cannot withdraw its replacement.
func (w *webIDRelay) retire(owner any) {
	w.mu.Lock()
	if w.owner == owner {
		w.owner, w.fragment, w.until = nil, "", time.Time{}
	}
	w.mu.Unlock()
}

func (w *webIDRelay) live(now time.Time) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fragment == "" || !now.Before(w.until) {
		return "", false
	}
	return w.fragment, true
}

const (
	webIDPollEvery = 3                // receiver ticks between broker polls
	webIDBackoff   = 30 * time.Second // after a broker error
)

// answerWebIDs delivers the live invite to each browser that requested this
// receiver by ID, or declines it when the owner is not sharing right now.
func (r *desktopReceiver) answerWebIDs(ctx context.Context, token, self string, now time.Time) {
	if r.webID == nil || now.Before(r.webIDRetry) {
		return
	}
	req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
	defer cancel()
	rows, err := r.api.PendingWebIDs(req, token)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			r.webIDRetry = now.Add(webIDBackoff) // older broker or transient failure
		}
		return
	}
	for _, e := range rows {
		if fragment, ok := r.webID.live(time.Now()); ok {
			if err := r.api.DeliverWebID(req, token, self, e, fragment); err == nil || errors.Is(err, account.ErrDesktopConflict) {
				continue
			}
		}
		_ = r.api.DeclineWebID(req, token, e.RequestID)
	}
}
