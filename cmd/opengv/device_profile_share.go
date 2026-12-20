package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Never project a bearer, a private key or raw collected values into desktopui.
// This target exists only for the current login or guest receiver run.
type profileTarget struct {
	ctx        context.Context
	token      string
	guestKey   *account.ViewKey // immutable, nil for an account
	expires    time.Time
	renewUntil atomic.Pointer[time.Time] // retains the monotonic clock on a locally measured renewal
}

func (t *profileTarget) until() time.Time {
	end := t.expires
	if t.guestKey != nil {
		renewal := t.renewUntil.Load()
		if renewal == nil {
			return time.Time{}
		}
		if renewal.Before(end) {
			end = *renewal
		}
	}
	return end
}

func (t *profileTarget) valid() bool {
	return t != nil && t.ctx != nil && t.ctx.Err() == nil && t.token != "" && time.Now().Before(t.until())
}

func (t *profileTarget) requestContext() (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(8 * time.Second)
	if validUntil := t.until(); validUntil.Before(deadline) {
		deadline = validUntil
	}
	return context.WithDeadline(t.ctx, deadline)
}

// Only successful existing registration/renewal calls the setter. A window of
// two heartbeat periods is deliberately shorter than the broker's three. Time
// starts before the request, not at response arrival. Reporting never renews it.
func (t *profileTarget) renewed(start time.Time) {
	until := start.Add(2 * account.DesktopReceiverHeartbeat)
	t.renewUntil.Store(&until)
}

type profileReporter interface {
	ReportDeviceProfile(context.Context, string, account.DeviceProfile) error
	ReportGuestDeviceProfile(context.Context, string, *account.ViewKey, account.DeviceProfile) error
	SetDeviceProfileSharing(context.Context, string, account.ProfileSharing) (account.ProfileSharing, error)
}

type deviceProfileShare struct {
	page      *desktopui.AccountPage
	post      func(func()) // schedules on the UI thread
	api       profileReporter
	collect   func(context.Context) account.DeviceProfile
	autoShare bool // automatically report diagnostics, never opt in to peer visibility

	target        *profileTarget // UI thread only
	cancel        context.CancelFunc
	sharing       *account.ProfileSharing // last confirmed setting for target; nil on old brokers
	cancelSharing context.CancelFunc
	workers       sync.WaitGroup
}

func (s *deviceProfileShare) setTarget(t *profileTarget) {
	if s == nil || s.target == t {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.cancelSharing != nil {
		s.cancelSharing()
		s.cancelSharing = nil
	}
	s.sharing = nil
	s.target = t
	s.page.Profile = desktopui.ProfileShareControls{Automatic: s.autoShare}
	if t != nil {
		// Bind consent to the rendered identity, not whichever target happens
		// to be current when a queued click is delivered.
		s.page.Profile.Active = t.valid
		s.page.Profile.OnShare = func() { s.share(t) }
		if s.autoShare && t.valid() {
			s.share(t) // report once on first bind for this identity
		}
	}
}

func (s *deviceProfileShare) clearGuest() {
	if s != nil && s.target != nil && s.target.guestKey != nil {
		s.setTarget(nil)
	}
}

func (s *deviceProfileShare) share(t *profileTarget) {
	if s.target != t || !t.valid() {
		return
	}
	if s.page.Profile.Busy || s.page.Busy {
		return
	}
	// Isolate both the collector budget and HTTP deadlines from all account,
	// guest renewal and remote desktop operations. No periodic sends or retries.
	ctx, cancel := t.requestContext()
	s.cancel = cancel
	s.page.Profile.Busy, s.page.Profile.Status = true, "正在向服务管理员上报本机设备信息…"
	s.workers.Go(func() {
		defer cancel()
		err := ctx.Err()
		if err == nil {
			p := s.collect(ctx)
			err = ctx.Err()
			if err == nil && !t.valid() {
				err = account.ErrSession
			}
			if err == nil {
				if t.guestKey != nil {
					err = s.api.ReportGuestDeviceProfile(ctx, t.token, t.guestKey, p)
				} else {
					err = s.api.ReportDeviceProfile(ctx, t.token, p)
				}
			}
		}
		s.post(func() {
			if s.target != t {
				return
			} // logout/replaced lease: no stale UI update
			s.cancel = nil
			s.page.Profile.Busy = false
			switch {
			case err == nil:
				s.page.Profile.Status = "已共享给服务管理员。"
			case errors.Is(err, account.ErrProfileUnavailable):
				s.page.Profile.Status = "此服务器暂不支持上报设备信息。"
			case errors.Is(err, account.ErrSession):
				s.page.Profile.Status = "本次上报未完成：登录或访客租约已失效。"
			case errors.Is(err, account.ErrBusy):
				s.page.Profile.Status = "本次未更新，请稍后手动重试。"
			default:
				s.page.Profile.Status = "本次上报未确认，请检查网络后手动重试。"
			}
		})
	})
}
