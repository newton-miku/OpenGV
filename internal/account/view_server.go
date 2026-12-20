package account

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const viewDeclineTTL = 30 * time.Second

// A view invitation is bound to two login instances, not just to device IDs.
// Neither invitations nor encrypted signaling envelopes are persisted.
type viewExchange struct {
	kind               pairScope // Assigned by the authenticated route, never by the request body.
	invitation         ViewInvitation
	viewer, receiver   tokenHash
	viewerKey          string
	offer, answer      string
	desktop            DesktopMode
	access             DesktopAccess
	idKey, passwordBox string
	admitted           bool

	desktopPresenceUntil time.Time // In-memory operational observation only.
}

type pairScope uint8

const (
	scopeView pairScope = iota
	scopeDesktop
	scopeFiles
)

func (v *viewExchange) scope() pairScope {
	return v.kind
}

func (v *viewExchange) desktopInvitation() DesktopInvitation {
	d := DesktopInvitation{ViewInvitation: v.invitation, Mode: v.desktop, Access: v.access, Admitted: v.admitted}
	if d.Access == DesktopIDPassword && d.State == ViewPending {
		d.IDKey, d.SenderKey, d.PasswordBox = v.idKey, v.viewerKey, v.passwordBox
	}
	return d
}

func (v *viewExchange) response() viewResponse {
	if v.kind == scopeFiles {
		return viewJSON(v.fileInvitation())
	}
	if v.scope() == scopeDesktop {
		return viewJSON(v.desktopInvitation())
	}
	return viewJSON(v.invitation)
}

type viewResponse struct {
	status       int
	body         any
	relayMaxKbps uint32
}

func viewJSON(body any) viewResponse     { return viewResponse{status: http.StatusOK, body: body} }
func viewStatus(status int) viewResponse { return viewResponse{status: status} }

func (s *Server) registerViewRoutes() {
	s.mux.HandleFunc("PUT "+viewPrefix+"receiver", s.setViewReceiver)
	s.mux.HandleFunc("DELETE "+viewPrefix+"receiver", s.setViewReceiver)
	s.mux.HandleFunc("POST "+viewInvitations+"/{id}/sharing", s.viewSharing)
	s.mux.HandleFunc("GET "+viewInvitations+"/{id}/sharing", s.viewSharing)
	s.mux.HandleFunc("PUT "+desktopPrefix+"receiver", s.setDesktopReceiver)
	s.mux.HandleFunc("DELETE "+desktopPrefix+"receiver", s.setDesktopReceiver)
	s.mux.HandleFunc("POST "+desktopInvitations+"/{id}/admit", s.admitDesktopInvite)
	s.mux.HandleFunc("PUT "+desktopInvitations+"/{id}/presence", s.handleDesktopPresence)
	s.mux.HandleFunc("PUT "+desktopPrefix+"id-receiver", s.setDesktopReceiver)
	s.mux.HandleFunc("POST "+desktopPrefix+"id-invitations", s.createIDInvite)
	s.mux.HandleFunc("PUT "+desktopInvitations+"/{id}/device-proof", s.putIDPassword)
	s.mux.HandleFunc("POST "+guestIdentityPath, s.handleGuestIdentity)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		s.mux.HandleFunc(method+" "+guestReceiverPath, s.handleGuestReceiver)
	}
	s.registerPairRoutes(viewInvitations, scopeView)
	s.registerPairRoutes(desktopInvitations, scopeDesktop)
	s.registerFileRoutes()
}

func (s *Server) registerPairRoutes(path string, scope pairScope) {
	bind := func(pattern string, f func(http.ResponseWriter, *http.Request, pairScope)) {
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { f(w, r, scope) })
	}
	bind("GET "+path, s.incomingViewInvites)
	bind("POST "+path, s.createViewInvite)
	bind("GET "+path+"/{id}", s.viewInvite)
	bind("DELETE "+path+"/{id}", s.viewInvite)
	bind("POST "+path+"/{id}/decision", s.decideViewInvite)
	bind("GET "+path+"/{id}/signal/{kind}", s.exchangeViewSignal)
	bind("PUT "+path+"/{id}/signal/{kind}", s.exchangeViewSignal)
}

// Only the bounded in-memory mutations run under s.mu. Neither reading request
// bodies nor writing responses holds the directory lock.
func (s *Server) withViewAuth(w http.ResponseWriter, r *http.Request, f func(time.Time, tokenHash, activeSession) viewResponse) {
	s.withPairAuth(w, r, false, f)
}

