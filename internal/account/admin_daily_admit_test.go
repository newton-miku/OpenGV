package account

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAdmissionDailyOnlyNewReceiverGrants(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	// Move past the real server start, then put the fixture one second before
	// local midnight. Crossing the date leaves the receiver lease and logins live.
	now := s.now()
	midnight := admissionMidnight(now).AddDate(0, 0, 2)
	advance(midnight.Add(-time.Second).Sub(now))
	first := testLogin(t, c, "alice", NewSecret(), "First controller")
	second := testLogin(t, c, "alice", NewSecret(), "Second controller")
	receiver := testLogin(t, c, "alice", NewSecret(), "Receiver")
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, receiver.Token, DesktopAsk))

	invite := func(controller LoginResult) string {
		t.Helper()
		v, err := c.CreateDesktopInvitation(ctx, controller.Token, receiver.Snapshot.DeviceID, newTestViewKey(t))
		expectViewError(t, nil, err)
		return v.ID
	}
	signal := func(controller LoginResult, id string) {
		t.Helper()
		_, err := c.DecideDesktopInvitation(ctx, receiver.Token, id, true, newTestViewKey(t))
		expectViewError(t, nil, err)
		expectViewError(t, nil, c.PublishDesktopSignal(ctx, controller.Token, id, ViewOffer, "Zg"))
		expectViewError(t, nil, c.PublishDesktopSignal(ctx, receiver.Token, id, ViewAnswer, "Zw"))
	}
	grant := func(id string) DesktopInvitation {
		t.Helper()
		v, err := c.AdmitDesktopInvitation(ctx, receiver.Token, id)
		expectViewError(t, nil, err)
		return v
	}
	conflict := func(id string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, desktopInvitations+"/"+id+"/admit", nil)
		r.Header.Set("Authorization", "Bearer "+receiver.Token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusConflict {
			t.Fatalf("admit status = %d, want 409", w.Code)
		}
	}
	counts := func(today, yesterday int) {
		t.Helper()
		s.mu.RLock()
		tm := s.now()
		a := s.adminActivitySnapshotLocked(tm).ControllerAdmissions
		s.mu.RUnlock()
		day := admissionMidnight(tm)
		checkAdmissionDay(t, a.Today, day.Format(time.DateOnly), today, false, false)
		// On the first fixture day, yesterday is the server's actual startup day.
		if !tm.Before(midnight) {
			checkAdmissionDay(t, a.Yesterday, day.AddDate(0, 0, -1).Format(time.DateOnly), yesterday, false, false)
		}
	}

	a, b := invite(first), invite(second)
	conflict(a) // Not accepted, even though the viewer is signed in.
	counts(0, 0)
	signal(first, a)
	signal(second, b)
	counts(0, 0) // Consent, offer and answer are still not admission.
	grant(a)
	conflict(b) // Fully signaled, but the same receiver already admitted A.
	counts(1, 0)
	expectViewError(t, nil, c.CancelDesktopInvitation(ctx, first.Token, a))
	a = invite(first)
	signal(first, a)
	grant(a) // A second distinct invitation from the same controller deduplicates.
	counts(1, 0)
	expectViewError(t, nil, c.CancelDesktopInvitation(ctx, first.Token, a))
	original := grant(b) // Same receiver, different controller.
	counts(2, 0)
	advance(2 * time.Second)
	counts(0, 2) // An ongoing grant has not produced a new day's admission.
	if retry := grant(b); !retry.ExpiresAt.Equal(original.ExpiresAt) {
		t.Fatal("admission retry changed the grant deadline")
	}
	counts(0, 2) // The successful idempotent return also produces no event.
	expectViewError(t, nil, c.CancelDesktopInvitation(ctx, second.Token, b))
	b = invite(second)
	signal(second, b)
	grant(b)
	counts(1, 2)
}
