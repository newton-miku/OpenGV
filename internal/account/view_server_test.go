package account

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func setupViewDirectory(t *testing.T) (*Server, *Client, func(time.Duration)) {
	t.Helper()
	return setupViewDirectoryWithRelay(t, RelayBandwidth{})
}

func setupViewDirectoryWithRelay(t *testing.T, limit RelayBandwidth) (*Server, *Client, func(time.Duration)) {
	t.Helper()
	db, err := OpenServerWithRelayBandwidth(t.TempDir(), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, u := range []string{"alice", "bob"} {
		if err := db.AddUser(u, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Truncate(time.Second)
	db.now = func() time.Time { return now }
	advance := func(d time.Duration) {
		db.mu.Lock()
		now = now.Add(d)
		db.mu.Unlock()
	}
	return db, newTestClient(t, db), advance
}

func newTestViewKey(t *testing.T) *ViewKey {
	t.Helper()
	k, err := NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func expectViewError(t *testing.T, want, got error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestViewInvitationRequiresOptInAndConsent(t *testing.T) {
	db, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	viewer := testLogin(t, c, "alice", NewSecret(), "查看者")
	receiver := testLogin(t, c, "alice", NewSecret(), "接收者")
	observer := testLogin(t, c, "alice", NewSecret(), "第三台设备")
	outsider := testLogin(t, c, "bob", NewSecret(), "其他账户")
	vk, rk := newTestViewKey(t), newTestViewKey(t)
	target := receiver.Snapshot.DeviceID
	_, err := c.CreateViewInvitation(ctx, viewer.Token, target, vk)
	expectViewError(t, ErrViewUnavailable, err) // logged in but not accepting requests
	expectViewError(t, nil, c.SetViewReceiver(ctx, receiver.Token, true))
	for _, v := range []struct{ token, target string }{
		{outsider.Token, target}, {viewer.Token, outsider.Snapshot.DeviceID}, {receiver.Token, target},
	} {
		_, err := c.CreateViewInvitation(ctx, v.token, v.target, vk)
		expectViewError(t, ErrViewUnavailable, err)
	}
	inv, err := c.CreateViewInvitation(ctx, viewer.Token, target, vk)
	if err != nil || inv.Viewer.ID != viewer.Snapshot.DeviceID || inv.Viewer.Name != "查看者" || inv.Receiver.Name != "接收者" || inv.ViewerKey != "" || inv.ReceiverKey != "" {
		t.Fatalf("unexpected pending invitation: %v", err)
	}
	_, err = c.CreateViewInvitation(ctx, viewer.Token, target, vk)
	expectViewError(t, ErrViewConflict, err)
	for _, v := range []LoginResult{viewer, observer, outsider} {
		rows, err := c.IncomingViewInvitations(ctx, v.Token)
		if err != nil || len(rows) != 0 {
			t.Fatalf("invitation visible to wrong inbox: %v", err)
		}
		_, err = c.DecideViewInvitation(ctx, v.Token, inv.ID, true, rk)
		expectViewError(t, ErrViewUnavailable, err)
	}
	for _, v := range []LoginResult{observer, outsider} {
		_, err := c.ViewInvitation(ctx, v.Token, inv.ID)
		expectViewError(t, ErrViewUnavailable, err)
		expectViewError(t, ErrViewUnavailable, c.CancelViewInvitation(ctx, v.Token, inv.ID))
	}
	rows, err := c.IncomingViewInvitations(ctx, receiver.Token)
	if err != nil || len(rows) != 1 || rows[0] != inv {
		t.Fatalf("receiver inbox: %v", err)
	}
	expectViewError(t, ErrViewConflict, c.PublishViewSignal(ctx, viewer.Token, inv.ID, ViewOffer, "Zg"))
	_, err = c.ViewSignal(ctx, receiver.Token, inv.ID, ViewOffer)
	expectViewError(t, ErrViewConflict, err)
	_, err = c.DecideViewInvitation(ctx, receiver.Token, inv.ID, true, vk)
	expectViewError(t, ErrViewConflict, err)
	accepted, err := c.DecideViewInvitation(ctx, receiver.Token, inv.ID, true, rk)
	if err != nil || accepted.ViewerKey != vk.Public() || accepted.ReceiverKey != rk.Public() {
		t.Fatalf("keys not bound to acceptance: %v", err)
	}
	if retry, err := c.DecideViewInvitation(ctx, receiver.Token, inv.ID, true, rk); err != nil || retry != accepted {
		t.Fatalf("retry must preserve the decision and deadline: %v", err)
	}
	_, err = c.DecideViewInvitation(ctx, receiver.Token, inv.ID, false, nil)
	expectViewError(t, ErrViewConflict, err)
	if rows, err := c.IncomingViewInvitations(ctx, receiver.Token); err != nil || len(rows) != 0 {
		t.Fatalf("accepted invitation still appears pending: %v", err)
	}
	if v, err := c.ViewInvitation(ctx, viewer.Token, inv.ID); err != nil || v != accepted {
		t.Fatalf("viewer did not get the confirmed decision: %v", err)
	}

	// Only the receiving direction may fetch each envelope. It remains opaque
	// to the broker, which enforces size, stage and ordering, not SDP contents.
	expectViewError(t, ErrViewUnavailable, c.PublishViewSignal(ctx, receiver.Token, inv.ID, ViewOffer, "Zg"))
	expectViewError(t, ErrViewUnavailable, c.PublishViewSignal(ctx, viewer.Token, inv.ID, ViewAnswer, "Zg"))
	expectViewError(t, ErrViewConflict, c.PublishViewSignal(ctx, receiver.Token, inv.ID, ViewAnswer, "Zg"))
	if v, err := c.ViewSignal(ctx, receiver.Token, inv.ID, ViewOffer); err != nil || v != "" {
		t.Fatalf("unpublished envelope should be absent: %v", err)
	}
	offer := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x93}, maxViewSignal*3/4))
	for range 2 {
		expectViewError(t, nil, c.PublishViewSignal(ctx, viewer.Token, inv.ID, ViewOffer, offer))
	}
	expectViewError(t, ErrViewConflict, c.PublishViewSignal(ctx, viewer.Token, inv.ID, ViewOffer, "Zg"))
	for _, v := range []LoginResult{viewer, observer, outsider} {
		_, err := c.ViewSignal(ctx, v.Token, inv.ID, ViewOffer)
		expectViewError(t, ErrViewUnavailable, err)
	}
	if v, err := c.ViewSignal(ctx, receiver.Token, inv.ID, ViewOffer); err != nil || v != offer {
		t.Fatalf("maximum valid offer did not arrive intact: %v", err)
	}
	expectViewError(t, nil, c.PublishViewSignal(ctx, receiver.Token, inv.ID, ViewAnswer, "YQ"))
	if v, err := c.ViewSignal(ctx, viewer.Token, inv.ID, ViewAnswer); err != nil || v != "YQ" {
		t.Fatalf("answer did not arrive intact: %v", err)
	}

	persisted, err := os.ReadFile(db.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{inv.ID, vk.Public(), rk.Public(), receiver.Token, offer} {
		if bytes.Contains(persisted, []byte(s)) {
			t.Fatal("view state was written to the account directory")
		}
	}
	expectViewError(t, nil, c.CancelViewInvitation(ctx, viewer.Token, inv.ID))
	_, err = c.ViewSignal(ctx, receiver.Token, inv.ID, ViewOffer)
	expectViewError(t, ErrViewUnavailable, err)
}

func TestViewInvitationDeadlinesAndRevocation(t *testing.T) {
	_, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "A")
	installB := NewSecret()
	b := testLogin(t, c, "alice", installB, "B")
	invite := func() ViewInvitation {
		t.Helper()
		expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
		v, err := c.CreateViewInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
		expectViewError(t, nil, err)
		return v
	}
	gone := func(v ViewInvitation) {
		t.Helper()
		_, err := c.ViewInvitation(ctx, a.Token, v.ID)
		expectViewError(t, ErrViewUnavailable, err)
	}

	v := invite()
	declined, err := c.DecideViewInvitation(ctx, b.Token, v.ID, false, nil)
	if err != nil || declined.State != ViewDeclined || declined.ViewerKey != "" || declined.ReceiverKey != "" {
		t.Fatalf("decline decision: %v", err)
	}
	_, err = c.DecideViewInvitation(ctx, b.Token, v.ID, true, newTestViewKey(t))
	expectViewError(t, ErrViewConflict, err)
	if got, err := c.ViewInvitation(ctx, a.Token, v.ID); err != nil || got != declined {
		t.Fatalf("viewer could not read decline: %v", err)
	}
	advance(viewDeclineTTL)
	gone(v)

	v = invite()
	advance(viewReceiverTTL)
	gone(v)
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	gone(v) // renewing the lease after it expired cannot resurrect requests

	v = invite()
	for range 3 {
		advance(viewRequestTTL / 3)
		expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	}
	gone(v) // invitation expired even though the receiver was still available

	v = invite()
	rk := newTestViewKey(t)
	_, err = c.DecideViewInvitation(ctx, b.Token, v.ID, true, rk)
	expectViewError(t, nil, err)
	for range 2 {
		advance(viewExchangeTTL / 2)
		expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	}
	gone(v)

	v = invite()
	_, err = c.DecideViewInvitation(ctx, b.Token, v.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.PublishViewSignal(ctx, a.Token, v.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, false))
	gone(v)
	_, err = c.ViewSignal(ctx, b.Token, v.ID, ViewOffer)
	expectViewError(t, ErrViewUnavailable, err)

	advance(5 * time.Second)
	v = invite()
	rotated := testLogin(t, c, "alice", installB, "B updated")
	gone(v)
	_, err = c.ViewInvitation(ctx, b.Token, v.ID)
	expectViewError(t, ErrSession, err)
	_, err = c.CreateViewInvitation(ctx, a.Token, rotated.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, ErrViewUnavailable, err)
	b = rotated

	advance(5 * time.Second)
	v = invite()
	expectViewError(t, nil, c.Logout(ctx, b.Token))
	gone(v)
	b = testLogin(t, c, "alice", installB, "B again")
	advance(5 * time.Second)
	v = invite()
	expectViewError(t, nil, c.RemoveDevice(ctx, a.Token, b.Snapshot.DeviceID))
	gone(v)
	expectViewError(t, ErrSession, c.SetViewReceiver(ctx, b.Token, true))
}

func TestViewInvitationLimitsAndHTTPShape(t *testing.T) {
	db, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	viewer := testLogin(t, c, "alice", NewSecret(), "Viewer")
	var receivers []LoginResult
	for range maxViewInvitesPerDevice + 1 {
		v := testLogin(t, c, "alice", NewSecret(), "Receiver")
		expectViewError(t, nil, c.SetViewReceiver(ctx, v.Token, true))
		receivers = append(receivers, v)
	}
	var ids []string
	for _, r := range receivers[:maxViewInvitesPerDevice] {
		v, err := c.CreateViewInvitation(ctx, viewer.Token, r.Snapshot.DeviceID, newTestViewKey(t))
		expectViewError(t, nil, err)
		ids = append(ids, v.ID)
	}
	target := receivers[maxViewInvitesPerDevice].Snapshot.DeviceID
	_, err := c.CreateViewInvitation(ctx, viewer.Token, target, newTestViewKey(t))
	expectViewError(t, ErrBusy, err)
	expectViewError(t, nil, c.CancelViewInvitation(ctx, viewer.Token, ids[0]))
	_, err = c.CreateViewInvitation(ctx, viewer.Token, target, newTestViewKey(t))
	expectViewError(t, ErrBusy, err) // cancelling does not refill the creation budget
	advance(5 * time.Second)
	v, err := c.CreateViewInvitation(ctx, viewer.Token, target, newTestViewKey(t))
	expectViewError(t, nil, err)

	for _, tc := range []struct {
		method, path, body, token string
		status                    int
	}{
		{http.MethodGet, viewInvitations, "", "", http.StatusUnauthorized},
		{http.MethodPost, viewInvitations, "{}{}", viewer.Token, http.StatusBadRequest},
		{http.MethodPut, viewInvitations + "/" + v.ID + "/signal/offer", strings.Repeat(" ", maxViewSignalJSON) + "{}", viewer.Token, http.StatusRequestEntityTooLarge},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		db.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: got HTTP %d, want %d", tc.method, w.Code, tc.status)
		}
	}
	advance(tokenLifetime)
	_, err = c.ViewInvitation(ctx, viewer.Token, v.ID)
	expectViewError(t, ErrSession, err)
}