// Guests are recognized only by handlers whose per-invitation role checks
// admit a receiver. Never use this for account or invitation creation routes.
func (s *Server) authorizePair(r *http.Request, now time.Time, allowGuest bool) (tokenHash, activeSession, bool) {
	key, session, ok := s.authorize(r, now)
	if !ok && allowGuest {
		if guest := s.guestReceiver(key, now); guest != nil {
			return key, guest.signalingSession(), true
		}
	}
	return key, session, ok
}

func (s *Server) withPairAuth(w http.ResponseWriter, r *http.Request, allowGuest bool, f func(time.Time, tokenHash, activeSession) viewResponse) {
	s.mu.Lock()
	now := s.now()
	key, a, ok := s.authorizePair(r, now, allowGuest)
	out := viewStatus(http.StatusUnauthorized)
	if ok {
		if r.Method != http.MethodDelete && s.guardRequestLocked(r, now, key, a) {
			s.mu.Unlock()
			writeRiskBlocked(w)
			return
		}
		s.reapViewInvites(now)
		out = f(now, key, a)
	}
	s.mu.Unlock()
	if out.status == http.StatusOK {
		if out.relayMaxKbps != 0 {
			w.Header().Set(relayMaxKbpsHeader, strconv.FormatUint(uint64(out.relayMaxKbps), 10))
		}
		writeJSON(w, out.body)
	} else {
		w.WriteHeader(out.status)
	}
}

func (s *Server) reapViewInvites(now time.Time) {
	for id, v := range s.viewInvites {
		a, aOK := s.sessions[v.viewer]
		b, bOK := s.sessions[v.receiver]
		if !bOK && v.scope() == scopeDesktop && v.access != DesktopDirectory {
			if g := s.guestReceiver(v.receiver, now); g != nil {
				b, bOK = g.signalingSession(), true
			}
		}
		if !aOK || !bOK || !now.Before(a.expires) || !now.Before(b.expires) ||
			!v.receiverEnabled(b, now) || !now.Before(v.invitation.ExpiresAt) ||
			s.riskDeniesTokenLocked(now, v.viewer, a) || s.riskDeniesTokenLocked(now, v.receiver, b) {
			delete(s.viewInvites, id)
		}
	}
}

func (v *viewExchange) receiverEnabled(a activeSession, now time.Time) bool {
	if v.kind == scopeFiles {
		return now.Before(a.filesUntil)
	}
	if v.scope() == scopeDesktop {
		if v.access != DesktopDirectory {
			return a.desktopMode.receiving() && a.desktopIDKey != "" && a.desktopIDKey == v.idKey && now.Before(a.desktopUntil)
		}
		return a.desktopMode == v.desktop && now.Before(a.desktopUntil)
	}
	return now.Before(a.viewUntil)
}

// The caller holds s.mu. Mode changes revoke only this scope; a logout or
// enrollment removal revokes both roles across all scopes.
func (s *Server) dropReceiverInvites(key tokenHash, scope pairScope) {
	if scope == scopeDesktop {
		s.webID.revoke(key)
	}
	for id, v := range s.viewInvites {
		if v.receiver == key && v.scope() == scope {
			delete(s.viewInvites, id)
		}
	}
}

func (s *Server) dropViewInvites(key tokenHash) {
	s.webID.revoke(key)
	for id, v := range s.viewInvites {
		if v.receiver == key || v.viewer == key {
			delete(s.viewInvites, id)
		}
	}
}

func (s *Server) setViewReceiver(w http.ResponseWriter, r *http.Request) {
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, a activeSession) viewResponse {
		if r.Method == http.MethodPut {
			a.viewUntil = now.Add(viewReceiverTTL)
			a.seen = now
		} else {
			a.viewUntil = time.Time{}
			s.dropReceiverInvites(key, scopeView)
		}
		s.sessions[key] = a
		return viewStatus(http.StatusNoContent)
	})
}

