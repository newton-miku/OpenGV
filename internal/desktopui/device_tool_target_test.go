package desktopui

import (
	"errors"
	"testing"
)

// A tool click without a target must explain the missing address instead of
// dispatching a callback that cannot know where to connect.
func TestOpenToolNeedsATarget(t *testing.T) {
	calls := 0
	a := &App{OnTool: func(_, _ string) error { calls++; return nil }}
	a.openTool(DeviceToolTerminal)
	if calls != 0 || a.ConnectStatus != "请先输入对方地址" {
		t.Fatalf("missing address dispatched %d calls and reported %q", calls, a.ConnectStatus)
	}
}

// The device page hands the launcher the selected LAN address and the tool
// name, so the child opens the matching window.
func TestOpenToolUsesSelectedLANDevice(t *testing.T) {
	const addr = "192.0.2.20:47000"
	a := &App{Devs: []Device{{Name: "Fixture", Addr: addr}}}
	var gotAddr, gotTool string
	a.OnTool = func(addr, tool string) error { gotAddr, gotTool = addr, tool; return nil }
	if !a.SelectDevice(addr) {
		t.Fatal("could not select the LAN device")
	}
	a.openTool(DeviceToolPortMap)
	if gotAddr != addr || gotTool != DeviceToolPortMap {
		t.Fatalf("callback got (%q, %q)", gotAddr, gotTool)
	}
	if a.ConnectStatus != "已进入桌面并打开端口映射" {
		t.Fatalf("unexpected status: %q", a.ConnectStatus)
	}
}

// A launcher error is reported in the status line, not swallowed.
func TestOpenToolReportsLaunchFailure(t *testing.T) {
	const addr = "192.0.2.21:47000"
	a := &App{Devs: []Device{{Name: "Fixture", Addr: addr}}, Addr: addr}
	a.OnTool = func(string, string) error { return errors.New("fixture failure") }
	a.openTool(DeviceToolTerminal)
	if a.ConnectStatus != "打开终端失败：fixture failure" {
		t.Fatalf("unexpected status: %q", a.ConnectStatus)
	}
}

// A device already in a control session must not start a second child: the
// window comes forward and the status points at its control bar.
func TestOpenToolReusesOpenSession(t *testing.T) {
	const addr = "192.0.2.22:47000"
	a := &App{Addr: addr}
	shown := 0
	a.HasControlSession = func(string) bool { return true }
	a.OnShowSession = func(string) error { shown++; return nil }
	a.OnTool = func(string, string) error { t.Fatal("a second session was started"); return nil }
	a.openTool(DeviceToolTerminal)
	if shown != 1 || a.ConnectStatus != SessionToolHint {
		t.Fatalf("shown %d, status %q", shown, a.ConnectStatus)
	}
}

// Account devices have no LAN address: their tool travels through the account
// controller together with the rest of the session request.
func TestOpenToolUsesAccountSession(t *testing.T) {
	const id = "204958173"
	a := &App{Account: AccountPage{Devices: []AccountDevice{{ID: id, Name: "Fixture", Online: true}}}}
	var gotID, gotTool string
	a.OnAccountTool = func(id, tool string) error { gotID, gotTool = id, tool; return nil }
	if !a.SelectAccountDevice(id) {
		t.Fatal("could not select the account device")
	}
	a.openTool(DeviceToolTerminal)
	if gotID != id || gotTool != DeviceToolTerminal {
		t.Fatalf("account callback got (%q, %q)", gotID, gotTool)
	}
}

// An account session that is already open reports the same reuse hint instead
// of claiming a new window was launched.
func TestOpenAccountToolReusesOpenSession(t *testing.T) {
	const id = "204958174"
	a := &App{Account: AccountPage{Devices: []AccountDevice{{ID: id, Name: "Fixture", Online: true}}}}
	a.OnAccountTool = func(string, string) error { return ErrSessionActive }
	if !a.SelectAccountDevice(id) {
		t.Fatal("could not select the account device")
	}
	a.openTool(DeviceToolTerminal)
	if a.ConnectStatus != SessionToolHint {
		t.Fatalf("unexpected status: %q", a.ConnectStatus)
	}
}

// File transfer is a session tool too: for an account device it must reach the
// account controller instead of the LAN password dialog.
func TestOpenAccountToolOpensFileTransfer(t *testing.T) {
	const id = "204958175"
	a := &App{Account: AccountPage{Devices: []AccountDevice{{ID: id, Name: "Fixture", Online: true}}}}
	var gotID, gotTool string
	a.OnAccountTool = func(id, tool string) error { gotID, gotTool = id, tool; return nil }
	if !a.SelectAccountDevice(id) {
		t.Fatal("could not select the account device")
	}
	a.openTool(DeviceToolFiles)
	if gotID != id || gotTool != DeviceToolFiles {
		t.Fatalf("account callback got (%q, %q)", gotID, gotTool)
	}
	if a.ConnectStatus != "正在打开文件传输" {
		t.Fatalf("unexpected status: %q", a.ConnectStatus)
	}
}

func TestAccountToolActionTracksControlWindow(t *testing.T) {
	const id, other = "204958173", "204958174"
	for _, tc := range []struct {
		name, target   string
		phase          DesktopWindowPhase
		watch, enabled bool
	}{
		{"idle", "", DesktopWaiting, false, true},
		{"waiting", id, DesktopWaiting, false, false},
		{"other", other, DesktopStreaming, false, false},
		{"watch", id, DesktopStreaming, true, false},
		{"ended", id, DesktopEnded, false, false},
		{"active", id, DesktopStreaming, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{}
			a.Account.Configured = true
			a.Account.SetDirectory("account", []AccountDevice{{ID: id, Online: true}, {ID: other, Online: true}})
			if !a.SelectAccountDevice(id) {
				t.Fatal("device")
			}
			calls := 0
			a.OnAccountTool = func(target, tool string) error {
				if target != id || !ValidDeviceTool(tool) {
					t.Fatal("wrong device or tool")
				}
				calls++
				return nil
			}
			v := &a.Account.Desktop
			v.OutgoingID, v.OutgoingPhase, v.OutgoingWatch = tc.target, tc.phase, tc.watch
			for _, k := range []deviceToolID{toolTerminal, toolFiles, toolPorts} {
				it, why := a.availableDeviceTool(k)
				if (it.run != nil) != tc.enabled || (why == "") != tc.enabled {
					t.Fatalf("%s: enabled=%v reason=%q", it.label, it.run != nil, why)
				}
				if it.run != nil {
					it.run()
					v.OutgoingID = other
					it.run()
					v.OutgoingID = tc.target
					a.Account.Busy = true
					it.run()
					a.Account.Busy = false
				} else {
					a.openTool(deviceToolName(k))
				}
			}
			if calls != 0 && !tc.enabled || calls != 3 && tc.enabled {
				t.Fatalf("wrong number of tool launches: %d", calls)
			}
		})
	}
}
