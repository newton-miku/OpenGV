package account

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func forceDeviceIDCandidates(t *testing.T, s *Server, ids ...uint32) {
	t.Helper()
	var raw []byte
	for _, id := range ids {
		if id < 100000000 || id > 999999999 {
			t.Fatal("bad fixture device number", id)
		}
		raw = binary.BigEndian.AppendUint32(raw, id-100000000)
	}
	s.mu.Lock()
	s.deviceIDRandom = bytes.NewReader(raw)
	s.mu.Unlock()
}

// Legacy binding files may omit inventory. Keep the original bytes to detect
// accidental migrations or a silently reassigned public address.
func legacyNumberFixture(t *testing.T, dir string, owner *ViewKey, id string) (string, []byte) {
	t.Helper()
	path := filepath.Join(dir, deviceBindingsFile)
	body, err := json.Marshal(deviceBindingsState{Version: deviceBindingsVersion, Bindings: map[string]string{bindingKey(owner.Public()): id}})
	expectViewError(t, nil, err)
	expectViewError(t, nil, os.WriteFile(path, body, 0600))
	return path, body
}

func assertNumberFileUnchanged(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("historical file %s changed: %v", filepath.Base(path), err)
	}
}

func TestDeviceIDNamespaceCandidateCollisions(t *testing.T) {
	const occupied, free = 123456789, 987654321
	t.Run("guest cannot take signed-out account number", func(t *testing.T) {
		s, c, _ := setupViewDirectory(t)
		forceDeviceIDCandidates(t, s, occupied)
		acct := testLogin(t, c, "alice", NewSecret(), "Account")
		if acct.Snapshot.DeviceID != "123456789" {
			t.Fatal("fixture did not draw occupied number", acct.Snapshot.DeviceID)
		}
		expectViewError(t, nil, c.Logout(t.Context(), acct.Token))
		expectViewError(t, nil, s.EnableGuestDesktop())
		forceDeviceIDCandidates(t, s, occupied, free)
		key := newTestViewKey(t)
		for range 2 {
			id, err := c.ReserveGuestDeviceID(t.Context(), key)
			if err != nil || id != "987654321" {
				t.Fatalf("guest reused enrolled ID or lost its binding: %q, %v", id, err)
			}
		}
		if len(s.guests.byToken) != 0 || len(s.guests.byID) != 0 || len(s.sessions) != 0 {
			t.Fatal("number-only allocation granted presence or credentials")
		}
	})
	t.Run("account cannot take persisted guest number while guests disabled", func(t *testing.T) {
		dir, owner := t.TempDir(), newTestViewKey(t)
		path, raw := legacyNumberFixture(t, dir, owner, "123456789")
		s, err := OpenServer(dir)
		expectViewError(t, nil, err)
		t.Cleanup(func() { _ = s.Close() })
		expectViewError(t, nil, s.AddUser("alice", accountTestPassword))
		c := newTestClient(t, s)
		if _, err := c.ReserveGuestDeviceID(t.Context(), owner); err != ErrDesktopUnavailable {
			t.Fatal("loading legacy bindings enabled guest service", err)
		}
		forceDeviceIDCandidates(t, s, occupied, free)
		acct := testLogin(t, c, "alice", NewSecret(), "Account")
		if acct.Snapshot.DeviceID != "987654321" || s.guests != nil {
			t.Fatal("account took reserved guest number or enabled receiving")
		}
		expectViewError(t, nil, s.EnableGuestDesktop())
		id, err := c.ReserveGuestDeviceID(t.Context(), owner)
		if err != nil || id != "123456789" || len(s.guests.byToken) != 0 {
			t.Fatalf("nonconflicting legacy binding did not survive: %q, %v", id, err)
		}
		assertNumberFileUnchanged(t, path, raw)
	})
}

