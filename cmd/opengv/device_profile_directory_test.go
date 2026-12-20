package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

const (
	profileSelf = "123456789"
	profilePeer = "234567891"
)

// Two actual clients, the broker's HTTP routes and the retained Windows UI.
// Only the inventory probe is synthetic. No local identity or receiver needed.
func TestDeviceProfileDirectoryLoopback(t *testing.T) {
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const user = "profilefixture"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	var reports, changes, collects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/device/profile":
			reports.Add(1)
		case "/v1/device/profile/sharing":
			changes.Add(1)
		case "/v1/devices", "/v1/login":
		default:
			t.Errorf("unexpected directory operation: %s", r.URL.Path)
		}
		db.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	login := func(name string, auto bool) (*desktopui.App, *accountController, fixtureUIQueue) {
		t.Helper()
		api, err := account.NewClient(srv.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		app := &desktopui.App{}
		q := make(fixtureUIQueue, 16)
		s := &deviceProfileShare{page: &app.Account, post: q.post, api: api, autoShare: auto,
			collect: func(context.Context) account.DeviceProfile {
				collects.Add(1)
				return sampleDeviceProfile()
			}}
		c := &accountController{ctx: t.Context(), page: s.page, api: api, profile: s, update: q.post,
			deviceName: name, installation: func() (string, error) { return account.NewSecret(), nil }}
		t.Cleanup(func() {
			c.pausePoll()
			s.setTarget(nil)
			c.authWorkers.Wait()
			s.workers.Wait()
		})
		c.bind()
		c.login(user, password)
		q.until(t, func() bool { return !c.page.Busy && !c.page.Profile.Busy })
		if c.page.Username != user || c.page.Profile.OnSetShared == nil || c.page.Profile.Shared {
			t.Fatal("missing or non-private default switch")
		}
		return app, c, q
	}
	sender, owner, ownerQ := login("Sender", true)
	viewer, peer, peerQ := login("Reader", false)
	if !viewer.SelectAccountDevice(owner.deviceID) {
		t.Fatal("missing sender row")
	}
	detail := newControllerWindow(t, viewer.View, 920, 680)
	journeyClick(t, detail, "设备选项")
	journeyClick(t, detail, "设备信息")
	report := sampleDeviceProfile()
	if detail.HasText(report.CPU) || !detail.HasText("暂无设备资料") || reports.Load() != 1 || collects.Load() != 1 || changes.Load() != 0 {
		t.Fatal("an automatic diagnostic report enabled sharing or opening detail queried inventory")
	}
	settings := newControllerWindow(t, sender.View, 920, 680)
	journeyClick(t, settings, "账户")
	flip := func(on bool) {
		t.Helper()
		const label = "向同账号共享设备信息"
		sw, ok := settings.AccessByRole(ui.RoleSwitch, label)
		if !ok || sw.Disabled || sw.Checked == on || sw.Offscreen {
			t.Fatalf("unexpected switch before change: %+v", sw)
		}
		stale := owner.page.Profile.OnSetShared
		settings.ClickAt(sw.Bounds.Center())
		stale(on) // a duplicate before the response
		if !owner.page.Profile.SharingBusy || owner.page.Busy || owner.page.Profile.Shared == on {
			t.Fatal("optimistic consent, duplicate or blocking account operation")
		}
		ownerQ.until(t, func() bool { return !owner.page.Profile.SharingBusy })
		stale(!on) // stale callback after the response
		settings.publish()
		sw, ok = settings.AccessByRole(ui.RoleSwitch, label)
		if !ok || sw.Checked != on || sw.Disabled || owner.page.Profile.SharingStatus != "" {
			t.Fatalf("switch not confirmed: %+v, %s", sw, owner.page.Profile.SharingStatus)
		}
		peer.refresh()
		peerQ.until(t, func() bool { return !peer.page.Busy })
		detail.publish()
	}
	flip(true)
	for _, text := range []string{report.CPU, report.GPU, report.Motherboard, report.OSVersion, "8 GiB", "虚拟机"} {
		if !detail.HasText(text) {
			t.Fatalf("missing %q on live device card: %q", text, detail.Texts())
		}
	}
	if detail.HasText(report.UUID) || detail.HasText(report.NICMAC) || detail.HasText("127.0.0.1") || peer.page.Profile.Shared {
		t.Fatal("diagnostics or sender's toggle leaked into the viewer")
	}
	flip(false)
	if detail.HasText(report.CPU) || detail.HasText(report.GPU) || !detail.HasText("暂无设备资料") {
		t.Fatal("open device card retained the withdrawn profile")
	}
	journeyClick(t, settings, "手动更新设备信息")
	ownerQ.until(t, func() bool { return !owner.page.Profile.Busy })
	peer.refresh()
	peerQ.until(t, func() bool { return !peer.page.Busy })
	detail.publish()
	if !detail.HasText("暂无设备资料") || reports.Load() != 2 || collects.Load() != 2 || changes.Load() != 2 {
		t.Fatal("unexpected probe, duplicate switch or report reopened sharing")
	}
}

