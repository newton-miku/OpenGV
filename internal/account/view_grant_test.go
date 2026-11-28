package account

import (
	"testing"
	"time"
)

func TestViewGrantRequiresReceiverAndBothSignals(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "Viewer")
	advance(time.Second) // viewer expires first
	b := testLogin(t, c, "alice", NewSecret(), "Sharing PC")
	third := testLogin(t, c, "alice", NewSecret(), "Third PC")
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, b.Token, DesktopTrusted))
	v, err := c.CreateViewInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	for _, who := range []string{a.Token, third.Token} {
		_, err = c.ConfirmViewSharing(ctx, who, v.ID)
		expectViewError(t, ErrViewUnavailable, err)
	}
	_, err = c.ViewSharing(ctx, third.Token, v.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.ConfirmViewSharing(ctx, b.Token, v.ID)
	expectViewError(t, ErrViewConflict, err)
	accepted, err := c.DecideViewInvitation(ctx, b.Token, v.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.ViewSharing(ctx, a.Token, v.ID)
	expectViewError(t, ErrViewConflict, err)
	expectViewError(t, nil, c.PublishViewSignal(ctx, a.Token, v.ID, ViewOffer, "Zg"))
	_, err = c.ConfirmViewSharing(ctx, b.Token, v.ID)
	expectViewError(t, ErrViewConflict, err)
	expectViewError(t, nil, c.PublishViewSignal(ctx, b.Token, v.ID, ViewAnswer, "YQ"))
	_, err = c.ViewSharing(ctx, a.Token, v.ID)
	expectViewError(t, ErrViewConflict, err)
	_, err = c.AdmitDesktopInvitation(ctx, b.Token, v.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	grant, err := c.ConfirmViewSharing(ctx, b.Token, v.ID)
	expectViewError(t, nil, err)
	if !grant.Sharing || !grant.ExpiresAt.Equal(s.now().Add(desktopAdmissionLifetime)) || !grant.ExpiresAt.Before(a.ExpiresAt) || !grant.ExpiresAt.After(accepted.ExpiresAt) || grant.ViewerKey != accepted.ViewerKey || grant.ReceiverKey != accepted.ReceiverKey {
		t.Fatal("unexpected view-only grant")
	}
	for i := 0; i < 5; i++ {
		advance(ViewReceiverHeartbeat)
		expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	}
	retry, err := c.ConfirmViewSharing(ctx, b.Token, v.ID)
	expectViewError(t, nil, err)
	if retry != grant {
		t.Fatal("retry extended or changed the grant")
	}
	got, err := c.ViewSharing(ctx, a.Token, v.ID)
	expectViewError(t, nil, err)
	if got != grant {
		t.Fatal("viewer did not observe the receiver's exact grant")
	}
	_, err = c.ViewSignal(ctx, a.Token, v.ID, ViewAnswer)
	expectViewError(t, ErrViewConflict, err)
	expectViewError(t, ErrViewConflict, c.PublishViewSignal(ctx, b.Token, v.ID, ViewAnswer, "YQ"))
	// Desktop and viewing use separate permissions, but capture is exclusive.
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, b.Token, DesktopAsk))
	desktop, err := c.CreateDesktopInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.ConfirmViewSharing(ctx, b.Token, desktop.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.DecideDesktopInvitation(ctx, b.Token, desktop.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, a.Token, desktop.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, b.Token, desktop.ID, ViewAnswer, "YQ"))
	_, err = c.AdmitDesktopInvitation(ctx, b.Token, desktop.ID)
	expectViewError(t, ErrDesktopConflict, err)
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, false))
	_, err = c.ViewSharing(ctx, a.Token, v.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.AdmitDesktopInvitation(ctx, b.Token, desktop.ID)
	expectViewError(t, nil, err)
}

func TestViewGrantRevocation(t *testing.T) {
	for _, change := range []string{"cancel", "lease", "viewer logout", "receiver replaced"} {
		t.Run(change, func(t *testing.T) {
			_, c, advance := setupViewDirectory(t)
			ctx := t.Context()
			install := NewSecret()
			a := testLogin(t, c, "alice", NewSecret(), "Viewer")
			b := testLogin(t, c, "alice", install, "Sharing PC")
			expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
			v, err := c.CreateViewInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
			expectViewError(t, nil, err)
			_, err = c.DecideViewInvitation(ctx, b.Token, v.ID, true, newTestViewKey(t))
			expectViewError(t, nil, err)
			expectViewError(t, nil, c.PublishViewSignal(ctx, a.Token, v.ID, ViewOffer, "Zg"))
			expectViewError(t, nil, c.PublishViewSignal(ctx, b.Token, v.ID, ViewAnswer, "YQ"))
			_, err = c.ConfirmViewSharing(ctx, b.Token, v.ID)
			expectViewError(t, nil, err)
			survivor := a.Token
			switch change {
			case "cancel":
				expectViewError(t, nil, c.CancelViewInvitation(ctx, a.Token, v.ID))
			case "lease":
				advance(viewReceiverTTL)
				expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
			case "viewer logout":
				expectViewError(t, nil, c.Logout(ctx, a.Token))
				survivor = b.Token
			case "receiver replaced":
				_ = testLogin(t, c, "alice", install, "Same PC")
			}
			_, err = c.ViewSharing(ctx, survivor, v.ID)
			expectViewError(t, ErrViewUnavailable, err)
		})
	}
}
