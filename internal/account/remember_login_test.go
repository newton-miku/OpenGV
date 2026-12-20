package account

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"
)

func TestLoginRejectionHintIsTokenScoped(t *testing.T) {
	_, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	stale := c.WatchLoginRejections(first, a.Token)
	current := c.WatchLoginRejections(ctx, b.Token)
	cancel() // old per-poll cleanup must not unsubscribe the new login

	// No ID lease: the host endpoint says 401 even for an active account.
	_, err := c.PendingWebIDs(ctx, a.Token)
	expectViewError(t, ErrSession, err)
	if len(stale) != 0 || len(current) != 0 {
		t.Fatal("another login woke the current directory poller")
	}
	for range 2 {
		_, err = c.PendingWebIDs(ctx, b.Token)
		expectViewError(t, ErrSession, err)
	}
	if len(current) != 1 {
		t.Fatal("background rejections did not coalesce into a single recheck")
	}
	<-current
	_, err = c.Devices(ctx, b.Token)
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.RemoveDevice(ctx, a.Token, b.Snapshot.DeviceID))
	_, err = c.Devices(ctx, b.Token)
	expectViewError(t, ErrSession, err)
	if len(current) != 0 {
		t.Fatal("directory recheck scheduled another recheck")
	}
}

func TestOfflineDeviceRemovalSurvivesRestart(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	install := NewSecret()
	owner := testLogin(t, c, "alice", NewSecret(), "Owner")
	removed := testLogin(t, c, "alice", install, "Offline")
	peer := testLogin(t, c, "alice", NewSecret(), "Other PC")
	other := testLogin(t, c, "bob", install, "Same installation")
	id := removed.Snapshot.DeviceID
	expectViewError(t, nil, c.SetViewReceiver(ctx, removed.Token, true))
	expectViewError(t, nil, c.SetFileReceiver(ctx, removed.Token, true))

	// An idle but unexpired device must still be selectable for removal.
	offline := func() {
		t.Helper()
		got, err := c.Devices(ctx, owner.Token)
		expectViewError(t, nil, err)
		for _, d := range got.Devices {
			if d.ID == id && !d.Online && !d.ViewAvailable && !d.FilesAvailable && len(got.Devices) == 3 {
				return
			}
		}
		t.Fatal("missing offline login or stale receiver leases")
	}
	advance(onlineFor + time.Second)
	offline()
	restart := func() {
		t.Helper()
		expectViewError(t, nil, s.Close())
		reopened, err := OpenServer(filepath.Dir(s.path))
		expectViewError(t, nil, err)
		t.Cleanup(func() { _ = reopened.Close() })
		s, c = reopened, newTestClient(t, reopened)
	}
	restart()
	offline()
	expectViewError(t, ErrDevice, c.RemoveDevice(ctx, other.Token, id))
	expectViewError(t, ErrDevice, c.RemoveDevice(ctx, owner.Token, owner.Snapshot.DeviceID))
	offline()
	expectViewError(t, nil, c.RemoveDevice(ctx, owner.Token, id))
	restart()

	got, err := c.Devices(ctx, peer.Token)
	if err != nil || len(got.Devices) != 2 {
		t.Fatal("unrelated same-account device lost its login or saw a stale device", err)
	}
	for _, d := range got.Devices {
		if d.ID != owner.Snapshot.DeviceID && d.ID != peer.Snapshot.DeviceID {
			t.Fatal("unexpected device after revocation")
		}
	}
	if got, err = c.Devices(ctx, other.Token); err != nil || got.Username != "bob" || len(got.Devices) != 1 || got.DeviceID != other.Snapshot.DeviceID {
		t.Fatal("revocation crossed the account boundary", err)
	}
	_, err = c.Devices(ctx, removed.Token)
	expectViewError(t, ErrSession, err)
	fresh := testLogin(t, c, "alice", install, "Back")
	if fresh.Snapshot.DeviceID != id || fresh.Token == removed.Token {
		t.Fatal("explicit re-login must preserve only the enrollment, not the credential")
	}
	restart()
	expectViewError(t, ErrSession, c.Logout(ctx, removed.Token))
	expectViewError(t, ErrSession, c.RemoveDevice(ctx, removed.Token, owner.Snapshot.DeviceID))
	expectViewError(t, ErrSession, c.SetDesktopReceiver(ctx, removed.Token, DesktopTrusted))
	expectViewError(t, ErrSession, c.SetViewReceiver(ctx, removed.Token, true))
	expectViewError(t, ErrSession, c.SetFileReceiver(ctx, removed.Token, true))
	_, err = c.ICECredentials(ctx, removed.Token)
	expectViewError(t, ErrSession, err)
	_, err = c.Devices(ctx, fresh.Token)
	expectViewError(t, nil, err)
	_, err = c.Devices(ctx, owner.Token)
	expectViewError(t, nil, err)
}

