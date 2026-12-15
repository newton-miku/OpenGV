package desktopui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The disclosure describes only the rendered outgoing session on this client.
// The directory is not a source for a list of other controllers.
type detailSessionKey struct {
	accountID, addr, lanID string
	link                   deviceLink
}

func (k detailSessionKey) current(a *App) bool {
	if a.Nav != navDevice || k.link == deviceLinkNone || a.selectedAccountID != k.accountID {
		return false
	}
	if k.accountID != "" {
		d, ok := a.accountDevice(k.accountID)
		return ok && a.renderedAccountLink(d) == k.link
	}
	return k.link == deviceLinkControl && a.selected.Addr == k.addr && a.selected.ID == k.lanID && a.hasControlSession(k.addr)
}

// Keep the endpoint visible even for identical or empty names. Return the
// unabridged identity for the adjacent buttons' accessible descriptions.
func (k detailSessionKey) renderTarget(c *ui.Context, state, name string) string {
	target := "设备 ID · " + k.accountID
	if k.accountID == "" {
		target = "局域网 · " + k.addr
	}
	name = strings.TrimSpace(name)
	if name == k.accountID || name == k.addr {
		name = ""
	}
	identity := target
	if name != "" {
		identity = name + " · " + target
	}
	ui.Row(c).Basis(152).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(8).Children(func() {
		chromeIcon(c, k.link.icon(), 20, colBlueD)
		info := ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).AlignItems(ui.Stretch)
		width, _ := c.Size()
		switcherTooltip(c, info, identity, width-24)
		info.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, state).FontSize(14).Bold().TextColor(colBlueD).Shrink(0).NoWrap()
				if name != "" {
					ui.Text(c, name).MinWidth(0).Shrink(1).FontSize(13).TextColor(colTxt).SingleLine().TruncateMiddle()
				}
			})
			ui.Text(c, target).FontSize(11).TextColor(colTxt2).SingleLine().TruncateMiddle()
		})
	})
	return identity
}

func (a *App) deviceStatusStrip(c *ui.Context, d Device, key detailSessionKey) {
	if key.accountID == "" {
		key.lanID = d.ID
	}
	if a.openStatus != key {
		a.openStatus = detailSessionKey{}
	}
	opened := a.openStatus == key
	state, kind, stop, hint := "控制中", "远程控制", "断开本次远控", "仅断开本机发起的这次远控"
	if key.link == deviceLinkWatch {
		state, kind, stop, hint = "观看中", "只读观看", "结束观看", "仅观看画面，不能操作对方电脑"
	}

	line := ui.RGB(0xC8, 0xE4, 0xFF)
	ui.Column(c).FillWidth().Shrink(0).Background(colBluePale).Border(1, line).Radius(6).Children(func() {
		// MyGo delivers clicks on a rebuilt view. A new target or mode must
		// not inherit the old buttons' focus or an in-flight press.
		header := ui.Row(c.Key(key)).FillWidth().Wrap().Padding(7, 10).Gap(6).Justify(ui.End).AlignItems(ui.Center)
		header.Children(func() {
			identity := key.renderTarget(c, state, d.Name)
			// Keep the two hit targets together, below the identity if necessary.
			ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
				a.detailStopButton(c, header, key, stop, kind+" · "+identity)
				label, caret := "展开连接详情", iconChevronDown
				if opened {
					label, caret = "收起连接详情", iconChevronUp
				}
				iconButton(c.Key("toggle"), label, caret, 30, 30, 17, opened, func() {
					if !key.current(a) {
						return
					}
					if opened {
						a.openStatus = detailSessionKey{}
					} else {
						a.openStatus = key
					}
				}).Expanded(opened).Description(identity)
			})
		})
		if opened {
			ui.Box(c).FillWidth().Height(1).Background(line)
			ui.Row(c).FillWidth().Wrap().Padding(8, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "本机会话："+kind).FontSize(12).TextColor(colTxt).NoWrap()
				ui.Text(c, hint).FontSize(12).TextColor(colTxt2)
			})
		}
	})
}

func (a *App) detailStopButton(c *ui.Context, header ui.Element, key detailSessionKey, label, description string) {
	var end func()
	if key.accountID != "" {
		end = a.Account.Desktop.OnCancel
	} else if a.OnDisconnectSession != nil {
		end = func() { a.disconnectSession(key.addr) }
	}
	// Changing the button's identity also cancels a held press when the
	// window deactivates without losing keyboard focus.
	enabled := end != nil && c.WindowActive() && !c.WindowHidden()
	b := ui.ButtonBase(c.Key(enabled)).Size(96, 30).Shrink(0).Radius(5).Background(colWhite).
		Border(1, colLine).Label(label).Description(description).Disabled(!enabled).Center()
	if enabled {
		// OnCancel belongs to one window. Do not pick up its replacement,
		// even at the same account ID, between press and release.
		bound := ui.Local(b, "action", func() func() { return end })
		if _, held := b.PressedButton(); held || b.Pressed() {
			if !b.Focused() {
				*bound = nil // Tabbing back must not rearm the same press.
			}
		} else if !b.Clicked() {
			*bound = end
		}
		b.HandleInput(func(ev ui.InputEvent) bool {
			return ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEnter && ev.Repeat
		}).OnClick(func() {
			if *bound == nil || !b.Focused() || !key.current(a) {
				return
			}
			// A keyboard user may have scrolled away. Reveal the target
			// as well as the button and require a fresh activation.
			if !header.InViewAmount(.95) {
				header.ScrollIntoView()
				return
			}
			(*bound)()
		})
		if b.Hovered() || b.Focused() {
			b.Background(colField).BorderColor(colBlue)
		}
	}
	b.Children(func() { ui.Text(c, label).FontSize(12).TextColor(colTxt).NoWrap().PassThrough() })
}
