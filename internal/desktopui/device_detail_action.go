package desktopui

// A detail button captures an intent, not just a device. A window closing or
// becoming ready between layout and click must never turn Show into Connect.
type detailIntent uint8

const (
	detailIdle detailIntent = iota
	detailConnect
	detailShowControl
	detailShowWatch
)

func (a *App) accountDetailState(id string) (string, detailIntent) {
	const start = "远程控制"
	d, ok := a.accountDevice(id)
	if !ok || a.Nav != navDevice || id != a.selectedAccountID || d.Current {
		return start, detailIdle
	}
	v := &a.Account.Desktop
	if v.OutgoingID == id {
		switch v.OutgoingPhase {
		case DesktopEnded:
			return "会话已结束", detailIdle
		case DesktopStreaming:
			label, intent := "显示远控窗口", detailShowControl
			if v.OutgoingWatch {
				label, intent = "显示观看窗口", detailShowWatch
			}
			if a.outboundBlocked() || v.OnShow == nil {
				intent = detailIdle
			}
			return label, intent
		default:
			if v.OutgoingWatch {
				return "等待观看画面…", detailIdle
			}
			return "等待远端画面…", detailIdle
		}
	}
	if v.OutgoingID != "" || !d.Online || v.OnConnect == nil || a.Account.Busy || a.outboundBlocked() {
		return start, detailIdle
	}
	return start, detailConnect
}

func (a *App) accountDetailAction(id string) appMenuAction {
	label, intent := a.accountDetailState(id)
	action := appMenuAction{label: label, icon: iconMonitor}
	if intent == detailIdle {
		return action
	}
	if intent == detailShowWatch {
		action.icon = iconWatch
	}
	action.run = func() {
		if _, current := a.accountDetailState(id); current != intent {
			return
		}
		if intent == detailConnect {
			a.ConnectStatus = ""
			a.Account.Desktop.OnConnect(id)
			return
		}
		a.showAccountWindow(id, intent == detailShowWatch)
	}
	return action
}

func (a *App) showAccountWindow(id string, watch bool) {
	v := &a.Account.Desktop
	v.ShowError = ""
	if err := v.OnShow(id); err != nil {
		prefix := "显示远控窗口失败："
		if watch {
			prefix = "显示观看窗口失败："
		}
		v.ShowError = prefix + err.Error()
	}
}

func (a *App) detailPrimaryAction(d Device, connected bool) appMenuAction {
	if id := a.selectedAccountID; id != "" {
		return a.accountDetailAction(id)
	}
	label := "进入桌面"
	if connected {
		label = "显示远控窗口"
	}
	action := appMenuAction{label: label, icon: iconMonitor}
	if !a.outboundBlocked() {
		action.run = func() {
			if a.Nav == navDevice && a.selectedAccountID == "" && a.selected.Addr == d.Addr && a.hasControlSession(d.Addr) == connected {
				a.enterDesktop()
			}
		}
	}
	return action
}