func (s *Server) incomingViewInvites(w http.ResponseWriter, r *http.Request, scope pairScope) {
	s.withPairAuth(w, r, scope == scopeDesktop, func(_ time.Time, key tokenHash, _ activeSession) viewResponse {
		rows := make([]*viewExchange, 0, maxViewInvitesPerDevice)
		for _, v := range s.viewInvites {
			if v.receiver == key && v.scope() == scope && v.invitation.State == ViewPending && (v.access != DesktopIDPassword || v.passwordBox != "") {
				rows = append(rows, v)
			}
		}
		slices.SortFunc(rows, func(a, b *viewExchange) int {
			if order := a.invitation.ExpiresAt.Compare(b.invitation.ExpiresAt); order != 0 {
				return order
			}
			return strings.Compare(a.invitation.ID, b.invitation.ID)
		})
		if scope == scopeFiles {
			out := make([]FileInvitation, 0, len(rows))
			for _, v := range rows {
				out = append(out, v.fileInvitation())
			}
			return viewJSON(out)
		}
		if scope == scopeDesktop {
			out := make([]DesktopInvitation, 0, len(rows))
			for _, v := range rows {
				out = append(out, v.desktopInvitation())
			}
			return viewJSON(out)
		}
		out := make([]ViewInvitation, 0, len(rows))
		for _, v := range rows {
			out = append(out, v.invitation)
		}
		return viewJSON(out)
	})
}

func (s *Server) createViewInvite(w http.ResponseWriter, r *http.Request, scope pairScope) {
	var p viewInviteRequest
	if !readAccountJSON(w, r, &p, maxRequest) {
		return
	}
	if !validDeviceID(p.DeviceID) || !validViewPublicKey(p.PublicKey) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, a activeSession) viewResponse {
		u := s.data.Users[a.device.username]
		self := u.Devices[a.device.installation]
		// Look up the ID only inside the caller's directory. Unavailable and
		// out-of-account devices have the same response.
		var target ViewDevice
		var targetKey tokenHash
		var mode DesktopMode
		for installation, d := range u.Devices {
			if d.ID == p.DeviceID && installation != a.device.installation {
				b, ok := s.byDevice[enrollment{a.device.username, installation}]
				if peer, active := s.sessions[b]; ok && active && now.Before(peer.expires) {
					switch scope {
					case scopeDesktop:
						if peer.desktopMode.receiving() && now.Before(peer.desktopUntil) {
							mode = peer.desktopMode
							target, targetKey = ViewDevice{d.ID, d.Name}, b
						}
					case scopeFiles:
						if now.Before(peer.filesUntil) {
							target, targetKey = ViewDevice{d.ID, d.Name}, b
						}
					case scopeView:
						if now.Before(peer.viewUntil) {
							target, targetKey = ViewDevice{d.ID, d.Name}, b
						}
					}
				}
				break
			}
		}
		if target.ID == "" {
			return viewStatus(http.StatusNotFound)
		}
		return s.startPair(now, key, a, ViewDevice{self.ID, self.Name}, target, targetKey, p.PublicKey, scope, mode, DesktopDirectory, "")
	})
}

// Called with s.mu held; only this helper allocates paired invitations.
func (s *Server) startPair(now time.Time, key tokenHash, a activeSession, self, target ViewDevice, targetKey tokenHash, public string, scope pairScope, mode DesktopMode, access DesktopAccess, idKey string) viewResponse {
	if peer, ok := s.sessions[targetKey]; ok {
		if s.riskDeniesTokenLocked(now, targetKey, peer) {
			return viewStatus(http.StatusNotFound)
		}
	} else if s.riskDeniesTokenLocked(now, targetKey, activeSession{}) {
		return viewStatus(http.StatusNotFound)
	}
	// Count incoming and outgoing invitations together per login. Declines
	// remain visible to the initiating device for a short cooldown.
	var from, to int
	for _, v := range s.viewInvites {
		if v.viewer == key && v.receiver == targetKey && v.scope() == scope {
			return viewStatus(http.StatusConflict)
		}
		if v.viewer == key || v.receiver == key {
			from++
		}
		if v.viewer == targetKey || v.receiver == targetKey {
			to++
		}
	}
	if len(s.viewInvites) >= maxViewInvites || from >= maxViewInvitesPerDevice || to >= maxViewInvitesPerDevice {
		return viewStatus(http.StatusTooManyRequests)
	}
	if access == DesktopDirectory {
		if a.viewAttempts == nil {
			a.viewAttempts = rate.NewLimiter(rate.Every(5*time.Second), maxViewInvitesPerDevice)
			s.sessions[key] = a
		}
		if !a.viewAttempts.AllowN(now, 1) {
			return viewStatus(http.StatusTooManyRequests)
		}
	}
	id := NewSecret()
	for s.viewInvites[id] != nil {
		id = NewSecret()
	}
	inv := ViewInvitation{ID: id, Viewer: ViewDevice{self.ID, self.Name}, Receiver: target,
		State: ViewPending, ExpiresAt: now.Add(viewRequestTTL)}
	row := &viewExchange{kind: scope, invitation: inv, viewer: key, receiver: targetKey, viewerKey: public, desktop: mode, access: access, idKey: idKey}
	s.viewInvites[id] = row
	return row.response()
}