func TestDeviceRemovalCommitsBeforeRevokingBothRoles(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "Owner")
	b := testLogin(t, c, "alice", NewSecret(), "Removed")
	p := testLogin(t, c, "alice", NewSecret(), "Peer")

	// b is controlling a, sharing its own screen with p and receiving a
	// file invitation. A separate p -> a file invitation must survive.
	expectViewError(t, nil, c.SetDesktopReceiver(ctx, a.Token, DesktopTrusted))
	control, err := c.CreateDesktopInvitation(ctx, b.Token, a.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.DecideDesktopInvitation(ctx, a.Token, control.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, b.Token, control.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.PublishDesktopSignal(ctx, a.Token, control.ID, ViewAnswer, "YQ"))
	_, err = c.AdmitDesktopInvitation(ctx, a.Token, control.ID)
	expectViewError(t, nil, err)

	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	view, err := c.CreateViewInvitation(ctx, p.Token, b.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.DecideViewInvitation(ctx, b.Token, view.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.PublishViewSignal(ctx, p.Token, view.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.PublishViewSignal(ctx, b.Token, view.ID, ViewAnswer, "YQ"))
	_, err = c.ConfirmViewSharing(ctx, b.Token, view.ID)
	expectViewError(t, nil, err)

	expectViewError(t, nil, c.SetFileReceiver(ctx, b.Token, true))
	expectViewError(t, nil, c.SetFileReceiver(ctx, a.Token, true))
	file, err := c.CreateFileInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	_, err = c.DecideFileInvitation(ctx, b.Token, file.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	survivor, err := c.CreateFileInvitation(ctx, p.Token, a.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)

	// Force the private directory write to fail without relying on file permissions.
	badPath := filepath.Join(t.TempDir(), "missing", "directory.json")
	s.mu.Lock()
	path := s.path
	s.path = badPath
	s.mu.Unlock()
	err = c.RemoveDevice(ctx, a.Token, b.Snapshot.DeviceID)
	s.mu.Lock()
	s.path = path
	s.mu.Unlock()
	expectViewError(t, ErrService, err)
	if grant, err := c.DesktopInvitation(ctx, b.Token, control.ID); err != nil || !grant.Admitted {
		t.Fatal("a failed commit ended control", err)
	}
	if grant, err := c.ViewSharing(ctx, p.Token, view.ID); err != nil || !grant.Sharing {
		t.Fatal("a failed commit ended sharing", err)
	}
	if f, err := c.FileInvitation(ctx, b.Token, file.ID); err != nil || f.State != ViewAccepted {
		t.Fatal("a failed commit ended file consent", err)
	}

	expectViewError(t, nil, c.RemoveDevice(ctx, a.Token, b.Snapshot.DeviceID))
	// Check before any later pair request could lazily reap stale grants.
	s.mu.RLock()
	onlySurvivor := len(s.viewInvites) == 1 && s.viewInvites[survivor.ID] != nil
	s.mu.RUnlock()
	if !onlySurvivor {
		t.Fatal("successful removal did not synchronously retire exactly the victim's grants")
	}
	_, err = c.DesktopInvitation(ctx, b.Token, control.ID)
	expectViewError(t, ErrSession, err)
	_, err = c.DesktopInvitation(ctx, a.Token, control.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = c.ViewSharing(ctx, p.Token, view.ID)
	expectViewError(t, ErrViewUnavailable, err)
	_, err = c.FileInvitation(ctx, a.Token, file.ID)
	expectViewError(t, ErrFileUnavailable, err)
	_, err = c.FileInvitation(ctx, p.Token, survivor.ID)
	expectViewError(t, nil, err)
	// A shallow mutation on the failed save would cause the retry to skip
	// writing the on-disk revocation, despite the correct in-memory state.
	disk, err := readDirectory(path)
	expectViewError(t, nil, err)
	for _, d := range disk.Users["alice"].Devices {
		if (d.ID == b.Snapshot.DeviceID) != (d.Login == nil) {
			t.Fatal("retry did not persist exactly the requested revocation")
		}
	}
}

func TestLoginRejectsStaleIndexAndReapsExpiry(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	install := NewSecret()
	stale := testLogin(t, c, "alice", install, "PC")
	key := sha256.Sum256([]byte(stale.Token))
	s.mu.RLock()
	old := s.sessions[key]
	s.mu.RUnlock()
	fresh := testLogin(t, c, "alice", install, "PC")
	// Even if a stale work item leaves its session entry behind, a logout
	// using that entry may not revoke the new login under the same stable ID.
	s.mu.Lock()
	s.sessions[key] = old
	s.mu.Unlock()
	expectViewError(t, ErrSession, c.Logout(ctx, stale.Token))
	_, err := c.Devices(ctx, fresh.Token)
	expectViewError(t, nil, err)
	advance(tokenLifetime)
	_, err = c.Devices(ctx, fresh.Token)
	expectViewError(t, ErrSession, err)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.byDevice) != 0 || len(s.sessions) != 0 {
		t.Fatal("expired or superseded login left a live index")
	}
}
