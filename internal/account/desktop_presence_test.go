package account

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func desktopPresenceSnapshot(s *Server, id string) (bool, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v := s.viewInvites[id]; v != nil {
		return s.activeDesktopPresenceLocked(v, s.now()), v.desktopPresenceUntil
	}
	return false, time.Time{}
}

func TestDesktopPresenceRequiresAdmittedController(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	viewer := testLogin(t, c, "alice", NewSecret(), "Controller")
	receiver := testLogin(t, c, "alice", NewSecret(), "Receiver")
	other := testLogin(t, c, "alice", NewSecret(), "Other login")
	v, r := viewer.Token, receiver.Token
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopAsk))
	expectViewError(t, nil, c.SetViewReceiver(ctx, r, true))
	invite, err := c.CreateDesktopInvitation(ctx, v, receiver.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	view, err := c.CreateViewInvitation(ctx, v, receiver.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)

	status := func(token, id, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, desktopInvitations+"/"+id+"/presence", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("presence status = %d, want %d", w.Code, want)
		}
	}
	status("", invite.ID, "", http.StatusUnauthorized)
	status(NewSecret(), invite.ID, "", http.StatusUnauthorized)
	status(other.Token, invite.ID, "", http.StatusNotFound)
	status(r, invite.ID, "", http.StatusNotFound)
	status(v, view.ID, "", http.StatusNotFound)
	status(v, invite.ID, "{}", http.StatusBadRequest)
	status(v, invite.ID, "", http.StatusConflict)
	_, err = c.DecideDesktopInvitation(ctx, r, invite.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	status(v, invite.ID, "", http.StatusConflict)
	if active, expiry := desktopPresenceSnapshot(s, invite.ID); active || !expiry.IsZero() {
		t.Fatal("a rejected heartbeat set presence")
	}
	admit := func(id string) DesktopInvitation {
		t.Helper()
		blob := base64.RawURLEncoding.EncodeToString([]byte("operational test signal"))
		expectViewError(t, nil, c.PublishDesktopSignal(ctx, v, id, ViewOffer, blob))
		expectViewError(t, nil, c.PublishDesktopSignal(ctx, r, id, ViewAnswer, blob))
		grant, err := c.AdmitDesktopInvitation(ctx, r, id)
		expectViewError(t, nil, err)
		return grant
	}
	grant := admit(invite.ID)
	if active, _ := desktopPresenceSnapshot(s, invite.ID); active {
		t.Fatal("admission itself set presence")
	}

	viewerKey, receiverKey := sha256.Sum256([]byte(v)), sha256.Sum256([]byte(r))
	s.mu.RLock()
	beforeViewer, beforeReceiver := s.sessions[viewerKey], s.sessions[receiverKey]
	now := s.now()
	s.mu.RUnlock()
	for i := 0; i < 2; i++ {
		ok, err := c.ReportDesktopPresence(ctx, v, invite.ID)
		if err != nil || !ok {
			t.Fatalf("mark %d = (%t, %v)", i, ok, err)
		}
		if active, expiry := desktopPresenceSnapshot(s, invite.ID); !active || !expiry.Equal(now.Add(desktopPresenceTTL)) {
			t.Fatalf("mark %d did not set the same %s window: active=%t expiry=%v", i, desktopPresenceTTL, active, expiry)
		}
	}
	s.mu.RLock()
	afterViewer, afterReceiver := s.sessions[viewerKey], s.sessions[receiverKey]
	s.mu.RUnlock()
	if afterViewer != beforeViewer || afterReceiver != beforeReceiver {
		t.Fatal("heartbeat changed login or receiver lease state")
	}
	current, err := c.DesktopInvitation(ctx, v, invite.ID)
	expectViewError(t, nil, err)
	if current != grant {
		t.Fatal("heartbeat changed the exchange exposed by the grant API")
	}
	expectViewError(t, ErrDesktopConflict, c.PublishDesktopSignal(ctx, v, invite.ID, ViewOffer, base64.RawURLEncoding.EncodeToString([]byte("signal"))))

	advance(15 * time.Second)
	status(v, invite.ID, "", http.StatusNoContent)
	// Keep the separate receiver opt-in lease alive without refreshing presence.
	advance(15 * time.Second)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopAsk))
	advance(desktopPresenceTTL - 15*time.Second - time.Nanosecond)
	if active, _ := desktopPresenceSnapshot(s, invite.ID); !active {
		t.Fatal("renewed heartbeat expired early")
	}
	advance(time.Nanosecond)
	if active, _ := desktopPresenceSnapshot(s, invite.ID); active {
		t.Fatal("heartbeat survived its TTL boundary")
	}
	current, err = c.DesktopInvitation(ctx, v, invite.ID)
	expectViewError(t, nil, err)
	if current != grant {
		t.Fatal("presence timeout affected the grant")
	}

	status(v, invite.ID, "", http.StatusNoContent)
	expectViewError(t, nil, c.CancelDesktopInvitation(ctx, v, invite.ID))
	if active, _ := desktopPresenceSnapshot(s, invite.ID); active {
		t.Fatal("cancelled exchange was still counted")
	}
	status(v, invite.ID, "", http.StatusNotFound)

	invite, err = c.CreateDesktopInvitation(ctx, v, receiver.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.DecideDesktopInvitation(ctx, r, invite.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	admit(invite.ID)
	status(v, invite.ID, "", http.StatusNoContent)
	expectViewError(t, nil, c.RemoveDevice(ctx, v, receiver.Snapshot.DeviceID))
	if active, _ := desktopPresenceSnapshot(s, invite.ID); active {
		t.Fatal("removed receiver was still counted")
	}
	status(v, invite.ID, "", http.StatusNotFound)
}

func TestDesktopPresencePredicateExpiry(t *testing.T) {
	now := time.Unix(1_000, 0)
	viewer, receiver := tokenHash{1}, tokenHash{2}
	login := activeSession{expires: now.Add(time.Hour)}
	lease := activeSession{expires: now.Add(time.Hour), desktopMode: DesktopAsk, desktopUntil: now.Add(time.Minute)}
	base := viewExchange{kind: scopeDesktop, viewer: viewer, receiver: receiver, desktop: DesktopAsk, access: DesktopDirectory, admitted: true,
		invitation: ViewInvitation{State: ViewAccepted, ExpiresAt: now.Add(time.Hour)}, desktopPresenceUntil: now.Add(desktopPresenceTTL)}
	for _, tc := range []struct {
		name   string
		want   bool
		change func(*Server, *viewExchange)
	}{
		{name: "active", want: true},
		{name: "expired viewer login", change: func(s *Server, _ *viewExchange) { s.sessions[viewer] = activeSession{expires: now} }},
		{name: "logged out viewer", change: func(s *Server, _ *viewExchange) { delete(s.sessions, viewer) }},
		{name: "expired receiver login", change: func(s *Server, _ *viewExchange) { a := lease; a.expires = now; s.sessions[receiver] = a }},
		{name: "expired receiver lease", change: func(s *Server, _ *viewExchange) {
			a := lease
			a.desktopUntil = now
			s.sessions[receiver] = a
		}},
		{name: "disabled receiver", change: func(s *Server, _ *viewExchange) {
			a := lease
			a.desktopMode = DesktopOff
			s.sessions[receiver] = a
		}},
		{name: "expired exchange", change: func(_ *Server, v *viewExchange) { v.invitation.ExpiresAt = now }},
		{name: "files scope", change: func(_ *Server, v *viewExchange) { v.kind = scopeFiles }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{sessions: map[tokenHash]activeSession{viewer: login, receiver: lease}}
			v := base
			if tc.change != nil {
				tc.change(s, &v)
			}
			s.mu.RLock()
			got := s.activeDesktopPresenceLocked(&v, now)
			s.mu.RUnlock()
			if got != tc.want {
				t.Fatalf("active=%t, want %t", got, tc.want)
			}
		})
	}
}

