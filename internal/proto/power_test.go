package proto

import "testing"

// A watching or assisting peer only receives a small whitelist; power commands
// must stay outside it, otherwise those sessions could reboot this machine.
func TestWatchWhitelistExcludesPower(t *testing.T) {
	if WatchClientControl(CtrlPowerAction) {
		t.Fatal("watch-only client may not send power actions")
	}
	if WatchHostControl(CtrlPowerResult) {
		t.Fatal("watch-mode host whitelist must not grow power results")
	}
	if PowerRestart == PowerShutdown || PowerRestart != 1 || PowerShutdown != 2 {
		t.Fatalf("power codes changed: %d/%d", PowerRestart, PowerShutdown)
	}
}
