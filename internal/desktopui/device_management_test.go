package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

const (
	directorySelf  = "123456789"
	directoryFirst = "234567891"
	directoryOther = "345678912"
)

func directoryFixture(t *testing.T) *App {
	t.Helper()
	a := &App{Self: Device{Name: "This PC", Res: "local resolution", Addr: "local address"}}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: directorySelf, Name: "This PC", Current: true, Online: true, Profile: DeviceProfile{CPU: "local CPU"}},
		{ID: directoryFirst, Name: "Studio"},
		{ID: directoryOther, Name: "Studio", Online: true, Profile: DeviceProfile{GPU: "other GPU"}},
	})
	if !a.SelectAccountDevice(directoryFirst) {
		t.Fatal("missing fixture peer")
	}
	a.Account.OnRefresh = func() { t.Fatal("unexpected account refresh") }
	a.Account.OnRemove = func(string) { t.Fatal("unexpected removal") }
	a.Account.Profile.OnShare = func() { t.Fatal("reading a peer shared local information") }
	return a
}

func TestDirectoryDeviceDeleteOffline(t *testing.T) {
	a := directoryFixture(t)
	p := &a.Account
	calls := 0
	p.OnRemove = func(id string) {
		if id != directoryFirst {
			t.Fatalf("wrong target %q", id)
		}
		calls++
		p.Busy = true
	}
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	w.Frame()
	open := func() {
		t.Helper()
		accountClick(t, w, "设备选项")
		accountClick(t, w, "删除设备")
		for _, text := range []string{"确认删除这台设备", "Studio", "234 567 891", "当前账号：alice", "强制退出当前账号", "若设备离线"} {
			if !w.HasText(text) {
				t.Fatalf("missing %q: %q", text, w.Texts())
			}
		}
		if p.removal == nil || p.removal.peer.id != directoryFirst || a.deviceMenuOpen || calls != 0 {
			t.Fatal("opening confirmation submitted the operation, lost the target or left the menu open")
		}
		if b, ok := w.AccessByRole(ui.RoleButton, "确认删除"); !ok || b.Offscreen || b.Focused || b.Disabled {
			t.Fatalf("destructive action should be visible but not focused: %+v", b)
		}
	}
	open()
	old := p.removal
	accountClick(t, w, "取消")
	if p.removal != nil || a.Nav != navDevice {
		t.Fatal("cancel did not retain the detail")
	}
	open()
	w.Key(0, ui.KeyEscape)
	if p.removal != nil {
		t.Fatal("escape left deletion armed")
	}
	open()
	current := p.removal
	a.confirmDeviceRemoval(old)
	if p.removal != current || calls != 0 {
		t.Fatal("old confirmation consumed the new prompt")
	}
	// A heartbeat can reorder peers without changing this target.
	p.SetDirectory(p.Username, []AccountDevice{p.Devices[0], p.Devices[2], p.Devices[1]})
	w.refresh()
	accountClick(t, w, "确认删除")
	a.confirmDeviceRemoval(current)
	if calls != 1 || p.removal != nil || !p.Busy || a.Nav != navDevice || !w.HasText("正在更新设备列表") {
		t.Fatal("confirmation repeated or navigated before service acknowledgement")
	}
	accountClick(t, w, "设备选项")
	for _, label := range []string{"刷新", "删除设备"} {
		if b, ok := w.AccessByRole(ui.RoleButton, label); !ok || !b.Disabled {
			t.Fatalf("%s not disabled while request is in flight", label)
		}
	}
	p.Busy, p.Message = false, "删除失败，请刷新列表后重试。"
	w.refresh()
	if a.Nav != navDevice || a.selectedAccountID != directoryFirst || !w.HasText(p.Message) {
		t.Fatal("failed removal hid the error or discarded the selection")
	}
	accountClick(t, w, "删除设备")
	accountClick(t, w, "确认删除")
	p.Busy, p.Message = false, "已删除设备，远端登录已撤销。"
	p.SetDirectory(p.Username, p.Devices[:2])
	w.refresh()
	if calls != 2 || a.Nav != navDevices || a.selectedAccountID != "" || a.selected.ID != "" || !w.HasText(p.Message) || w.HasText("确认删除") {
		t.Fatalf("successful removal did not return to the device list: %q", w.Texts())
	}
}

