package account

import (
	"cmp"
	"net/http"
	"slices"
	"time"
)

// Project only public broker metadata; never marshal directory or exchange rows.
type adminActivityDevice struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Account     string     `json:"account"`
	Online      bool       `json:"online"`
	LastLoginAt *time.Time `json:"lastLoginAt,omitempty"` // account sign-in, not heartbeat or media activity
}

type adminActivitySession struct {
	Controller string `json:"controller"`
	Target     string `json:"target"`
	State      string `json:"state"`
	Active     bool   `json:"active"` // independently reported by the controlling endpoint
}

type adminActivitySnapshot struct {
	ControllerAdmissions dailyAdmissionSnapshot `json:"controllerAdmissions"`
	SampledAt            time.Time              `json:"sampledAt"`
	Devices              []adminActivityDevice  `json:"devices"`
	Sessions             []adminActivitySession `json:"sessions"`
	OnlineDevices        int                    `json:"onlineDevices"`
	ActiveRemoteSessions int                    `json:"activeRemoteSessions"`
}

func (s *Server) adminActivity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.mu.RLock()
	out := s.adminActivitySnapshotLocked(s.now())
	s.mu.RUnlock()

	// Sort the detached rows outside the lock, before writing to a possibly slow client.
	slices.SortFunc(out.Devices, func(a, b adminActivityDevice) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Account, b.Account))
	})
	slices.SortFunc(out.Sessions, func(a, b adminActivitySession) int {
		return cmp.Or(cmp.Compare(a.Controller, b.Controller), cmp.Compare(a.Target, b.Target), cmp.Compare(a.State, b.State))
	})
	writeJSON(w, out)
}

// The caller holds s.mu for reading. An account device stays in the directory
// after logout; guest addresses, by contrast, are visible only on a live lease.
func (s *Server) adminActivitySnapshotLocked(now time.Time) adminActivitySnapshot {
	out := adminActivitySnapshot{SampledAt: now.UTC(), ControllerAdmissions: s.daily.snapshot(now), Devices: []adminActivityDevice{}, Sessions: []adminActivitySession{}}
	for account, user := range s.data.Users {
		for installation, device := range user.Devices {
			online := s.onlineAccountDeviceLocked(enrollment{account, installation}, now)
			row := adminActivityDevice{ID: device.ID, Name: device.Name, Account: account, Online: online}
			// A zero is an old enrollment with no known login. Skip nonsensical
			// future records rather than count them as recent or emit invalid JSON times.
			if device.LastLogin > 0 && device.LastLogin <= now.Unix() {
				t := time.Unix(device.LastLogin, 0).UTC()
				row.LastLoginAt = &t
			}
			out.Devices = append(out.Devices, row)
			if online {
				out.OnlineDevices++
			}
		}
	}
	s.visitOnlineGuestsLocked(now, func(guest *guestReceiverLease) {
		out.Devices = append(out.Devices, adminActivityDevice{ID: guest.id, Name: "设备 " + guest.id, Online: true})
		out.OnlineDevices++
	})
	s.visitLiveDesktopSignalsLocked(now, func(v *viewExchange, active bool) {
		state := string(v.invitation.State)
		if v.admitted {
			state = "admitted" // Permission was granted; Active is a separate observation.
		}
		if active {
			out.ActiveRemoteSessions++
		}
		out.Sessions = append(out.Sessions, adminActivitySession{
			Controller: v.invitation.Viewer.ID, Target: v.invitation.Receiver.ID, State: state, Active: active,
		})
	})
	return out
}

// These projections hold s.mu for reading and share the same definitions in
// the live table and historical counters.
func (s *Server) onlineAccountDeviceLocked(e enrollment, now time.Time) bool {
	key, enrolled := s.byDevice[e]
	a, live := s.sessions[key]
	return enrolled && live && now.Before(a.expires) && now.Sub(a.seen) < onlineFor
}

func (s *Server) visitOnlineGuestsLocked(now time.Time, visit func(*guestReceiverLease)) {
	if s.guests == nil {
		return
	}
	// Re-registering a guest can give the same public ID another live lease.
	seen := make(map[string]bool)
	for _, guest := range s.guests.byToken {
		if guest.active(now) && !seen[guest.id] {
			seen[guest.id] = true
			visit(guest)
		}
	}
}

func (s *Server) visitLiveDesktopSignalsLocked(now time.Time, visit func(*viewExchange, bool)) {
	for _, v := range s.viewInvites {
		if s.liveAdminDesktopSignal(v, now) {
			visit(v, s.activeDesktopPresenceLocked(v, now))
		}
	}
}

// Apply the desktop broker's reapViewInvites validity checks without deleting
// anything: even a future-dated admission is stale if an endpoint or lease expired.
func (s *Server) liveAdminDesktopSignal(v *viewExchange, now time.Time) bool {
	if v == nil || v.scope() != scopeDesktop || !now.Before(v.invitation.ExpiresAt) {
		return false
	}
	if viewer, ok := s.sessions[v.viewer]; !ok || !now.Before(viewer.expires) {
		return false
	}
	if receiver, ok := s.sessions[v.receiver]; ok {
		return now.Before(receiver.expires) && v.receiverEnabled(receiver, now)
	}
	if v.access == DesktopDirectory {
		return false
	}
	guest := s.guestReceiver(v.receiver, now)
	return guest != nil && v.receiverEnabled(guest.signalingSession(), now)
}
