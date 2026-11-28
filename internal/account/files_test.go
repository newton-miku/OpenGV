package account

import "testing"

func TestFileInviteConsentAndScope(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "Sender")
	b := testLogin(t, c, "alice", NewSecret(), "Receiver")
	other := testLogin(t, c, "alice", NewSecret(), "Third device")
	cross := testLogin(t, c, "bob", NewSecret(), "Other account")
	ak, bk := newTestViewKey(t), newTestViewKey(t)
	target := b.Snapshot.DeviceID
	capability := func(files, view bool) {
		t.Helper()
		snap, err := c.Devices(ctx, a.Token)
		expectViewError(t, nil, err)
		for _, d := range snap.Devices {
			if d.ID == target {
				if !d.Online || d.FilesAvailable != files || d.ViewAvailable != view {
					t.Fatalf("unexpected capabilities: %+v", d)
				}
				return
			}
		}
		t.Fatal("target missing from directory")
	}
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, b.Token, DesktopTrusted))
	capability(false, true)
	_, err := c.CreateFileInvitation(ctx, a.Token, target, ak)
	expectViewError(t, ErrFileUnavailable, err)
	expectViewError(t, nil, c.SetFileReceiver(ctx, b.Token, true))
	capability(true, true)
	for _, who := range []LoginResult{b, cross} {
		_, err := c.CreateFileInvitation(ctx, who.Token, target, ak)
		expectViewError(t, ErrFileUnavailable, err)
	}
	expectViewError(t, nil, s.EnableGuestDesktop())
	guest, err := c.OpenGuestDesktopReceiver(ctx, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, ErrSession, c.SetFileReceiver(ctx, guest.Token, true))
	_, err = c.IncomingFileInvitations(ctx, guest.Token)
	expectViewError(t, ErrSession, err)
	_, err = c.CreateFileInvitation(ctx, a.Token, guest.DeviceID, ak)
	expectViewError(t, ErrFileUnavailable, err)
	v, err := c.CreateViewInvitation(ctx, a.Token, target, ak)
	expectViewError(t, nil, err)
	d, err := c.CreateDesktopInvitation(ctx, a.Token, target, ak)
	expectViewError(t, nil, err)
	f, err := c.CreateFileInvitation(ctx, a.Token, target, ak)
	expectViewError(t, nil, err)
	if f.Sender.ID != a.Snapshot.DeviceID || f.Receiver.ID != target || f.State != ViewPending || f.SenderKey != "" || f.ReceiverKey != "" {
		t.Fatal("pending file invitation is not bound to the pair")
	}
	_, err = c.CreateFileInvitation(ctx, a.Token, target, ak)
	expectViewError(t, ErrFileConflict, err)
	rows, err := c.IncomingFileInvitations(ctx, b.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0] != f {
		t.Fatal("wrong file inbox")
	}
	views, err := c.IncomingViewInvitations(ctx, b.Token)
	expectViewError(t, nil, err)
	if len(views) != 1 || views[0].ID != v.ID {
		t.Fatal("wrong view inbox")
	}
	desks, err := c.IncomingDesktopInvitations(ctx, b.Token)
	expectViewError(t, nil, err)
	if len(desks) != 1 || desks[0].ID != d.ID {
		t.Fatal("wrong desktop inbox")
	}
	for _, id := range []string{v.ID, d.ID} {
		_, err := c.FileInvitation(ctx, a.Token, id)
		expectViewError(t, ErrFileUnavailable, err)
		_, err = c.DecideFileInvitation(ctx, b.Token, id, true, bk)
		expectViewError(t, ErrFileUnavailable, err)
	}
	_, err = c.ViewInvitation(ctx, a.Token, f.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.ConfirmViewSharing(ctx, b.Token, f.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.AdmitDesktopInvitation(ctx, b.Token, f.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	expectViewError(t, ErrDesktopUnavailable, c.CancelDesktopInvitation(ctx, b.Token, f.ID))
	expectViewError(t, ErrViewUnavailable, c.CancelViewInvitation(ctx, b.Token, f.ID))
	for _, who := range []LoginResult{a, other, cross} {
		_, err := c.DecideFileInvitation(ctx, who.Token, f.ID, true, bk)
		expectViewError(t, ErrFileUnavailable, err)
	}
	for _, who := range []LoginResult{other, cross} {
		_, err := c.FileInvitation(ctx, who.Token, f.ID)
		expectViewError(t, ErrFileUnavailable, err)
		expectViewError(t, ErrFileUnavailable, c.CancelFileInvitation(ctx, who.Token, f.ID))
	}
	_, err = c.DecideFileInvitation(ctx, guest.Token, f.ID, true, bk)
	expectViewError(t, ErrSession, err)
	expectViewError(t, ErrFileConflict, c.PublishFileSignal(ctx, a.Token, f.ID, ViewOffer, "Zg"))
	_, err = ak.DeriveFiles(f)
	expectViewError(t, ErrFileConflict, err)
	_, err = c.DecideFileInvitation(ctx, b.Token, f.ID, true, ak)
	expectViewError(t, ErrFileConflict, err)
	accepted, err := c.DecideFileInvitation(ctx, b.Token, f.ID, true, bk)
	expectViewError(t, nil, err)
	if accepted.SenderKey != ak.Public() || accepted.ReceiverKey != bk.Public() {
		t.Fatal("unbound file keys")
	}
	retry, err := c.DecideFileInvitation(ctx, b.Token, f.ID, true, bk)
	expectViewError(t, nil, err)
	if accepted != retry {
		t.Fatal("retry changed acceptance")
	}
	k1, err := ak.DeriveFiles(accepted)
	expectViewError(t, nil, err)
	k2, err := bk.DeriveFiles(accepted)
	expectViewError(t, nil, err)
	viewKey, err := ak.Derive(accepted.pair())
	expectViewError(t, nil, err)
	desktopKey, err := ak.DeriveDesktop(DesktopInvitation{ViewInvitation: accepted.pair(), Mode: DesktopTrusted, Access: DesktopDirectory})
	expectViewError(t, nil, err)
	if k1 != k2 || k1 == ([32]byte{}) || k1 == viewKey || k1 == desktopKey {
		t.Fatal("file keys not purpose-separated")
	}
	wrong := accepted
	wrong.Purpose = "view"
	_, err = ak.DeriveFiles(wrong)
	expectViewError(t, ErrFileConflict, err)
	expectViewError(t, ErrFileConflict, c.PublishFileSignal(ctx, b.Token, f.ID, ViewAnswer, "YQ"))
	expectViewError(t, ErrFileUnavailable, c.PublishFileSignal(ctx, b.Token, f.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.PublishFileSignal(ctx, a.Token, f.ID, ViewOffer, "Zg"))
	got, err := c.FileSignal(ctx, b.Token, f.ID, ViewOffer)
	expectViewError(t, nil, err)
	if got != "Zg" {
		t.Fatal("wrong offer")
	}
	expectViewError(t, nil, c.PublishFileSignal(ctx, b.Token, f.ID, ViewAnswer, "YQ"))
	got, err = c.FileSignal(ctx, a.Token, f.ID, ViewAnswer)
	expectViewError(t, nil, err)
	if got != "YQ" {
		t.Fatal("wrong answer")
	}
	expectViewError(t, nil, c.SetFileReceiver(ctx, b.Token, false))
	capability(false, true)
	_, err = c.FileInvitation(ctx, a.Token, f.ID)
	expectViewError(t, ErrFileUnavailable, err)
	_, err = c.ViewInvitation(ctx, a.Token, v.ID)
	expectViewError(t, nil, err)
	_, err = c.DesktopInvitation(ctx, a.Token, d.ID)
	expectViewError(t, nil, err)
}

func TestFileInviteRevocation(t *testing.T) {
	for _, why := range []string{"decline", "sender cancel", "lease expires", "sender logout", "receiver replaced"} {
		t.Run(why, func(t *testing.T) {
			_, c, advance := setupViewDirectory(t)
			ctx := t.Context()
			a := testLogin(t, c, "alice", NewSecret(), "A")
			install := NewSecret()
			b := testLogin(t, c, "alice", install, "B")
			expectViewError(t, nil, c.SetFileReceiver(ctx, b.Token, true))
			f, err := c.CreateFileInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
			expectViewError(t, nil, err)
			reader := a.Token
			if why == "decline" {
				v, err := c.DecideFileInvitation(ctx, b.Token, f.ID, false, nil)
				expectViewError(t, nil, err)
				if v.State != ViewDeclined {
					t.Fatal("lost decline")
				}
				_, err = c.DecideFileInvitation(ctx, b.Token, f.ID, true, newTestViewKey(t))
				expectViewError(t, ErrFileConflict, err)
				expectViewError(t, ErrFileConflict, c.PublishFileSignal(ctx, a.Token, f.ID, ViewOffer, "Zg"))
				advance(viewDeclineTTL)
			} else {
				_, err = c.DecideFileInvitation(ctx, b.Token, f.ID, true, newTestViewKey(t))
				expectViewError(t, nil, err)
				switch why {
				case "sender cancel":
					expectViewError(t, nil, c.CancelFileInvitation(ctx, a.Token, f.ID))
				case "lease expires":
					advance(viewReceiverTTL)
					expectViewError(t, nil, c.SetFileReceiver(ctx, b.Token, true))
				case "sender logout":
					expectViewError(t, nil, c.Logout(ctx, a.Token))
					reader = b.Token
				case "receiver replaced":
					fresh := testLogin(t, c, "alice", install, "New B")
					expectViewError(t, nil, c.SetFileReceiver(ctx, fresh.Token, true))
				}
			}
			_, err = c.FileInvitation(ctx, reader, f.ID)
			expectViewError(t, ErrFileUnavailable, err)
			_, err = c.FileSignal(ctx, reader, f.ID, ViewAnswer)
			expectViewError(t, ErrFileUnavailable, err)
		})
	}
}
