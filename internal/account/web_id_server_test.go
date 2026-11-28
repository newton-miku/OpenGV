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

func TestWebIDGuestReceiver(t *testing.T) {
	server, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	expectViewError(t, nil, server.EnableGuestDesktop())
	guest, err := c.OpenGuestDesktopReceiver(ctx, newTestViewKey(t))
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
}