func TestDirectoryDeviceConfirmationStale(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*App)
	}{
		{"different peer", func(a *App) { a.SelectAccountDevice(directoryOther) }},
		{"away and back", func(a *App) { a.SelectAccountDevice(directoryOther); a.SelectAccountDevice(directoryFirst) }},
		{"away", func(a *App) { a.ShowSettings() }},
		{"different account", func(a *App) { a.Account.SetDirectory("bob", a.Account.Devices) }},
		{"same account relogin", func(a *App) {
			old := a.Account.Devices
			a.Account.SetDirectory("", nil)
			a.Account.SetDirectory("alice", old)
			a.SelectAccountDevice(directoryFirst)
		}},
		{"peer disappeared", func(a *App) { a.Account.SetDirectory("alice", a.Account.Devices[:1]) }},
		{"peer now current", func(a *App) { a.Account.Devices[1].Current = true }},
		{"different local device", func(a *App) { a.Account.Devices[0].ID = "876543219" }},
		{"renamed", func(a *App) { a.Account.Devices[1].Name = "replacement" }},
		{"busy", func(a *App) { a.Account.Busy = true }},
		{"callback detached", func(a *App) { a.Account.OnRemove = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := directoryFixture(t)
			w := newTestWindow(t, a.View, 920, 680)
			accountClick(t, w, "设备选项")
			accountClick(t, w, "删除设备")
			old := a.Account.removal
			b := qualityNode(t, w, ui.RoleButton, "确认删除")
			w.Press(b.Bounds.Center(), 0)
			tc.change(a)
			w.Release(b.Bounds.Center())
			a.confirmDeviceRemoval(old)
			w.refresh()
			if a.Account.removal != nil || w.HasText("确认删除") {
				t.Fatal("stale confirmation survived")
			}
		})
	}
}

func TestDirectoryDeviceLongNameDoesNotHideWarning(t *testing.T) {
	a := directoryFixture(t)
	a.Account.Devices[1].Name = strings.Repeat("D", 128)
	a.Account.SetDirectory(strings.Repeat("m", 64), a.Account.Devices)
	a.SelectAccountDevice(directoryFirst)
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	w.Frame()
	accountClick(t, w, "设备选项")
	accountClick(t, w, "删除设备")
	confirm := qualityNode(t, w, ui.RoleButton, "确认删除")
	for _, key := range []string{"设备 ID：234 567 891", "当前账号：", "强制退出当前账号"} {
		found := false
		for _, text := range w.Texts() {
			if strings.Contains(text, key) {
				b, ok := w.Find(text)
				if !ok || b.W <= 0 || b.Y+b.H >= confirm.Bounds.Y || b.X+b.W > 680 {
					t.Fatalf("clipped confirmation detail %q: %v", text, b)
				}
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %q", key)
		}
	}
}

func TestDirectoryDeviceMenuStaleAndSelf(t *testing.T) {
	a := directoryFixture(t)
	p := &a.Account
	row := p.Devices[1]
	selectOld := a.selectAccountAction(row)
	menu := a.accountDeviceMenu(row)
	a.SelectAccountDevice(directoryOther)
	for _, item := range menu {
		item.run()
	}
	if p.removal != nil || a.deviceInfoOpen {
		t.Fatal("menu retargeted to a namesake")
	}
	a.setNav(navAccount)
	removeOld := a.removeDeviceAction(row, navAccount)
	if a.removeDeviceAction(p.Devices[0], navAccount) != nil {
		t.Fatal("account list allowed local deletion")
	}
	p.SetDirectory("bob", p.Devices)
	selectOld()
	removeOld()
	if p.removal != nil || a.Nav != navAccount {
		t.Fatal("previous account's action opened a new prompt or detail")
	}
	a.SelectAccountDevice(directorySelf)
	if a.accountDeviceMenu(p.Devices[0])[2].run != nil {
		t.Fatal("local deletion was enabled")
	}
	a.SelectAccountDevice(directoryFirst)
	p.OnRemove, p.OnRefresh = nil, nil
	noAPI := a.accountDeviceMenu(row)
	if noAPI[0].run != nil || noAPI[1].run == nil || noAPI[2].run != nil {
		t.Fatal("expected read-only device information without account callbacks")
	}
}

func TestDirectoryDeviceRemovalDoesNotStealNavigation(t *testing.T) {
	for _, where := range []string{"other detail", "settings"} {
		t.Run(where, func(t *testing.T) {
			a := directoryFixture(t)
			p := &a.Account
			p.OnRemove = func(string) { p.Busy = true }
			a.accountDeviceMenu(p.Devices[1])[2].run()
			a.confirmDeviceRemoval(p.removal)
			a.SelectAccountDevice(directoryOther)
			if where == "settings" {
				a.ShowSettings()
			}
			want := a.Nav
			p.Busy = false
			p.SetDirectory(p.Username, []AccountDevice{p.Devices[0], p.Devices[2]})
			if a.Nav != want || a.selectedAccountID != directoryOther {
				t.Fatal("late deletion result stole another page")
			}
		})
	}
}
