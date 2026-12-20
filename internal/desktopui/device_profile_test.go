package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDirectoryDeviceProfileTracksPeer(t *testing.T) {
	a := directoryFixture(t)
	p := &a.Account
	p.Devices[1].Profile = DeviceProfile{
		Type: "laptop", OS: "windows", OSVersion: "10.0.26100",
		CPU: "Remote processor", GPU: "Remote display adapter",
		Motherboard: "Remote board", MemoryMiB: 32 * 1024,
	}
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	w.Frame()
	accountClick(t, w, "设备选项")
	accountClick(t, w, "设备信息")
	for _, key := range []string{"234 567 891", "系统", "Windows 10.0.26100", "CPU", "Remote processor", "显卡", "Remote display adapter", "物理内存", "32 GiB", "笔记本电脑", "主板", "Remote board", "上次共享"} {
		r, ok := w.Find(key)
		if !w.HasText(key) || (ok && (r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > 680 || r.Y+r.H > 560)) {
			t.Fatalf("missing or clipped %q: %+v %q", key, r, w.Texts())
		}
	}
	for _, hidden := range []string{"local CPU", "other GPU", "local resolution", "local address", "网卡", "UUID"} {
		if w.HasText(hidden) {
			t.Fatalf("wrong device or private field displayed: %s", hidden)
		}
	}
	// A partial update replaces the complete row, including fields omitted
	// because the sending device no longer shares them.
	d := p.Devices[1]
	d.Online = true
	d.Profile = DeviceProfile{OS: "linux", MemoryMiB: 15855}
	p.SetDirectory("alice", []AccountDevice{p.Devices[2], d, p.Devices[0]})
	w.refresh()
	if !w.HasText("Linux") || !w.HasText("15855 MiB") || !w.HasText("未提供") || w.HasText("Remote ") || w.HasText("上次共享") {
		t.Fatalf("failed to replace partial profile: %q", w.Texts())
	}
	d.Profile = DeviceProfile{}
	p.SetDirectory("alice", []AccountDevice{d})
	w.refresh()
	if w.HasText("Linux") || w.HasText("MiB") || w.HasText("未提供") || !w.HasText("未共享") || !w.HasText("版本较旧") || !w.HasText(profileToggle) {
		t.Fatalf("withdrawn profile remained visible: %q", w.Texts())
	}
	p.SetDirectory("bob", []AccountDevice{{ID: d.ID, Name: "New login", Profile: DeviceProfile{GPU: "different account"}}})
	w.refresh()
	if a.deviceInfoOpen || a.Nav != navDevices || w.HasText("different account") || w.HasText("234 567 891") {
		t.Fatal("profile remained open or retargeted across logins")
	}
}

func TestDirectoryDeviceProfileMissingAndRefresh(t *testing.T) {
	a := directoryFixture(t)
	p := &a.Account
	refreshes := 0
	p.OnRefresh = func() {
		refreshes++
		d := p.Devices[1]
		d.Profile = DeviceProfile{CPU: strings.Repeat("Remote processor ", 7)}
		p.SetDirectory(p.Username, []AccountDevice{d, p.Devices[2]})
	}
	w := newTestWindow(t, a.View, 680, 560)
	accountClick(t, w, "设备选项")
	accountClick(t, w, "设备信息")
	if refreshes != 0 || !w.HasText("暂无设备资料") || !w.HasText("上线并共享后刷新") || w.HasText("local CPU") || w.HasText("other GPU") || w.HasText("0 GiB") {
		t.Fatalf("missing or old peer data did not degrade safely: %q", w.Texts())
	}
	w.Key(0, ui.KeyEscape)
	accountClick(t, w, "设备选项")
	accountClick(t, w, "刷新")
	accountClick(t, w, "设备选项")
	accountClick(t, w, "设备信息")
	if r, ok := w.Find(p.Devices[0].Profile.CPU); refreshes != 1 || !ok || r.W <= 0 || r.H < 25 || r.X+r.W > 680 {
		t.Fatalf("long CPU label did not wrap in compact dialog: %+v, refreshes=%d", r, refreshes)
	}
	a.SelectAccountDevice(directoryOther)
	w.refresh()
	if a.deviceInfoOpen || w.HasText("Remote processor") || w.HasText("other GPU") {
		t.Fatal("switching peer retained the previous profile dialog")
	}
	accountClick(t, w, "设备选项")
	accountClick(t, w, "设备信息")
	if !w.HasText("other GPU") || w.HasText("Remote processor") {
		t.Fatal("selected a profile by device name, not ID")
	}
	p.SetDirectory("alice", nil)
	w.refresh()
	if a.deviceInfoOpen || w.HasText("other GPU") || a.Nav != navDevices {
		t.Fatal("removed peer's profile remained accessible")
	}
}
