package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

type revocationDirectory struct {
	accountAPI
	devices func(context.Context, string) (account.Snapshot, error)
}

func (a revocationDirectory) Devices(ctx context.Context, token string) (account.Snapshot, error) {
	return a.devices(ctx, token)
}

func TestAccountRevocationSurvivesRefreshPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(fixtureUIQueue, 4)
		record := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Hour)}
		vault := &receiveFixtureVault{record: record}
		var calls int
		api := revocationDirectory{devices: func(context.Context, string) (account.Snapshot, error) {
			calls++
			if calls == 1 {
				return account.Snapshot{}, account.ErrSession
			}
			return account.Snapshot{}, account.ErrService
		}}
		c := &accountController{ctx: ctx, api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
		c.useAccount(record.Token, record.ExpiresAt, account.Snapshot{Username: record.Username, DeviceID: record.DeviceID})
		time.Sleep(account.HeartbeatPeriod)
		synctest.Wait()
		if len(q) != 1 {
			t.Fatal("expected a queued directory rejection")
		}
		// The user refreshes before the UI has applied the heartbeat. This
		// pauses polling, and the new request fails while the PC is offline.
		c.refresh()
		synctest.Wait()
		if len(q) != 2 || !c.page.Busy {
			t.Fatal("refresh did not race the queued rejection")
		}
		for len(q) > 0 {
			(<-q)()
		}
		if c.token != "" || !vault.cleared || c.pollCancel != nil || c.page.Busy || c.page.Message != account.ErrSession.Error() {
			t.Fatal("pausing the heartbeat discarded a confirmed revocation")
		}
	})
}

func TestAccountRevocationRechecksRestoreAfterSuspension(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(fixtureUIQueue, 4)
		record := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Hour)}
		vault := &receiveFixtureVault{record: record}
		var calls int
		api := revocationDirectory{devices: func(context.Context, string) (account.Snapshot, error) {
			calls++
			switch calls {
			case 1:
				return account.Snapshot{Username: record.Username, DeviceID: record.DeviceID}, nil
			case 2:
				return account.Snapshot{}, account.ErrService
			default:
				return account.Snapshot{}, account.ErrSession
			}
		}}
		c := &accountController{ctx: ctx, api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
		step := func() {
			t.Helper()
			synctest.Wait()
			if len(q) != 1 {
				t.Fatalf("restore callbacks = %d, want one", len(q))
			}
			(<-q)()
			if c.token != "" || c.page.Username != "" || c.pollCancel != nil {
				t.Fatal("the pre-suspension response silently restored a removed device")
			}
		}
		c.restoreAccount()
		synctest.Wait()
		// Simulate suspension after the server replied but before the
		// queued UI callback could enable receiving. Removal happens away.
		time.Sleep(2 * account.HeartbeatPeriod)
		step()
		step()
		if vault.cleared || c.cancelRestore == nil {
			t.Fatal("a transient outage lost the login rather than retrying")
		}
		time.Sleep(account.HeartbeatPeriod)
		step()
		if !vault.cleared || c.cancelRestore != nil || calls != 3 || c.page.Message != account.ErrSession.Error() {
			t.Fatal("the same client failed to retire the saved login on reconnect")
		}
	})
}

func TestAccountIdleHeartbeatRevocationAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(fixtureUIQueue, 16)
		record := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Hour)}
		vault := &receiveFixtureVault{record: record}
		snapshot := account.Snapshot{Username: record.Username, DeviceID: record.DeviceID, Devices: []account.Device{{ID: record.DeviceID, Name: "Idle"}}}
		var calls int
		failures := []error{
			account.ErrService, nil, // restore and retry
			context.DeadlineExceeded, account.ErrBusy, account.ErrPolicyBlocked, account.ErrService, nil,
			account.ErrSession,
		}
		api := revocationDirectory{devices: func(_ context.Context, token string) (account.Snapshot, error) {
			if token != record.Token {
				t.Error("unexpected token on retry")
			}
			calls++
			if calls > len(failures) {
				t.Error("unexpected heartbeat")
				return account.Snapshot{}, account.ErrSession
			}
			if failure := failures[calls-1]; failure != nil {
				return account.Snapshot{}, failure
			}
			return snapshot, nil
		}}
		c := &accountController{ctx: ctx, api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
		step := func() {
			t.Helper()
			synctest.Wait()
			if len(q) != 1 {
				t.Fatalf("directory callbacks = %d, want one", len(q))
			}
			(<-q)()
		}
		c.restoreAccount()
		step()
		if vault.cleared || c.token != "" || c.cancelRestore == nil {
			t.Fatal("network failure either authenticated or discarded an unverified record")
		}
		time.Sleep(account.HeartbeatPeriod)
		step()
		if c.token != record.Token || c.page.Username != record.Username || c.cancelRestore != nil || c.pollCancel == nil {
			t.Fatal("the next successful retry did not restore the original login")
		}
		for _, failure := range failures[2 : len(failures)-1] {
			time.Sleep(account.HeartbeatPeriod)
			step()
			if vault.cleared || c.token != record.Token || c.pollCancel == nil || len(c.page.Devices) != 1 ||
				c.expiresAt != record.ExpiresAt || (c.page.Message == "") != (failure == nil) {
				t.Fatal("a recoverable heartbeat changed the login or did not recover", failure)
			}
		}
		time.Sleep(account.HeartbeatPeriod)
		step()
		if c.token != "" || c.pollCancel != nil || !vault.cleared || c.page.Username != "" {
			t.Fatal("an idle, non-receiving client ignored revocation")
		}
		final := calls
		time.Sleep(2 * account.HeartbeatPeriod)
		synctest.Wait()
		if calls != final || len(q) != 0 {
			t.Fatal("heartbeat continued after revocation")
		}
	})
}

func TestAccountExpiryCancelsStalledHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(fixtureUIQueue, 4)
		record := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(account.HeartbeatPeriod + time.Second)}
		vault := &receiveFixtureVault{record: record}
		var started, canceled bool
		api := revocationDirectory{devices: func(query context.Context, _ string) (account.Snapshot, error) {
			started = true
			<-query.Done()
			canceled = true
			return account.Snapshot{}, query.Err()
		}}
		c := &accountController{ctx: ctx, api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
		c.useAccount(record.Token, record.ExpiresAt, account.Snapshot{Username: record.Username, DeviceID: record.DeviceID})
		time.Sleep(account.HeartbeatPeriod)
		synctest.Wait()
		if !started || canceled || vault.cleared || len(q) != 0 {
			t.Fatal("heartbeat was not pending before absolute expiry")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !canceled || len(q) != 1 {
			t.Fatal("stalled heartbeat outlived the login")
		}
		(<-q)()
		if c.token != "" || !vault.cleared {
			t.Fatal("absolute expiry left an active login")
		}
	})
}

func TestAccountStalledRestoreDistinguishesExpiryFromCancel(t *testing.T) {
	for _, expire := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			q := make(fixtureUIQueue, 2)
			record := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Second)}
			vault := &receiveFixtureVault{record: record}
			var stopped bool
			api := revocationDirectory{devices: func(ctx context.Context, _ string) (account.Snapshot, error) {
				<-ctx.Done()
				stopped = true
				return account.Snapshot{}, ctx.Err()
			}}
			c := &accountController{ctx: t.Context(), api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
			c.restoreAccount()
			synctest.Wait()
			if stopped || len(q) != 0 || c.token != "" || vault.cleared {
				t.Fatal("restore did not wait for verification")
			}
			if expire {
				time.Sleep(time.Second)
			} else {
				c.stopRestore()
			}
			synctest.Wait()
			if !stopped {
				c.stopRestore()
				t.Fatal("a stalled restore outlived its deadline or cancellation")
			}
			for len(q) > 0 {
				(<-q)()
			}
			if vault.cleared != expire || c.cancelRestore != nil || c.token != "" || (c.page.Message == account.ErrSession.Error()) != expire {
				t.Fatalf("restore confused cancellation with absolute expiry (expire=%v)", expire)
			}
		})
	}
}

func TestAccountStaleRevocationDoesNotClearReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(fixtureUIQueue, 4)
		old := accountsession.Record{Username: "fixture", DeviceID: "123456789", Token: account.NewSecret(), ExpiresAt: time.Now().Add(time.Hour)}
		fresh := old
		fresh.Token = account.NewSecret()
		snap := account.Snapshot{Username: old.Username, DeviceID: old.DeviceID}
		vault := &receiveFixtureVault{record: old}
		api := revocationDirectory{devices: func(context.Context, string) (account.Snapshot, error) {
			return account.Snapshot{}, account.ErrSession
		}}
		c := &accountController{ctx: ctx, api: api, page: &desktopui.AccountPage{}, update: q.post, vault: vault}
		c.restoreAccount()
		synctest.Wait()
		if len(q) != 1 {
			t.Fatalf("rejected restore callbacks = %d, want one", len(q))
		}
		rejectedRestore := <-q
		c.useAccount(old.Token, old.ExpiresAt, snap)
		time.Sleep(account.HeartbeatPeriod)
		synctest.Wait()
		if len(q) != 1 {
			t.Fatalf("rejected heartbeat callbacks = %d, want one", len(q))
		}
		rejectedHeartbeat := <-q
		vault.record = fresh
		c.useAccount(fresh.Token, fresh.ExpiresAt, snap)
		rejectedRestore()
		rejectedHeartbeat()
		if c.token != fresh.Token || vault.cleared || c.pollCancel == nil || c.page.Message != "" {
			t.Fatal("stale rejection logged out the replacement")
		}

		// A valid response for a different identity is not a transport
		// failure. Never transfer a live login to its directory.
		snap.DeviceID = "987654321"
		c.acceptSnapshot(snap, nil)
		if c.token != "" || !vault.cleared || c.page.Username != "" || c.pollCancel != nil {
			t.Fatal("identity mismatch retained active authority")
		}
	})
}

