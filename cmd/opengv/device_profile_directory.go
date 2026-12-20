package main

import (
	"errors"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Only a same-account directory row may supply a shared profile. The accessor
// is a pure read of that response, not an admin lookup or a local probe. Older
// directories and peers that withheld their profile have no data to project.
type sharedProfileRow interface {
	SharedProfile() *account.DeviceProfile
}

// Explicit allowlist: never copy a diagnostic identifier (UUID, NIC MAC) or
// retain the source pointer. Missing fields replace previously shared values.
func directoryProfile(row sharedProfileRow) desktopui.DeviceProfile {
	if row == nil {
		return desktopui.DeviceProfile{}
	}
	p := row.SharedProfile()
	if p == nil {
		return desktopui.DeviceProfile{}
	}
	return desktopui.DeviceProfile{
		Type: p.Type, OS: p.OS, OSVersion: p.OSVersion,
		CPU: p.CPU, GPU: p.GPU, MemoryMiB: p.MemoryMiB, Motherboard: p.Motherboard,
	}
}

// The switch belongs to the authenticated account enrollment, not to the
// username, guest receiver, local settings file or a profile report. A poll
// started before the PUT may finish after it; only newer revisions can win.
func (s *deviceProfileShare) syncSharing(token string, state *account.ProfileSharing) {
	if s == nil || !s.target.valid() || s.target.guestKey != nil || s.target.token != token {
		return
	}
	p := &s.page.Profile
	if state != nil && s.sharing != nil && state.Revision <= s.sharing.Revision {
		// This may have been sent before a failed change; don't erase its
		// feedback or drop a pending request on an unchanged heartbeat.
		return
	}
	if s.cancelSharing != nil {
		s.cancelSharing()
		s.cancelSharing = nil
	}
	s.sharing = nil
	p.Shared, p.SharingBusy, p.SharingStatus, p.OnSetShared = false, false, "", nil
	if state == nil {
		return // legacy directory, including a broker downgrade
	}
	t, current := s.target, *state
	s.sharing = &current
	p.Shared = current.Enabled
	p.OnSetShared = func(on bool) { s.changeSharing(t, &current, on) }
}

func (s *deviceProfileShare) changeSharing(t *profileTarget, current *account.ProfileSharing, on bool) {
	p := &s.page.Profile
	if s.target != t || !t.valid() || t.guestKey != nil || s.sharing != current ||
		s.page.Busy || p.SharingBusy || on == current.Enabled || (on && p.Busy) {
		return
	}
	// Withdrawal is independent of the diagnostic collector, including when
	// a report is already in flight. Do not resample or retry either request.
	ctx, cancel := t.requestContext()
	s.cancelSharing = cancel
	p.SharingBusy, p.SharingStatus = true, "正在更新共享设置…"
	change := account.ProfileSharing{Enabled: on, Revision: current.Revision}
	s.workers.Go(func() {
		defer cancel()
		result, err := s.api.SetDeviceProfileSharing(ctx, t.token, change)
		s.post(func() {
			if s.target != t || s.sharing != current {
				return
			}
			s.cancelSharing = nil
			p.SharingBusy = false
			switch {
			case err == nil && result.Revision > current.Revision && result.Enabled == on:
				s.syncSharing(t.token, &result)
			case errors.Is(err, account.ErrProfileUnavailable):
				s.syncSharing(t.token, nil)
				p.SharingStatus = "共享设置未确认，当前服务器不支持更改。"
			case errors.Is(err, account.ErrProfileChanged), errors.Is(err, account.ErrPolicyBlocked),
				errors.Is(err, account.ErrBusy), errors.Is(err, account.ErrSession):
				p.SharingStatus = err.Error()
			default:
				p.SharingStatus = "共享设置未确认，请刷新后重试。"
			}
		})
	})
}
