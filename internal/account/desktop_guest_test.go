package account

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestGuestDesktopReceiverDisabledByDefault(t *testing.T) {
	_, api, _ := setupViewDirectory(t)
	_, err := api.OpenGuestDesktopReceiver(t.Context(), newTestViewKey(t))
	expectViewError(t, ErrDesktopUnavailable, err)
}

func TestGuestDesktopReceiverScopeAndAdmission(t *testing.T) {
	limit := testRelayBandwidth(t)
	server, api, _ := setupViewDirectoryWithRelay(t, limit)
	ctx := t.Context()
	expectViewError(t, nil, server.EnableGuestDesktop())
	sender := testLogin(t, api, "alice", NewSecret(), "Controller")
	senderID := sender.Snapshot.DeviceID
	senderKey, guestKey := newTestViewKey(t), newTestViewKey(t)
	guest, err := api.OpenGuestDesktopReceiver(ctx, guestKey)
	expectViewError(t, nil, err)
	other, err := api.OpenGuestDesktopReceiver(ctx, newTestViewKey(t))
	expectViewError(t, nil, err)
	if guest.DeviceID == senderID || guest.DeviceID == other.DeviceID || guest.Token == other.Token {
		t.Fatal("guest credentials or addresses collided")
	}
	directory, err := api.Devices(ctx, sender.Token)
	expectViewError(t, nil, err)
	if len(directory.Devices) != 1 || directory.Devices[0].ID != senderID {
		t.Fatal("guest entered the account directory")
	}
	_, err = api.Devices(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
	expectViewError(t, ErrSession, api.Logout(ctx, guest.Token))
	expectViewError(t, ErrSession, api.SetDesktopIDReceiver(ctx, guest.Token, DesktopTrusted, guestKey))
	expectViewError(t, ErrSession, api.RenewGuestDesktopReceiver(ctx, sender.Token))
	_, err = api.ICECredentials(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
	_, err = api.IncomingViewInvitations(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
	_, err = api.CreateDesktopInvitation(ctx, guest.Token, other.DeviceID, senderKey)
	expectViewError(t, ErrSession, err)
	_, err = api.CreateDesktopIDInvitation(ctx, guest.Token, guest.DeviceID, other.DeviceID, senderKey, "")
	expectViewError(t, ErrSession, err)
	_, err = api.CreateDesktopInvitation(ctx, sender.Token, guest.DeviceID, senderKey)
	expectViewError(t, ErrDesktopUnavailable, err)

	invite, err := api.CreateDesktopIDInvitation(ctx, sender.Token, senderID, guest.DeviceID, senderKey, "")
	expectViewError(t, nil, err)
	if invite.State != ViewPending || invite.Mode != DesktopAsk || invite.Access != DesktopIDAsk || invite.Admitted || invite.Receiver.Name != "设备 "+guest.DeviceID {
		t.Fatal("guest ID pairing did not start with receiver-only consent")
	}
	for _, token := range []string{sender.Token, other.Token} {
		_, err = api.DecideDesktopInvitation(ctx, token, invite.ID, true, newTestViewKey(t))
		expectViewError(t, ErrDesktopUnavailable, err)
		_, err = api.AdmitDesktopInvitation(ctx, token, invite.ID)
		expectViewError(t, ErrDesktopUnavailable, err)
	}
	_, err = api.DesktopInvitation(ctx, other.Token, invite.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	rows, err := api.IncomingDesktopInvitations(ctx, guest.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0].ID != invite.ID {
		t.Fatal("invitation did not reach its intended guest")
	}
	rows, err = api.IncomingDesktopInvitations(ctx, other.Token)
	expectViewError(t, nil, err)
	if len(rows) != 0 {
		t.Fatal("invitation reached a different guest")
	}
	_, err = api.AdmitDesktopInvitation(ctx, guest.Token, invite.ID)
	expectViewError(t, ErrDesktopConflict, err)
	accepted, err := api.DecideDesktopInvitation(ctx, guest.Token, invite.ID, true, guestKey)
	expectViewError(t, nil, err)
	if accepted.Admitted {
		t.Fatal("consent alone admitted the transport")
	}
	left, err := senderKey.DeriveDesktop(accepted)
	expectViewError(t, nil, err)
	right, err := guestKey.DeriveDesktop(accepted)
	expectViewError(t, nil, err)
	if left != right {
		t.Fatal("pair keys disagree")
	}
	offer := base64.RawURLEncoding.EncodeToString([]byte("local offer fixture"))
	answer := base64.RawURLEncoding.EncodeToString([]byte("local answer fixture"))
	expectViewError(t, ErrDesktopUnavailable, api.PublishDesktopSignal(ctx, guest.Token, invite.ID, ViewOffer, offer))
	expectViewError(t, nil, api.PublishDesktopSignal(ctx, sender.Token, invite.ID, ViewOffer, offer))
	got, err := api.DesktopSignal(ctx, guest.Token, invite.ID, ViewOffer)
	expectViewError(t, nil, err)
	if got != offer {
		t.Fatal("guest did not receive the offer")
	}
	_, err = api.AdmitDesktopInvitation(ctx, guest.Token, invite.ID)
	expectViewError(t, ErrDesktopConflict, err)
	expectViewError(t, nil, api.PublishDesktopSignal(ctx, guest.Token, invite.ID, ViewAnswer, answer))
	got, err = api.DesktopSignal(ctx, sender.Token, invite.ID, ViewAnswer)
	expectViewError(t, nil, err)
	if got != answer {
		t.Fatal("sender did not receive the guest answer")
	}
	grant, err := api.AdmitDesktopInvitation(ctx, guest.Token, invite.ID)
	expectViewError(t, nil, err)
	if !grant.Admitted || grant.RelayMaxKbps != limit.Kbps() || !grant.ExpiresAt.Equal(guest.ExpiresAt) {
		t.Fatal("guest grant not bounded by receiver identity lifetime")
	}
	hostGrant, err := api.DesktopInvitation(ctx, guest.Token, invite.ID)
	expectViewError(t, nil, err)
	viewerGrant, err := api.DesktopInvitation(ctx, sender.Token, invite.ID)
	expectViewError(t, nil, err)
	if hostGrant.RelayMaxKbps != limit.Kbps() || viewerGrant.RelayMaxKbps != 0 {
		t.Fatal("guest desktop bandwidth did not follow the admitted receiver role")
	}
	expectViewError(t, nil, api.CloseGuestDesktopReceiver(ctx, guest.Token))
	_, err = api.DesktopInvitation(ctx, sender.Token, invite.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = api.CreateDesktopIDInvitation(ctx, sender.Token, senderID, guest.DeviceID, senderKey, "")
	expectViewError(t, ErrDesktopUnavailable, err)
}

func TestGuestDesktopReceiverRenewalAndExpiry(t *testing.T) {
	server, api, advance := setupViewDirectory(t)
	ctx := t.Context()
	expectViewError(t, nil, server.EnableGuestDesktop())
	sender := testLogin(t, api, "alice", NewSecret(), "Controller")
	key := newTestViewKey(t)
	guest, err := api.OpenGuestDesktopReceiver(ctx, newTestViewKey(t))
	expectViewError(t, nil, err)
	advance(viewReceiverTTL - time.Second)
	expectViewError(t, nil, api.RenewGuestDesktopReceiver(ctx, guest.Token))
	advance(time.Second)
	invite, err := api.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, guest.DeviceID, key, "")
	expectViewError(t, nil, err)
	advance(viewReceiverTTL - time.Second)
	_, err = api.DesktopInvitation(ctx, sender.Token, invite.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	expectViewError(t, ErrSession, api.RenewGuestDesktopReceiver(ctx, guest.Token))
	_, err = api.IncomingDesktopInvitations(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
}

func TestGuestDesktopReceiverRateLimit(t *testing.T) {
	server, api, advance := setupViewDirectory(t)
	expectViewError(t, nil, server.EnableGuestDesktop())
	ctx := t.Context()
	key := newTestViewKey(t)
	for range 4 {
		_, err := api.OpenGuestDesktopReceiver(ctx, key)
		expectViewError(t, nil, err)
	}
	_, err := api.OpenGuestDesktopReceiver(ctx, key)
	expectViewError(t, ErrBusy, err)
	advance(10 * time.Second)
	_, err = api.OpenGuestDesktopReceiver(ctx, key)
	expectViewError(t, nil, err)
}