func TestDeviceIDNamespaceConcurrentEnrollment(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	forceDeviceIDCandidates(t, s, 123456789, 123456789, 987654321)
	type result struct {
		id  string
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	key, install := newTestViewKey(t), NewSecret()
	go func() {
		<-start
		id, err := c.ReserveGuestDeviceID(t.Context(), key)
		results <- result{id, err}
	}()
	go func() {
		<-start
		a, err := c.Login(t.Context(), LoginRequest{"alice", accountTestPassword, install, "Account"})
		results <- result{a.Snapshot.DeviceID, err}
	}()
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.id == second.id ||
		!((first.id == "123456789" && second.id == "987654321") || (second.id == "123456789" && first.id == "987654321")) {
		t.Fatalf("simultaneous calls did not share reservations: %+v, %+v", first, second)
	}
	if len(s.sessions) != 1 || len(s.guests.byToken) != 0 || len(s.guests.byID) != 0 {
		t.Fatal("concurrent display-number allocation created extra credentials")
	}
}

func TestDeviceIDNamespaceHistoricalOverlap(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenServer(dir)
	expectViewError(t, nil, err)
	expectViewError(t, nil, first.AddUser("alice", accountTestPassword))
	setup := newTestClient(t, first)
	receiver := testLogin(t, setup, "alice", NewSecret(), "Existing receiver")
	sender := testLogin(t, setup, "alice", NewSecret(), "Existing sender")
	expectViewError(t, nil, first.Close())
	accountRaw, err := os.ReadFile(first.path)
	expectViewError(t, nil, err)
	owner, target := newTestViewKey(t), receiver.Snapshot.DeviceID
	guestPath, guestRaw := legacyNumberFixture(t, dir, owner, target)
	s, err := OpenServer(dir)
	expectViewError(t, nil, err)
	t.Cleanup(func() { _ = s.Close() })
	c, ctx := newTestClient(t, s), t.Context()
	// The real account token still owns the same enrollment; the public-number
	// surface must refuse ambiguity even if only the account is opted in.
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, newTestViewKey(t)))
	for _, guestsEnabled := range []bool{false, true} {
		if guestsEnabled {
			expectViewError(t, nil, s.EnableGuestDesktop())
			id, err := c.ReserveGuestDeviceID(ctx, owner)
			if id != "" || err != ErrDesktopConflict {
				t.Fatalf("ambiguous guest number returned or replaced: %q, %v", id, err)
			}
			lease, err := c.OpenGuestDesktopReceiver(ctx, owner)
			if lease != (GuestDesktopReceiver{}) || err != ErrDesktopConflict || len(s.guests.byToken) != 0 || len(s.guests.byID) != 0 {
				t.Fatal("ambiguous old binding became a receiver", err)
			}
		}
		_, err = c.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, target, newTestViewKey(t), "")
		expectViewError(t, ErrDesktopUnavailable, err)
		ticket, err := c.RequestWebID(ctx, target, testWebIDViewer(t).PublicKey())
		expectViewError(t, nil, err)
		state, err := c.WebIDStatus(ctx, ticket)
		if err != nil || state.State != WebIDUnavailable {
			t.Fatal("ambiguous web request selected a receiver", state.State, err)
		}
		if rows, err := c.IncomingDesktopInvitations(ctx, receiver.Token); err != nil || len(rows) != 0 {
			t.Fatal("ambiguous invitation reached the account", err)
		}
		if rows, err := c.PendingWebIDs(ctx, receiver.Token); err != nil || len(rows) != 0 {
			t.Fatal("ambiguous web invitation reached the account", err)
		}
	}
	// Directory pairing, unlike manual by-number addressing, is account scoped.
	invite, err := c.CreateDesktopInvitation(ctx, sender.Token, target, newTestViewKey(t))
	expectViewError(t, nil, err)
	if rows, err := c.IncomingDesktopInvitations(ctx, receiver.Token); err != nil || len(rows) != 1 || rows[0].ID != invite.ID || rows[0].Admitted {
		t.Fatal("legacy account no longer owns its consent-only directory invitation", err)
	}
	assertNumberFileUnchanged(t, first.path, accountRaw)
	assertNumberFileUnchanged(t, guestPath, guestRaw)
}

func TestDeviceIDNamespaceNoCandidate(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	forceDeviceIDCandidates(t, s, 123456789)
	key := newTestViewKey(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	_, err := c.ReserveGuestDeviceID(t.Context(), key)
	expectViewError(t, nil, err)
	// Only occupied candidates remain. A failed draw must not commit a login.
	occupied := make([]uint32, 256)
	for i := range occupied {
		occupied[i] = 123456789
	}
	forceDeviceIDCandidates(t, s, occupied...)
	a, err := c.Login(t.Context(), LoginRequest{"alice", accountTestPassword, NewSecret(), "Account"})
	expectViewError(t, ErrService, err)
	if a.Token != "" || len(s.data.Users["alice"].Devices) != 0 || len(s.sessions) != 0 {
		t.Fatal("failed allocation committed account state")
	}
	_, err = c.ReserveGuestDeviceID(t.Context(), newTestViewKey(t))
	expectViewError(t, ErrService, err)
	if len(s.guestDeviceBindings.IDsInUse()) != 1 {
		t.Fatal("empty candidate stream committed a guest binding")
	}
}
