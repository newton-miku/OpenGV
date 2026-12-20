package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Capture only the identity displayed when the user clicked, never the profile
// or list index. A heartbeat may change presence without changing that identity.
type directoryPeer struct {
	login          uint64
	user, id, name string
}

func (p *AccountPage) peer(d AccountDevice) directoryPeer {
	return directoryPeer{p.loginGeneration, p.Username, d.ID, d.Name}
}

func (p *AccountPage) matchesPeer(peer directoryPeer) bool {
	if !p.Configured || p.Username == "" || peer.id == "" || peer.login != p.loginGeneration || peer.user != p.Username {
		return false
	}
	for _, d := range p.Devices {
		if d.ID == peer.id {
			return !d.Current && d.Name == peer.name
		}
	}
	return false
}

func (a *App) selectAccountAction(d AccountDevice) func() {
	peer := a.Account.peer(d)
	return func() {
		if a.Account.matchesPeer(peer) {
			a.SelectAccountDevice(peer.id)
		}
	}
}

func (a *App) accountDeviceMenu(d AccountDevice) []appMenuAction {
	p := &a.Account
	peer := p.peer(d)
	selected := func() bool {
		return a.Nav == navDevice && a.selectedAccountID == peer.id && p.matchesPeer(peer)
	}
	var refresh, info func()
	if selected() {
		info = func() {
			if selected() {
				a.deviceInfoOpen = true
			}
		}
		if !p.Busy && p.OnRefresh != nil {
			refresh = func() {
				if selected() && !p.Busy && p.OnRefresh != nil {
					p.OnRefresh()
				}
			}
		}
	}
	return []appMenuAction{
		{"刷新", iconRefresh, refresh},
		{"设备信息", iconInfo, info},
		{"删除设备", assistTrash, a.removeDeviceAction(d, navDevice)},
	}
}

type deviceRemoval struct {
	peer   directoryPeer
	self   string
	origin int
	open   bool
}

func (a *App) canRemoveDevice(r *deviceRemoval) bool {
	p := &a.Account
	if a.Nav != r.origin || p.Busy || p.OnRemove == nil || !p.matchesPeer(r.peer) {
		return false
	}
	atTarget := r.origin == navAccount || r.origin == navDevice && a.selectedAccountID == r.peer.id
	return atTarget && r.self != r.peer.id && r.self == a.CurrentDeviceID()
}

// Both the account row and the detail menu require a fresh confirmation.
// Offline peers can still have their login revoked by the account service.
func (a *App) removeDeviceAction(d AccountDevice, origin int) func() {
	r := deviceRemoval{peer: a.Account.peer(d), self: a.CurrentDeviceID(), origin: origin}
	if d.Current || !a.canRemoveDevice(&r) {
		return nil
	}
	return func() {
		if a.Account.removal == nil && a.canRemoveDevice(&r) {
			prompt := r
			prompt.open = true
			a.Account.removal = &prompt
		}
	}
}

func (a *App) confirmDeviceRemoval(r *deviceRemoval) {
	p := &a.Account
	if r == nil || r != p.removal {
		return
	}
	p.removal = nil
	if r.open && a.canRemoveDevice(r) {
		r.open = false
		p.OnRemove(r.peer.id)
	}
}

func (a *App) deviceRemovalDialog() {
	c := ui.Current()
	ui.DynamicOn(func() *deviceRemoval {
		revision()
		r := a.Account.removal
		if r != nil && (!r.open || !a.canRemoveDevice(r)) {
			a.Account.removal = nil
			return nil
		}
		return r
	}, func(r *deviceRemoval) {
		if r == nil {
			return
		}
		ui.DialogBase(boolSignal(&r.open), func(back, panel ui.Element) {
			back.Style(s.Background(s.RGBA(0, 0, 0, .32)))
			panel.Label("删除设备").Style(s.Width(func() float32 { return min(420, max(1, c.Size().Get().Width-32)) }),
				s.Height(func() float32 { return min(278, max(1, c.Size().Get().Height-32)) }),
				s.Radius(8), s.Overflow(s.Clip), s.Background(colWhite))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(12), s.Align(s.Stretch)).Children(func() {
				ui.Text("确认删除这台设备？").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(colTxt))
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(8)).Children(func() {
						ui.Text(r.peer.name).Style(s.Width(s.Fill), s.SingleLine(true), s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
						ui.Text("设备 ID："+formatAssistID(r.peer.id)).Style(s.FontSize(13), s.TextColor(colTxt))
						ui.Text("当前账号："+r.peer.user).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(colTxt2))
						ui.Text("删除后，远端设备将被强制退出当前账号。若设备离线，重新联网后需再次登录。不会删除设备上的文件。").
							Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(colTxt))
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(10)).Children(func() {
					deviceDialogButton("取消", 80, 34, false, func() { r.open = false })
					label := "确认删除"
					if r.origin == navAccount {
						label = "确认退出"
					}
					ui.Button(label).Label(label).Style(s.Width(96), s.Height(34), s.Radius(5), s.BorderWidth(0),
						s.Background(s.RGB(0xC6, 0x36, 0x36)), s.TextColor(colWhite), s.FontSize(13)).
						OnClick(action(func() { a.confirmDeviceRemoval(r) }))
				})
			})
		})
	})
}

func (p *AccountPage) deviceNotice() {
	if !p.Configured || p.Username == "" {
		return
	}
	message := p.Message
	if message == "" && p.Busy {
		message = "正在更新设备列表…"
	}
	if message != "" {
		ui.Text(message).Key("device-notice").Role(ui.RoleStatus).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTxt2))
		space(8)
	}
}
