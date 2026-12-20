package account

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func testWebIDFragment(t *testing.T) string {
	t.Helper()
	part := func(n int) string {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return "#r=" + part(16) + "&t=" + part(32) + "&k=" + part(32)
}

func testWebIDViewer(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestWebIDDeliveryRoundTrip(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	receiver := testLogin(t, c, "bob", NewSecret(), "Receiver")
	other := testLogin(t, c, "alice", NewSecret(), "Other")
	target := receiver.Snapshot.DeviceID
	viewer := testWebIDViewer(t)
	offline, err := c.RequestWebID(ctx, target, viewer.PublicKey())
	expectViewError(t, nil, err) // creation never reveals whether a device is online
	if st, err := c.WebIDStatus(ctx, offline); err != nil || st.State != WebIDUnavailable {
		t.Fatal("offline receiver not reported unavailable", st.State, err)
	}
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, newTestViewKey(t)))
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, other.Token, DesktopAsk, newTestViewKey(t)))
	id, err := c.RequestWebID(ctx, target, viewer.PublicKey())
	expectViewError(t, nil, err)
	st, err := c.WebIDStatus(ctx, id)
	expectViewError(t, nil, err)
	if st.State != WebIDWaiting {
		t.Fatalf("state %q before delivery", st.State)
	}
	if rows, err := c.PendingWebIDs(ctx, other.Token); err != nil || len(rows) != 0 {
		t.Fatal("request leaked to another receiver", err)
	}
	rows, err := c.PendingWebIDs(ctx, receiver.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0].RequestID != id.RequestID {
		t.Fatalf("host listing %+v", rows)
	}
	fragment := testWebIDFragment(t)
	expectViewError(t, ErrDesktopUnavailable, c.DeliverWebID(ctx, other.Token, other.Snapshot.DeviceID, rows[0], fragment))
	expectViewError(t, nil, c.DeliverWebID(ctx, receiver.Token, target, rows[0], fragment))
	expectViewError(t, ErrDesktopConflict, c.DeliverWebID(ctx, receiver.Token, target, rows[0], fragment))
	st, err = c.WebIDStatus(ctx, id)
	expectViewError(t, nil, err)
	if st.State != WebIDReady || st.Envelope == nil {
		t.Fatalf("state %q after delivery", st.State)
	}
	if _, err := c.WebIDStatus(ctx, WebIDTicket{RequestID: id.RequestID, AccessToken: NewSecret()}); err == nil {
		t.Fatal("status answered without the access token")
	}
	got, err := OpenWebIDEnvelope(viewer, target, id.RequestID, *st.Envelope)
	if err != nil || got != fragment {
		t.Fatal("browser could not open the delivered fragment", err)
	}
	if _, err := OpenWebIDEnvelope(testWebIDViewer(t), target, id.RequestID, *st.Envelope); err == nil {
		t.Fatal("a different browser key opened the fragment")
	}
	_, err = c.WebIDStatus(ctx, id)
	expectViewError(t, ErrDesktopUnavailable, err) // single-shot
}

func TestWebIDDeclineCancelAndLimits(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	receiver := testLogin(t, c, "bob", NewSecret(), "Receiver")
	target := receiver.Snapshot.DeviceID
	expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, receiver.Token, DesktopAsk, newTestViewKey(t)))
	id, err := c.RequestWebID(ctx, target, testWebIDViewer(t).PublicKey())
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.DeclineWebID(ctx, receiver.Token, id.RequestID))
	st, err := c.WebIDStatus(ctx, id)
	if err != nil || st.State != WebIDUnavailable {
		t.Fatal("decline not reported", st.State, err)
	}
	id, err = c.RequestWebID(ctx, target, testWebIDViewer(t).PublicKey())
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.CancelWebID(ctx, id))
	if rows, _ := c.PendingWebIDs(ctx, receiver.Token); len(rows) != 0 {
		t.Fatal("cancelled request still listed")
	}
	for range webIDMaxPerDevice {
		if _, err := c.RequestWebID(ctx, target, testWebIDViewer(t).PublicKey()); err != nil {
			t.Fatal(err)
		}
	}
	_, err = c.RequestWebID(ctx, target, testWebIDViewer(t).PublicKey())
	expectViewError(t, ErrBusy, err)
	_, err = c.PendingWebIDs(ctx, NewSecret())
	expectViewError(t, ErrSession, err)
}