type profileChangeFixture struct {
	profileReporter // reports must never run as a side effect of the switch
	changes         []account.ProfileSharing
	token           string
	err             error
}

func (f *profileChangeFixture) SetDeviceProfileSharing(_ context.Context, token string, change account.ProfileSharing) (account.ProfileSharing, error) {
	f.changes = append(f.changes, change)
	f.token = token
	change.Revision++
	return change, f.err
}

func TestDeviceProfileSharingAcknowledgement(t *testing.T) {
	p := &desktopui.AccountPage{Username: "alice", Message: "unrelated"}
	q := make(fixtureUIQueue, 8)
	api := &profileChangeFixture{err: account.ErrService}
	s := &deviceProfileShare{page: p, post: q.post, api: api}
	login := &profileTarget{ctx: t.Context(), token: account.NewSecret(), expires: time.Now().Add(time.Hour)}
	s.setTarget(login)
	defer s.setTarget(nil)
	on := account.ProfileSharing{Enabled: true, Revision: 1}
	off := account.ProfileSharing{Revision: 2}
	s.syncSharing(account.NewSecret(), &on)
	if p.Profile.OnSetShared != nil {
		t.Fatal("directory from another login installed a switch")
	}
	s.syncSharing(login.token, &on)
	withdraw := p.Profile.OnSetShared
	p.Busy = true
	withdraw(false)
	p.Busy, p.Profile.Busy = false, true
	withdraw(false) // a diagnostic upload must not prevent withdrawal
	s.workers.Wait()
	if len(q) != 1 || len(api.changes) != 1 || api.changes[0] != (account.ProfileSharing{Revision: 1}) || api.token != login.token {
		t.Fatal("wrong visibility request")
	}
	s.syncSharing(login.token, &on)
	if !p.Profile.SharingBusy || !p.Profile.Shared {
		t.Fatal("an older poll completed a pending withdrawal")
	}
	(<-q)()
	s.syncSharing(login.token, &on)
	if !p.Profile.Shared || !p.Profile.Busy || p.Profile.SharingBusy || !strings.Contains(p.Profile.SharingStatus, "未确认") {
		t.Fatal("failed withdrawal looked confirmed or interrupted reporting")
	}
	api.err = nil
	withdraw(false)
	s.workers.Wait()
	q.until(t, func() bool { return !p.Profile.SharingBusy })
	s.syncSharing(login.token, &on) // stale directory arrives after the PUT
	withdraw(false)
	p.Profile.OnSetShared(true) // cannot enable until the current report completes
	s.workers.Wait()
	if len(api.changes) != 2 || p.Profile.Shared || p.Profile.SharingStatus != "" || len(q) != 0 {
		t.Fatal("old state resurrected the switch")
	}
	p.Profile.Busy = false
	enable := p.Profile.OnSetShared
	enable(true)
	s.workers.Wait()
	if len(q) != 1 || api.changes[2] != (account.ProfileSharing{Enabled: true, Revision: off.Revision}) {
		t.Fatal("missing enable for the current revision")
	}
	next := &profileTarget{ctx: t.Context(), token: account.NewSecret(), expires: login.expires}
	s.setTarget(next)
	s.syncSharing(next.token, &account.ProfileSharing{})
	enable(true)
	(<-q)() // queued success for the previous target
	s.workers.Wait()
	if len(api.changes) != 3 || p.Profile.Shared || p.Profile.SharingBusy || p.Profile.SharingStatus != "" || p.Message != "unrelated" {
		t.Fatal("a stale click or acknowledgement changed the next login")
	}
	s.syncSharing(next.token, nil) // legacy service
	if p.Profile.OnSetShared != nil || p.Profile.OnShare == nil {
		t.Fatal("legacy service did not retain just the diagnostic controls")
	}
}

