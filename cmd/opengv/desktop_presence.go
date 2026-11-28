package main

import (
	"context"
	"time"

	"opengv/internal/account"
)

const desktopPresenceInterval = 15 * time.Second

func desktopPresenceObserver(api *account.Client, token string, grant account.DesktopInvitation) func(context.Context, <-chan struct{}) error {
	if api == nil || grant.State != account.ViewAccepted || !grant.Admitted {
		return nil
	}
	id := grant.ID
	return func(ctx context.Context, first <-chan struct{}) error {
		// The player joins its setup workers at shutdown. The optional HTTP
		// reporter observes the playback context but is not one of those workers.
		go runDesktopPresence(ctx, first, func(req context.Context) (bool, error) {
			return api.ReportDesktopPresence(req, token, id)
		})
		return nil
	}
}

func runDesktopPresence(ctx context.Context, first <-chan struct{}, report func(context.Context) (bool, error)) {
	select {
	case <-ctx.Done():
		return
	case <-first:
	}
	for ctx.Err() == nil {
		request, cancel := context.WithTimeout(ctx, desktopRequestLimit)
		supported, err := report(request)
		cancel()
		if err == nil && !supported {
			return
		}
		if desktopWait(ctx, desktopPresenceInterval) != nil {
			return
		}
	}
}
