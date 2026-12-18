package desktopui

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

const wakeFixtureMAC = "02:11:22:33:44:55"

func wakeFixture() *App {
	a := &App{OnWakeDevice: func(string, string) error { return nil }}
	a.Account.Configured = true
	a.Account.SetDirectory("owner", []AccountDevice{{ID: "123456789", Name: "Studio", Online: false}, {ID: "234567890", Name: "Other", Online: true}})
	a.SelectAccountDevice("123456789")
	return a
}

func TestWakeDialogForOfflineDirectoryDevice(t *testing.T) {
	a := wakeFixture()
	a.Addr = "192.168.5.99:47000" // previous unrelated LAN form must not supply the target
	var calls int
	a.OnWakeDevice = func(ip, mac string) error {
		calls++
		if ip != "192.168.1.42" || mac != wakeFixtureMAC {
			t.Errorf("incorrect target: %s %s", ip, mac)
		}
		return nil
	}
	w := newTestWindow(t, a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
	}
	click("更多功能")
	click("远程开机")
	r := a.wakeRequest
	if r == nil || r.ip != "" || !w.HasText("远程开机 · Studio") || calls != 0 {
		t.Fatalf("wrong initial wake form: %+v, calls=%d", r, calls)
	}
	click("发送唤醒请求")
	if calls != 0 || r.status == "" {
		t.Fatal("empty form was not rejected")
	}
	click("目标 IPv4 地址")
	w.Type("192.168.1.42")
	click("目标 MAC 地址")
	w.Type(wakeFixtureMAC)
	click("发送唤醒请求")
	if calls != 1 || !r.sent || !w.HasText("不代表设备已上线") || a.Account.Devices[0].Online {
		t.Fatalf("expected packet receipt, not synthetic presence: %+v", r)
	}
	a.submitWake(r)
	w.refresh()
	if calls != 1 {
		t.Fatal("old confirm emitted twice")
	}
	click("关闭")
	if a.wakeRequest != nil {
		t.Fatal("close retained form")
	}
}

func TestWakeCancelAndStaleTargetsNeverSend(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*App, *testWindow)
	}{
		{"cancel", func(a *App, w *testWindow) {
			if err := w.Click("取消"); err != nil {
				t.Error(err)
			}
		}},
		{"escape", func(a *App, w *testWindow) { w.Key(0, ui.KeyEscape); w.Frame() }},
		{"select other", func(a *App, w *testWindow) { a.SelectAccountDevice("234567890") }},
		{"navigate", func(a *App, w *testWindow) { a.ShowSettings() }},
		{"change user", func(a *App, w *testWindow) { a.Account.SetDirectory("other", a.Account.Devices) }},
		{"remove", func(a *App, w *testWindow) { a.Account.SetDirectory("owner", nil) }},
		{"inbound", func(a *App, w *testWindow) {
			a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Session: &AssistanceSession{Peer: "incoming"}})
		}},
		{"drop callback", func(a *App, w *testWindow) { a.OnWakeDevice = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := wakeFixture()
			calls := 0
			a.OnWakeDevice = func(string, string) error { calls++; return nil }
			it, why := a.availableDeviceTool(toolWake)
			if why != "" || it.run == nil {
				t.Fatal(why)
			}
			it.run()
			r := a.wakeRequest
			r.ip, r.mac = "192.168.1.42", wakeFixtureMAC
			w := newTestWindow(t, a.View, 920, 680)
			tc.change(a, w)
			a.submitWake(r)
			w.refresh()
			if calls != 0 || a.wakeRequest != nil {
				t.Fatalf("stale wake send=%d form=%+v", calls, a.wakeRequest)
			}
		})
	}
}

func TestWakeRejectsUnboundLANEndpoint(t *testing.T) {
	for _, endpoint := range []string{"169.254.2.9:47000", "203.0.113.7:47000", "host.local:47000", "[::1]:47000"} {
		t.Run(endpoint, func(t *testing.T) {
			d := Device{Name: "Lab", Addr: endpoint}
			a := &App{Devs: []Device{d}, OnWakeDevice: func(string, string) error { t.Fatal("unexpected send"); return nil }}
			a.SelectDevice(endpoint)
			it, why := a.availableDeviceTool(toolWake)
			if it.run != nil || why == "" {
				t.Fatal("non-private LAN row offered manual retargeting")
			}
		})
	}
}

func TestWakeLANAlwaysUsesCapturedDeviceAddress(t *testing.T) {
	d := Device{Name: "Lab", Addr: "192.168.7.44:47000"}
	var sent string
	a := &App{Devs: []Device{d}, OnWakeDevice: func(ip, mac string) error { sent = ip; return nil }}
	a.SelectDevice(d.Addr)
	it, why := a.availableDeviceTool(toolWake)
	if it.run == nil {
		t.Fatal(why)
	}
	it.run()
	a.wakeRequest.ip, a.wakeRequest.mac = "192.168.5.250", wakeFixtureMAC
	a.submitWake(a.wakeRequest)
	if sent != "192.168.7.44" {
		t.Fatalf("address silently retargeted: %q", sent)
	}
}

func TestWakeLANPrefillFailureAndUnavailableReasons(t *testing.T) {
	d := Device{Name: "Lab", Addr: "192.168.1.70:47000", ID: "fixture"}
	a := &App{Devs: []Device{d}}
	a.SelectDevice(d.Addr)
	if it, why := a.availableDeviceTool(toolWake); it.run != nil || why == "" {
		t.Fatal("unwired preview offered wake")
	}
	a.OnWakeDevice = func(ip, mac string) error { return errors.New("fixture offline") }
	it, why := a.availableDeviceTool(toolWake)
	if it.run == nil {
		t.Fatal(why)
	}
	it.run()
	r := a.wakeRequest
	if r.target.lanIP != "192.168.1.70" || r.ip != "192.168.1.70" {
		t.Fatalf("incorrect LAN prefill: %+v", r)
	}
	r.mac = wakeFixtureMAC
	a.submitWake(r)
	if r.sent || !strings.Contains(r.status, "fixture offline") {
		t.Fatalf("false success: %+v", r)
	}
	a.Self.Addr = d.Addr
	if it, _ := a.availableDeviceTool(toolWake); it.run != nil {
		t.Fatal("LAN self selectable")
	}
	b := wakeFixture()
	b.Account.Devices[0].Current = true
	if it, _ := b.availableDeviceTool(toolWake); it.run != nil {
		t.Fatal("account self selectable")
	}
	b.Account.Devices[0].Current = false
	b.Account.Username = ""
	if it, _ := b.availableDeviceTool(toolWake); it.run != nil {
		t.Fatal("logged-out target selectable")
	}
}