func TestDeviceProfileSharingDirectoryScope(t *testing.T) {
	_, c, api, _ := profileDirectoryFixture(t)
	rows := api.next.Devices
	rows[0].Profile = &account.SharedDeviceProfile{CPU: "local"}
	rows[1].Profile = &account.SharedDeviceProfile{CPU: "remote"}
	api.next.ProfileSharing = &account.ProfileSharing{}
	c.showSnapshot(api.next)
	if c.page.Devices[0].Profile.CPU != "" || c.page.Devices[1].Profile.CPU != "remote" {
		t.Fatal("expected only the other device's shared summary")
	}
	for _, tc := range []string{"legacy", "logged out", "expired", "missing self", "other username"} {
		snap := api.next
		switch tc {
		case "legacy":
			snap.ProfileSharing = nil
		case "logged out":
			c.token = ""
		case "expired":
			c.expiresAt = time.Now().Add(-time.Second)
		case "missing self":
			snap.DeviceID = "345678912"
		case "other username":
			snap.Username = "bob"
		}
		c.showSnapshot(snap)
		if c.page.Devices[1].Profile != (desktopui.DeviceProfile{}) {
			t.Fatalf("%s: projected a profile without a matching login", tc)
		}
		c.token, c.expiresAt = account.NewSecret(), time.Now().Add(time.Hour)
	}
}

// Keep the directory, all identity changes and UI publications in memory.
type profileDirectoryAPI struct {
	accountAPI
	next                            account.Snapshot
	listErr, removeErr              error
	lists, removals                 int
	listToken, removeToken, removed string
}

func (api *profileDirectoryAPI) Devices(_ context.Context, token string) (account.Snapshot, error) {
	api.lists++
	api.listToken = token
	return api.next, api.listErr
}

func (api *profileDirectoryAPI) RemoveDevice(_ context.Context, token, id string) error {
	api.removals++
	api.removeToken, api.removed = token, id
	return api.removeErr
}

func profileDirectoryFixture(t *testing.T) (*desktopui.App, *accountController, *profileDirectoryAPI, fixtureUIQueue) {
	t.Helper()
	app := new(desktopui.App)
	q := make(fixtureUIQueue, 8)
	api := &profileDirectoryAPI{next: account.Snapshot{
		Username: "alice", DeviceID: profileSelf,
		Devices: []account.Device{{ID: profileSelf, Name: "Local", Online: true}, {ID: profilePeer, Name: "Remote"}},
	}}
	c := &accountController{
		ctx: t.Context(), api: api, page: &app.Account, update: q.post,
		token: account.NewSecret(), deviceID: profileSelf, expiresAt: time.Now().Add(time.Hour),
	}
	t.Cleanup(func() { c.pausePoll(); c.authWorkers.Wait() })
	c.bind()
	c.showSnapshot(api.next)
	if !app.SelectAccountDevice(profilePeer) {
		t.Fatal("peer not projected")
	}
	return app, c, api, q
}

type sharedProfileFixture struct{ report *account.DeviceProfile }

func (f sharedProfileFixture) SharedProfile() *account.DeviceProfile { return f.report }

