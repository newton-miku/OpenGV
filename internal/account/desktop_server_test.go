package account

import (
	"encoding/base64"
	"testing"
)

func TestDesktopReceiverPolicyAndRevocation(t *testing.T) {
	limit := testRelayBandwidth(t)
	s, c, advance := setupViewDirectoryWithRelay(t, limit)
	ctx := t.Context()
	controller := testLogin(t, c, "alice", NewSecret(), "Controller")
	receiver := testLogin(t, c, "alice", NewSecret(), "Receiver")
	observer := testLogin(t, c, "alice", NewSecret(), "Third device")
	outsider := testLogin(t, c, "bob", NewSecret(), "Another account")
	v, r := controller.Token, receiver.Token
	target := receiver.Snapshot.DeviceID
	vk, rk := newTestViewKey(t), newTestViewKey(t)
	_, err := c.CreateDesktopInvitation(ctx, v, target, vk)
	expectViewError(t, ErrDesktopUnavailable, err)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopTrusted))
	expectViewError(t, nil, c.SetViewReceiver(ctx, r, true))
	_, err = c.CreateDesktopInvitation(ctx, outsider.Token, target, newTestViewKey(t))
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.CreateDesktopInvitation(ctx, r, target, newTestViewKey(t))
	expectViewError(t, ErrDesktopUnavailable, err)

	view, err := c.CreateViewInvitation(ctx, v, target, vk)
	expectViewError(t, nil, err)
	invite, err := c.CreateDesktopInvitation(ctx, v, target, vk)
	expectViewError(t, nil, err)
	if invite.Mode != DesktopTrusted || invite.State != ViewPending || invite.Admitted {
		t.Fatal("trusted mode alone changed the invitation state")
	}
	incoming, err := c.IncomingDesktopInvitations(ctx, r)
	expectViewError(t, nil, err)
	if len(incoming) != 1 || incoming[0].ID != invite.ID {
		t.Fatal("desktop inbox did not isolate the desktop invitation")
	}
	for _, token := range []string{observer.Token, outsider.Token} {
		_, err = c.DesktopInvitation(ctx, token, invite.ID)
		expectViewError(t, ErrDesktopUnavailable, err)
	}
	_, err = c.ViewInvitation(ctx, v, invite.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.DesktopInvitation(ctx, v, view.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.DecideDesktopInvitation(ctx, v, invite.ID, true, rk)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.AdmitDesktopInvitation(ctx, r, invite.ID)
	expectViewError(t, ErrDesktopConflict, err)

	accepted, err := c.DecideDesktopInvitation(ctx, r, invite.ID, true, rk)
	expectViewError(t, nil, err)
	if accepted.Admitted || accepted.RelayMaxKbps != 0 {
		t.Fatal("permission to signal granted permission to control")
	}
	_, err = c.AdmitDesktopInvitation(ctx, r, invite.ID)
	expectViewError(t, ErrDesktopConflict, err)
	blob := base64.RawURLEncoding.EncodeToString([]byte("bounded test envelope"))
	expectViewError(t, ErrDesktopUnavailable, c.PublishDesktopSignal(ctx, r, invite.ID, ViewOffer, blob))
	expectViewError(t, ErrDesktopConflict, c.PublishDesktopSignal(ctx, r, invite.ID, ViewAnswer, blob))
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, v, invite.ID, ViewOffer, blob))
	_, err = c.AdmitDesktopInvitation(ctx, r, invite.ID)
	expectViewError(t, ErrDesktopConflict, err)
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, r, invite.ID, ViewAnswer, blob))
	_, err = c.AdmitDesktopInvitation(ctx, v, invite.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	granted, err := c.AdmitDesktopInvitation(ctx, r, invite.ID)
	expectViewError(t, nil, err)
	if !granted.Admitted || granted.RelayMaxKbps != limit.Kbps() || !granted.ExpiresAt.Equal(s.now().Add(desktopAdmissionLifetime)) || !granted.ExpiresAt.Before(receiver.ExpiresAt) || !granted.ExpiresAt.After(accepted.ExpiresAt) {
		t.Fatal("desktop admission outlived its independent grant limit")
	}
	_, err = c.DesktopSignal(ctx, v, invite.ID, ViewAnswer)
	expectViewError(t, ErrDesktopConflict, err)
	confirm, err := c.AdmitDesktopInvitation(ctx, r, invite.ID)
	expectViewError(t, nil, err)
	path := desktopInvitations + "/" + invite.ID
	assertMixedRelayGrant(t, c, path, invite.ID, r, true)
	relayWire(t, c, "GET", path, v, nil, 200, "")
	relayWire(t, c, "GET", path, observer.Token, nil, 404, "")
	if confirm.RelayMaxKbps != limit.Kbps() || !confirm.ExpiresAt.Equal(granted.ExpiresAt) {
		t.Fatal("retry renewed the desktop grant")
	}

	// The receiving device can switch back to requiring a decision without
	// leaving the account or revoking unrelated viewing invitations.
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopAsk))
	_, err = c.DesktopInvitation(ctx, v, invite.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.ViewInvitation(ctx, v, view.ID)
	expectViewError(t, nil, err)
	ask, err := c.CreateDesktopInvitation(ctx, v, target, newTestViewKey(t))
	expectViewError(t, nil, err)
	if ask.Mode != DesktopAsk || ask.Admitted {
		t.Fatal("manual-consent mode did not apply to the next invitation")
	}
	advance(DesktopReceiverHeartbeat)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopAsk))
	_, err = c.DesktopInvitation(ctx, v, ask.ID)
	expectViewError(t, nil, err)
	advance(viewReceiverTTL)
	_, err = c.DesktopInvitation(ctx, v, ask.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.CreateDesktopInvitation(ctx, v, target, newTestViewKey(t))
	expectViewError(t, ErrDesktopUnavailable, err)
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, r, DesktopTrusted))
	logout, err := c.CreateDesktopInvitation(ctx, v, target, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.Logout(ctx, r))
	_, err = c.DesktopInvitation(ctx, v, logout.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
}
