package desktopui

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMoreToolsPanelAndOrdering(t *testing.T) {
	d := Device{Name: "Fixture", Addr: "127.0.0.1:47005"}
	a := &App{Devs: []Device{d}}
	a.SelectDevice(d.Addr)
	a.AccessPassword = " same password "
	called := 0
	a.OnFilesWithPassword = func(addr, pw string) {
		called++
		if addr != d.Addr || pw != " same password " || a.moreToolsOpen {
			t.Error("file action lost endpoint, credential or modal dismissal")
		}
	}
	w := newTestWindow(t, a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("更多功能")
	panel, ok := w.Find("更多工具")
	if !ok || panel.W < 480 || panel.H < 580 || panel.X < 0 || panel.Y < 0 {
		t.Fatalf("unexpected dialog bounds: %+v", panel)
	}
	for _, label := range []string{"远程开机", "重启", "关机"} {
		if !w.HasText(label) {
			t.Fatalf("missing tool %q", label)
		}
	}
	// While the overlay is open, a click on the dimmed settings entry closes
	// the dialog without navigating the window underneath.
	w.ClickAt(ui.Point{X: 80, Y: 645})
	if a.Nav != navDevice || a.moreToolsOpen {
		t.Fatal("modal click leaked through to settings or did not dismiss")
	}
	click("更多功能")
	click("调整顺序")
	click("上移观看模式")
	click("取消")
	if !slices.Equal(a.deviceToolsOrder(), defaultDeviceTools[:]) {
		t.Fatal("cancel committed the draft")
	}
	click("调整顺序")
	click("上移观看模式")
	click("保存顺序")
	if a.deviceToolsOrder()[0] != toolWatch || a.editingToolOrder {
		t.Fatal("save did not commit new order")
	}
	w.Key(0, ui.KeyEscape)
	watch, _ := w.Find("观看模式")
	files, _ := w.Find("文件传输")
	if watch.W <= 0 || files.W <= 0 || watch.X >= files.X {
		t.Fatal("toolbar did not use saved order")
	}
	click("更多功能")
	w.Resize(800, 520)
	button, ok := w.Find("关闭更多工具")
	if !ok || button.H <= 0 || button.Y+button.H > 520 {
		t.Fatalf("dialog footer clipped: %+v", button)
	}
	click("关闭更多工具")
	w.Resize(920, 680)
	click("更多功能")
	// The first two rows swapped. Click the second modal row, not the toolbar behind it.
	panel, _ = w.Find("更多工具")
	w.ClickAt(ui.Point{X: panel.X + 80, Y: panel.Y + 71 + 16 + 60 + 28})
	if called != 1 || a.moreToolsOpen || a.Nav != navDevice {
		t.Fatalf("file action calls=%d nav=%d open=%v", called, a.Nav, a.moreToolsOpen)
	}
}

func TestAccountDetailToolsUseTheAccountSession(t *testing.T) {
	const id = "204958173"
	a := &App{}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Name: "Public PC", Online: true}})
	if !a.SelectAccountDevice(id) {
		t.Fatal("could not select account device")
	}
	// A leftover address or password must not route an account tool to LAN.
	a.Addr, a.AccessPassword = "127.0.0.1:47005", "leftover"
	lanCalls := 0
	a.OnFilesWithPassword = func(string, string) { lanCalls++ }
	a.OnWatch = func(string, string) error { lanCalls++; return nil }
	a.OnTool = func(string, string) error { lanCalls++; return nil }
	var opened []string
	a.OnAccountTool = func(target, tool string) error {
		if target != id {
			t.Fatalf("account tool for %q, want %q", target, id)
		}
		opened = append(opened, tool)
		return nil
	}
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("文件传输、终端和端口映射会直接打开对应工具窗口。") {
		t.Fatal("missing the visible toolbar notice")
	}
	for _, tc := range []struct{ label, tool string }{
		{"文件传输", DeviceToolFiles},
		{"终端", DeviceToolTerminal},
		{"端口映射", DeviceToolPortMap},
	} {
		b, ok := w.Find(tc.label)
		if !ok || b.W <= 0 || b.H <= 0 {
			t.Fatalf("missing toolbar action %q", tc.label)
		}
		w.ClickAt(b.Center())
		if len(opened) == 0 || opened[len(opened)-1] != tc.tool {
			t.Fatalf("clicking %q opened %v, want %q", tc.label, opened, tc.tool)
		}
	}
	// The More Tools dialog routes the same three tools through the controller.
	accountClick(t, w, "更多功能")
	panel, ok := w.Find("更多工具")
	if !ok {
		t.Fatal("missing More Tools dialog")
	}
	w.ClickAt(ui.Point{X: panel.X + 80, Y: panel.Y + 71 + 16 + 28})
	if len(opened) != 4 || opened[3] != DeviceToolFiles || a.moreToolsOpen {
		t.Fatalf("more-tools file action = %v open=%v", opened, a.moreToolsOpen)
	}
	if lanCalls != 0 || a.Nav != navDevice || a.Addr != "127.0.0.1:47005" {
		t.Fatalf("account actions escaped to LAN: lanCalls=%d nav=%d addr=%q", lanCalls, a.Nav, a.Addr)
	}
}

func TestAccountDeviceToolUnavailableReasons(t *testing.T) {
	const id = "204958173"
	for _, tc := range []struct {
		name string
		list []AccountDevice
		want string
	}{
		{"offline", []AccountDevice{{ID: id}}, "设备离线"},
		{"current", []AccountDevice{{ID: id, Online: true, Current: true}}, "当前选择的是本机"},
		{"removed", nil, "设备已不在我的设备中"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{selectedAccountID: id, Nav: navDevice}
			a.Account.SetDirectory("alice", tc.list)
			for _, tool := range defaultDeviceTools {
				it, reason := a.availableDeviceTool(tool)
				if it.run != nil || reason != tc.want {
					t.Errorf("%s disabled=%v reason=%q, want %q", it.label, it.run == nil, reason, tc.want)
				}
			}
			w := newTestWindow(t, a.View, 920, 680)
			if !w.HasText("工具不可用：" + tc.want) {
				t.Errorf("detail does not show %q", "工具不可用："+tc.want)
			}
		})
	}
}

// An online account device offers the three session tools directly; only watch
// still reports that the peer has not enabled viewing.
func TestOnlineAccountDeviceToolReasons(t *testing.T) {
	const id = "204958173"
	a := &App{selectedAccountID: id, Nav: navDevice}
	a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Online: true}})
	for _, tool := range []deviceToolID{toolFiles, toolTerminal, toolPorts} {
		it, reason := a.availableDeviceTool(tool)
		if it.run == nil || reason != "" {
			t.Errorf("%s disabled=%v reason=%q", it.label, it.run == nil, reason)
		}
	}
	if it, reason := a.availableDeviceTool(toolWatch); it.run != nil || reason != "尚未接入" {
		t.Errorf("watch disabled=%v reason=%q", it.run == nil, reason)
	}
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("文件传输、终端和端口映射会直接打开对应工具窗口。") {
		t.Error("detail does not explain the direct account tools")
	}
}