func TestDeviceProfileDirectoryAllowlist(t *testing.T) {
	p := sampleDeviceProfile()
	want := desktopui.DeviceProfile{
		Type: p.Type, OS: p.OS, OSVersion: p.OSVersion, Motherboard: p.Motherboard,
		CPU: p.CPU, GPU: p.GPU, MemoryMiB: p.MemoryMiB,
	}
	source := sharedProfileFixture{&p}
	view := directoryProfile(source)
	p = account.DeviceProfile{NICMAC: p.NICMAC, UUID: p.UUID}
	if view != want {
		t.Fatalf("missing or unexpected display fields: %+v", view)
	}
	for _, row := range []sharedProfileRow{nil, sharedProfileFixture{}, source} {
		if directoryProfile(row) != (desktopui.DeviceProfile{}) {
			t.Fatal("unshared data or an identifier-only report became a visible profile")
		}
	}
}

func TestDeviceProfileDirectoryPolicyBlocked(t *testing.T) {
	app, c, _, _ := profileDirectoryFixture(t)
	report := sampleDeviceProfile()
	c.page.Devices[1].Profile = directoryProfile(sharedProfileFixture{&report})
	w := newControllerWindow(t, app.View, 920, 680)
	journeyClick(t, w, "设备选项")
	journeyClick(t, w, "设备信息")
	if !w.HasText(report.CPU) || !w.HasText(report.GPU) || w.HasText(report.NICMAC) || w.HasText(report.UUID) {
		t.Fatal("expected only the remote hardware summary")
	}
	c.acceptSnapshot(account.Snapshot{}, account.ErrPolicyBlocked)
	w.publish()
	if w.HasText(report.CPU) || w.HasText(report.GPU) || !w.HasText("暂无设备资料") ||
		len(c.page.Devices) != 2 || c.page.Devices[1].Profile != (desktopui.DeviceProfile{}) {
		t.Fatal("policy denial should discard the profile, not the directory")
	}
}

func TestDeviceProfileDirectoryDelete(t *testing.T) {
	for _, tc := range []struct {
		name, notice       string
		removeErr, listErr error
	}{
		{"offline", "远端登录已撤销", nil, nil},
		{"removed but refresh failed", "但列表刷新失败", nil, account.ErrService},
		{"rejected", "请刷新列表后重试", account.ErrBusy, nil},
		{"lost acknowledgement", "未能确认设备", account.ErrService, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, c, api, q := profileDirectoryFixture(t)
			api.next.Devices = api.next.Devices[:1]
			api.removeErr, api.listErr = tc.removeErr, tc.listErr
			detail := app.Nav
			w := newControllerWindow(t, app.View, 920, 680)
			journeyClick(t, w, "设备选项")
			journeyClick(t, w, "删除设备")
			if c.page.Busy || !w.HasText("强制退出当前账号") {
				t.Fatal("expected confirmation before sending")
			}
			journeyClick(t, w, "确认删除")
			c.page.OnRemove(profilePeer)
			c.page.OnRefresh()
			if !c.page.Busy || app.Nav != detail || !w.HasText("正在删除设备") {
				t.Fatal("should await server acknowledgement on the detail")
			}
			q.until(t, func() bool { return !c.page.Busy })
			w.publish()
			c.authWorkers.Wait()
			if api.removals != 1 || api.removeToken != c.token || api.removed != profilePeer || !w.HasText(tc.notice) {
				t.Fatalf("wrong target, duplicate request or missing result: %q", w.Texts())
			}
			if tc.removeErr != nil {
				if api.lists != 0 || app.Nav != detail || len(c.page.Devices) != 2 || !w.HasText(tc.removeErr.Error()) {
					t.Fatal("rejected removal discarded the peer or hid the reason")
				}
			} else if api.lists != 1 || api.listToken != c.token || app.Nav != desktopui.NavDevices ||
				len(c.page.Devices) != 1 || !c.page.Devices[0].Current || app.SelectAccountDevice(profilePeer) {
				t.Fatal("confirmed removal left the peer accessible")
			}
		})
	}
}

