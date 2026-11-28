package desktopui

import "github.com/egoist/mygo/ui"

// The disclosure describes only the rendered outgoing session on this client.
// The directory is not a source for a list of other controllers.
type detailSessionKey struct {
	accountID, addr string
	link            deviceLink
}

func (k detailSessionKey) current(a *App) bool {
	if a.Nav != navDevice || k.link == deviceLinkNone || a.selectedAccountID != k.accountID {
		return false
	}
	if k.accountID != "" {
		d, ok := a.accountDevice(k.accountID)
		return ok && a.renderedAccountLink(d) == k.link
	}
	return k.link == deviceLinkControl && a.selected.Addr == k.addr && a.hasControlSession(k.addr)
}

func (a *App) deviceStatusStrip(c *ui.Context, d Device, key detailSessionKey) {
	if a.openStatus != key {
		a.openStatus = detailSessionKey{}
	}
	opened := a.openStatus == key
	state, detail, kind, stop := "被控中", "本机正在控制此电脑", "远程控制", "断开所有远控"
	if key.link == deviceLinkWatch {
		state, detail, kind, stop = "观看中", "本机仅观看此电脑的画面", "只读观看", "结束观看"
	}
	// Capture the cancel callback for THIS window, not a future one at the same ID.
	var end func()
	if key.accountID != "" {
		end = a.Account.Desktop.OnCancel
	} else if a.OnDisconnectSession != nil {
		end = func() { a.disconnectSession(key.addr) }
	}
	var stopClick func()
	if end != nil {
		stopClick = func() {
			if key.current(a) {
				end()
			}
		}
	}
	tint := ui.RGB(0xDE, 0xEF, 0xFF)
	line := ui.RGB(0xC8, 0xE4, 0xFF)
	ui.Column(c).FillWidth().Shrink(0).Background(tint).Border(1, line).Radius(5).Children(func() {
		ui.Row(c).FillWidth().Height(54).PaddingX(12).AlignItems(ui.Center).Gap(9).Children(func() {
			chromeIcon(c, key.link.icon(), 21, colBlueD)
			ui.Text(c, state).FontSize(15).Bold().TextColor(colBlueD).NoWrap()
			ui.Box(c).Size(1, 16).Shrink(0).Background(line)
			ui.Text(c, detail).FontSize(13).TextColor(colBlueD).MinWidth(0).Shrink(1).SingleLine()
			ui.Spacer(c)
			ui.ButtonBase(c.Key("stop")).Size(96, 24).Shrink(0).Radius(4).Background(colWhite).Border(1, colLine).Label(stop).Disabled(stopClick == nil).OnClick(stopClick).Center().Children(func() { ui.Text(c, stop).FontSize(12).TextColor(colTxt).NoWrap().PassThrough() })
			label, caret := "展开连接详情", iconChevronDown
			if opened {
				label, caret = "收起连接详情", iconChevronUp
			}
			toggle := ui.ButtonBase(c.Key("toggle")).Size(24, 30).Shrink(0).Radius(4).Center().Label(label).Tooltip(label).OnClick(func() {
				if !key.current(a) {
					return
				}
				if opened {
					a.openStatus = detailSessionKey{}
				} else {
					a.openStatus = key
				}
			})
			if toggle.Hovered() {
				toggle.Background(line)
			}
			toggle.Children(func() { chromeIcon(c, caret, 17, colBlueD) })
		})
		if opened {
			name := d.Name
			if name == "" {
				name = key.accountID
				if name == "" {
					name = key.addr
				}
			}
			ui.Box(c).FillWidth().Height(1).Background(line)
			ui.Row(c).FillWidth().Height(40).PaddingX(16).Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "本机会话："+kind).FontSize(12).TextColor(colTxt).NoWrap()
				ui.Text(c, "目标设备："+name).MinWidth(0).Shrink(1).SingleLine().FontSize(12).TextColor(colTxt2)
			})
		}
	})
}