type revocationFailingVault struct {
	accountVault
	clear func(string) error
}

func (v revocationFailingVault) ClearIfToken(token string) error { return v.clear(token) }

func TestAccountRevocationStopsBeforeVaultFailure(t *testing.T) {
	app := &desktopui.App{}
	app.Account.Username = "fixture"
	login := desktopLogin{token: account.NewSecret(), deviceID: "123456789"}
	poll, stopPoll := context.WithCancel(t.Context())
	defer stopPoll()
	window, stopWindow := context.WithCancel(t.Context())
	defer stopWindow()
	d := &accountDesktopController{ctx: t.Context(), app: app, login: login, window: &desktopWindowRun{cancel: stopWindow}}
	c := &accountController{ctx: t.Context(), token: login.token, deviceID: login.deviceID, page: &app.Account, desktop: d, pollCancel: stopPoll}
	cleared := false
	c.vault = revocationFailingVault{clear: func(token string) error {
		if token != login.token || c.token != "" || app.Account.Username != "" || d.login != (desktopLogin{}) ||
			window.Err() == nil || poll.Err() == nil {
			t.Fatal("local authority was still active when protected storage was accessed")
		}
		cleared = true
		return errors.New("fixture: protected storage unavailable")
	}}
	c.acceptSnapshot(account.Snapshot{}, account.ErrSession)
	if !cleared || c.page.Message == "" || c.page.Message == account.ErrSession.Error() ||
		d.window != nil || c.pollCancel != nil || c.token != "" || app.Account.Desktop.Guest.Enabled {
		t.Fatal("storage failure hid the warning or restored revoked authority")
	}
}

func TestAccountRemovalEndsBothLiveDesktopGrants(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	_, api, viewer, host, _ := setupDesktopAppFixture(t)
	ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
	defer stop()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	vk, err := account.NewViewKey()
	check(err)
	hk, err := account.NewViewKey()
	check(err)
	check(api.SetDesktopReceiver(ctx, host.Token, account.DesktopTrusted))
	inv, err := api.CreateDesktopInvitation(ctx, viewer.Token, host.Snapshot.DeviceID, vk)
	check(err)
	_, err = api.DecideDesktopInvitation(ctx, host.Token, inv.ID, true, hk)
	check(err)
	check(api.PublishDesktopSignal(ctx, viewer.Token, inv.ID, account.ViewOffer, "Zg"))
	check(api.PublishDesktopSignal(ctx, host.Token, inv.ID, account.ViewAnswer, "YQ"))
	grant, err := api.AdmitDesktopInvitation(ctx, host.Token, inv.ID)
	check(err)

	// Hold both real grant watchers open without a media transport, screen
	// capture or input. Only broker revocation may end either bridge.
	entered := make(chan struct{}, 2)
	ended := make(chan error, 2)
	for _, token := range []string{viewer.Token, host.Token} {
		go func() {
			ended <- useDesktopGrant(ctx, api, token, grant, &nat.DesktopPeer{}, func(link context.Context, _ account.DesktopInvitation) error {
				entered <- struct{}{}
				<-link.Done()
				return link.Err()
			})
		}()
	}
	for range 2 {
		awaitDesktopFixture(t, ctx, entered, "initial grant")
	}
	check(api.RemoveDevice(ctx, host.Token, viewer.Snapshot.DeviceID))
	for range 2 {
		if err := awaitDesktopFixture(t, ctx, ended, "grant cancellation"); !errors.Is(err, errDesktopRevoked) {
			t.Fatal("grant was not canceled by remote revocation", err)
		}
	}
	_, err = api.Devices(ctx, host.Token)
	check(err)
	_, err = api.Devices(ctx, viewer.Token)
	if !errors.Is(err, account.ErrSession) {
		t.Fatal("removed viewer still authenticated", err)
	}
}