func TestDeviceProfileDirectoryReplacementAfterRemoval(t *testing.T) {
	_, c, api, q := profileDirectoryFixture(t)
	// Immediately after a successful DELETE, the peer may sign in again
	// with a new session under its original stable device ID.
	api.next.Devices[1].Name = "Signed in again"
	c.page.OnRemove(profilePeer)
	q.until(t, func() bool { return !c.page.Busy })
	c.authWorkers.Wait()
	if api.removals != 1 || api.lists != 1 || len(c.page.Devices) != 2 ||
		c.page.Devices[1].Name != "Signed in again" || !strings.Contains(c.page.Message, "可能已重新登录") {
		t.Fatal("new sign-in was hidden, removed again or reported as logged out")
	}
}

func TestDeviceProfileDirectoryRemovalGuards(t *testing.T) {
	_, c, api, q := profileDirectoryFixture(t)
	c.page.Devices = append(c.page.Devices, desktopui.AccountDevice{ID: "invalid"})
	for _, id := range []string{profileSelf, "999999999", "invalid", ""} {
		c.page.OnRemove(id)
	}
	c.page.Devices[0].Current = false // never act on a directory without the original local identity
	c.page.OnRemove(profileSelf)
	c.page.OnRemove(profilePeer)
	c.page.Devices[1].Current = true
	c.page.OnRemove(profilePeer)
	c.authWorkers.Wait()
	if c.page.Busy || api.removals != 0 || len(q) != 0 {
		t.Fatal("controller submitted a local, missing or malformed target")
	}
}

func TestDeviceProfileDirectoryStaleResults(t *testing.T) {
	for _, op := range []string{"refresh", "delete"} {
		for _, change := range []string{"session", "account", "self"} {
			t.Run(op+"/"+change, func(t *testing.T) {
				_, c, api, q := profileDirectoryFixture(t)
				token := c.token
				api.next.Devices = api.next.Devices[:1]
				if op == "refresh" {
					c.page.OnRefresh()
				} else {
					c.page.OnRemove(profilePeer)
				}
				c.authWorkers.Wait()
				if len(q) != 1 || api.listToken != token {
					t.Fatal("missing original directory request")
				}
				switch change {
				case "session":
					c.token = account.NewSecret()
				case "account":
					c.page.SetDirectory("bob", c.page.Devices)
				case "self":
					c.deviceID = "987654321"
				}
				c.page.Message = "new request"
				(<-q)()
				if !c.page.Busy || c.page.Message != "new request" || len(c.page.Devices) != 2 || c.pollCancel != nil {
					t.Fatal("late publication changed the new login")
				}
			})
		}
	}
}

func TestDeviceProfileDirectoryRefresh(t *testing.T) {
	app, c, api, q := profileDirectoryFixture(t)
	report := sampleDeviceProfile()
	c.page.Devices[1].Profile = directoryProfile(sharedProfileFixture{&report})
	w := newControllerWindow(t, app.View, 920, 680)
	api.listErr = account.ErrService
	refresh := func() {
		t.Helper()
		journeyClick(t, w, "设备选项")
		journeyClick(t, w, "刷新")
		if !c.page.Busy || !w.HasText("正在刷新设备列表") {
			t.Fatal("missing refresh feedback")
		}
		q.until(t, func() bool { return !c.page.Busy })
		w.publish()
	}
	refresh()
	if !w.HasText("设备状态可能已过期") || !strings.Contains(c.page.Message, api.listErr.Error()) || !w.HasText("Remote") {
		t.Fatal("lost the selection or error on failed refresh")
	}
	api.listErr = nil
	api.next.Devices[1].Name = "Updated"
	refresh()
	if !w.HasText("Updated") || c.page.Message != "" || api.lists != 2 || api.removals != 0 ||
		c.page.Devices[1].Profile != (desktopui.DeviceProfile{}) {
		t.Fatal("refresh did not replace the selected peer, remove a withdrawn profile and clear the error")
	}
	journeyClick(t, w, "设备选项")
	journeyClick(t, w, "设备信息")
	if !w.HasText("未共享") || w.HasText(report.CPU) || w.HasText(report.NICMAC) || w.HasText(report.UUID) || c.page.Profile.Busy {
		t.Fatal("device info reused a previous report or started local sharing")
	}
}