func TestDesktopPresenceGuestReceiveOnlyAndSenderLogout(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	expectViewError(t, nil, s.EnableGuestDesktop())
	viewer := testLogin(t, c, "alice", NewSecret(), "Controller")
	guestKey := newTestViewKey(t)
	guest, err := c.OpenGuestDesktopReceiver(ctx, guestKey)
	expectViewError(t, nil, err)
	v := viewer.Token
	invite, err := c.CreateDesktopIDInvitation(ctx, v, viewer.Snapshot.DeviceID, guest.DeviceID, newTestViewKey(t), "")
	expectViewError(t, nil, err)
	_, err = c.DecideDesktopInvitation(ctx, guest.Token, invite.ID, true, guestKey)
	expectViewError(t, nil, err)
	blob := base64.RawURLEncoding.EncodeToString([]byte("guest test signal"))
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, v, invite.ID, ViewOffer, blob))
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, guest.Token, invite.ID, ViewAnswer, blob))
	_, err = c.AdmitDesktopInvitation(ctx, guest.Token, invite.ID)
	expectViewError(t, nil, err)
	ok, err := c.ReportDesktopPresence(ctx, guest.Token, invite.ID)
	expectViewError(t, ErrSession, err)
	if ok {
		t.Fatal("guest acted as the sending account")
	}
	ok, err = c.ReportDesktopPresence(ctx, v, invite.ID)
	expectViewError(t, nil, err)
	if active, _ := desktopPresenceSnapshot(s, invite.ID); !ok || !active {
		t.Fatal("eligible exchange with a guest receiver was not counted")
	}
	expectViewError(t, nil, c.Logout(ctx, v))
	if active, _ := desktopPresenceSnapshot(s, invite.ID); active {
		t.Fatal("logged out controller was still counted")
	}
	_, err = c.ReportDesktopPresence(ctx, v, invite.ID)
	expectViewError(t, ErrSession, err)
}

func TestDesktopPresenceClientIgnoresOldBroker(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			token, id := NewSecret(), NewSecret()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.URL.Path != desktopInvitations+"/"+id+"/presence" || r.Header.Get("Authorization") != "Bearer "+token || r.ContentLength != 0 {
					t.Error("unexpected presence request")
				}
				w.WriteHeader(code)
			}))
			t.Cleanup(server.Close)
			c, err := NewClient(server.URL, true)
			expectViewError(t, nil, err)
			ok, err := c.ReportDesktopPresence(t.Context(), token, id)
			if err != nil || ok {
				t.Fatalf("old broker returned (%t, %v)", ok, err)
			}
		})
	}
}