func TestWebIDRemovalRetiresWaitingAndUndeliveredInvites(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	install := NewSecret()
	host := testLogin(t, c, "alice", install, "Host")
	owner := testLogin(t, c, "alice", NewSecret(), "Owner")
	other := testLogin(t, c, "bob", install, "Other")
	enable := func(login LoginResult) {
		t.Helper()
		expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, login.Token, DesktopAsk, newTestViewKey(t)))
	}
	request := func(id string) WebIDTicket {
		t.Helper()
		ticket, err := c.RequestWebID(ctx, id, testWebIDViewer(t).PublicKey())
		expectViewError(t, nil, err)
		return ticket
	}
	enable(host)
	enable(other)
	id := host.Snapshot.DeviceID
	ready := request(id)
	rows, err := c.PendingWebIDs(ctx, host.Token)
	if err != nil || len(rows) != 1 || rows[0].RequestID != ready.RequestID {
		t.Fatal("missing request before removal", err)
	}
	expectViewError(t, nil, c.DeliverWebID(ctx, host.Token, id, rows[0], testWebIDFragment(t)))
	waiting := request(id)
	survivor := request(other.Snapshot.DeviceID)
	expectViewError(t, nil, c.RemoveDevice(ctx, owner.Token, id))
	_, err = c.PendingWebIDs(ctx, host.Token)
	expectViewError(t, ErrSession, err)
	fresh := testLogin(t, c, "alice", install, "Host")
	enable(fresh)
	if rows, err := c.PendingWebIDs(ctx, fresh.Token); err != nil || len(rows) != 0 {
		t.Fatal("re-login inherited a browser request", err)
	}
	expectViewError(t, ErrDesktopUnavailable, c.DeclineWebID(ctx, fresh.Token, waiting.RequestID))
	for _, ticket := range []WebIDTicket{waiting, ready} {
		if st, err := c.WebIDStatus(ctx, ticket); err != nil || st.State != WebIDUnavailable || st.Envelope != nil {
			t.Fatal("removed login still delivered an invitation", st.State, err)
		}
	}
	if st, err := c.WebIDStatus(ctx, survivor); err != nil || st.State != WebIDWaiting {
		t.Fatal("another account's request was revoked", st.State, err)
	}
	next := request(id)
	if st, err := c.WebIDStatus(ctx, next); err != nil || st.State != WebIDWaiting {
		t.Fatal("fresh login cannot receive new requests", st.State, err)
	}
	enable(fresh) // replace only the receiver key, keeping the login
	if st, err := c.WebIDStatus(ctx, next); err != nil || st.State != WebIDUnavailable {
		t.Fatal("a replaced receiver inherited the old request", st.State, err)
	}
}

func TestWebIDExpiredLeaseCannotResumeDelivery(t *testing.T) {
	_, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	host := testLogin(t, c, "alice", NewSecret(), "Host")
	key := newTestViewKey(t)
	renew := func() {
		t.Helper()
		expectViewError(t, nil, c.SetDesktopIDReceiver(ctx, host.Token, DesktopAsk, key))
	}
	renew()
	id := host.Snapshot.DeviceID
	ticket, err := c.RequestWebID(ctx, id, testWebIDViewer(t).PublicKey())
	expectViewError(t, nil, err)
	advance(ViewReceiverHeartbeat)
	renew()
	rows, err := c.PendingWebIDs(ctx, host.Token)
	if err != nil || len(rows) != 1 || rows[0].RequestID != ticket.RequestID {
		t.Fatal("normal renewal lost the request", err)
	}
	expectViewError(t, nil, c.DeliverWebID(ctx, host.Token, id, rows[0], testWebIDFragment(t)))
	// No browser polls during the interruption. Reopening with the very
	// same key cannot extend consent past the old receiving lease.
	advance(viewReceiverTTL)
	renew()
	if st, err := c.WebIDStatus(ctx, ticket); err != nil || st.State != WebIDUnavailable || st.Envelope != nil {
		t.Fatal("late renewal revived an undelivered invitation", st.State, err)
	}
}

func TestWebIDGuestReceiver(t *testing.T) {
	server, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	expectViewError(t, nil, server.EnableGuestDesktop())
	key := newTestViewKey(t)
	guest, err := c.OpenGuestDesktopReceiver(ctx, key)
	expectViewError(t, nil, err)
	viewer := testWebIDViewer(t)
	id, err := c.RequestWebID(ctx, guest.DeviceID, viewer.PublicKey())
	expectViewError(t, nil, err)
	rows, err := c.PendingWebIDs(ctx, guest.Token)
	if err != nil || len(rows) != 1 {
		t.Fatal("guest did not see its request", err)
	}
	fragment := testWebIDFragment(t)
	expectViewError(t, nil, c.DeliverWebID(ctx, guest.Token, guest.DeviceID, rows[0], fragment))
	st, err := c.WebIDStatus(ctx, id)
	expectViewError(t, nil, err)
	if got, err := OpenWebIDEnvelope(viewer, guest.DeviceID, id.RequestID, *st.Envelope); err != nil || got != fragment {
		t.Fatal("guest delivery failed", err)
	}
	ticket, err := c.RequestWebID(ctx, guest.DeviceID, viewer.PublicKey())
	expectViewError(t, nil, err)
	next, err := c.OpenGuestDesktopReceiver(ctx, key)
	if err != nil || next.DeviceID != guest.DeviceID || next.Token == guest.Token {
		t.Fatal("expected a fresh lease with the same public ID", err)
	}
	_, err = c.PendingWebIDs(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
	if rows, err := c.PendingWebIDs(ctx, next.Token); err != nil || len(rows) != 0 {
		t.Fatal("a replacement guest lease inherited a request", err)
	}
	if st, err := c.WebIDStatus(ctx, ticket); err != nil || st.State != WebIDUnavailable {
		t.Fatal("old guest request survived replacement", st.State, err)
	}
}