func (s *Server) viewInvite(w http.ResponseWriter, r *http.Request, scope pairScope) {
	s.withPairAuth(w, r, scope == scopeDesktop, func(_ time.Time, key tokenHash, _ activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scope || (key != v.viewer && key != v.receiver) {
			return viewStatus(http.StatusNotFound)
		}
		if r.Method == http.MethodDelete {
			delete(s.viewInvites, v.invitation.ID)
			return viewStatus(http.StatusNoContent)
		}
		if scope == scopeDesktop {
			return s.receiverGrantResponse(v, key, v.desktopInvitation())
		}
		return v.response()
	})
}

func (s *Server) decideViewInvite(w http.ResponseWriter, r *http.Request, scope pairScope) {
	var p viewDecisionRequest
	if !readAccountJSON(w, r, &p, maxRequest) {
		return
	}
	accept := p.Decision == "accept"
	if (accept && !validViewPublicKey(p.PublicKey)) || (!accept && (p.Decision != "decline" || p.PublicKey != "")) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withPairAuth(w, r, scope == scopeDesktop, func(now time.Time, key tokenHash, _ activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scope || v.receiver != key {
			return viewStatus(http.StatusNotFound)
		}
		inv := &v.invitation
		if accept && v.access == DesktopIDPassword && inv.State == ViewPending && v.passwordBox == "" {
			return viewStatus(http.StatusConflict)
		}
		switch inv.State {
		case ViewPending:
			if accept {
				if v.viewerKey == p.PublicKey {
					return viewStatus(http.StatusConflict)
				}
				inv.State, inv.ExpiresAt = ViewAccepted, now.Add(viewExchangeTTL)
				inv.ViewerKey, inv.ReceiverKey = v.viewerKey, p.PublicKey
			} else {
				inv.State, inv.ExpiresAt = ViewDeclined, now.Add(viewDeclineTTL)
			}
			v.viewerKey, v.passwordBox = "", ""
		case ViewAccepted:
			if !accept || inv.ReceiverKey != p.PublicKey {
				return viewStatus(http.StatusConflict)
			}
		case ViewDeclined:
			if accept {
				return viewStatus(http.StatusConflict)
			}
		}
		return v.response()
	})
}

func (s *Server) exchangeViewSignal(w http.ResponseWriter, r *http.Request, scope pairScope) {
	kind := ViewSignalKind(r.PathValue("kind"))
	if !kind.valid() {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var p viewSignalBody
	put := r.Method == http.MethodPut
	if put {
		// Do not parse the larger envelope for unauthenticated callers.
		// Authorization and invitation state are rechecked after reading it.
		s.mu.Lock()
		_, _, ok := s.authorizePair(r, s.now(), scope == scopeDesktop)
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !readAccountJSON(w, r, &p, maxViewSignalJSON) {
			return
		}
		if !validViewSignal(p.Blob) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	s.withPairAuth(w, r, scope == scopeDesktop, func(_ time.Time, key tokenHash, _ activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scope {
			return viewStatus(http.StatusNotFound)
		}
		sender, receiver, blob := v.viewer, v.receiver, &v.offer
		if kind == ViewAnswer {
			sender, receiver, blob = v.receiver, v.viewer, &v.answer
		}
		if (put && key != sender) || (!put && key != receiver) {
			return viewStatus(http.StatusNotFound)
		}
		if v.invitation.State != ViewAccepted || v.admitted {
			return viewStatus(http.StatusConflict)
		}
		if !put {
			return viewJSON(viewSignalBody{Blob: *blob})
		}
		if (kind == ViewAnswer && v.offer == "") || (*blob != "" && *blob != p.Blob) {
			return viewStatus(http.StatusConflict)
		}
		*blob = p.Blob // same-value retries are idempotent
		return viewStatus(http.StatusNoContent)
	})
}
