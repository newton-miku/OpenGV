package desktopui

import (
	"strings"

	s "github.com/egoist/mygo/style"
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
func (k detailSessionKey) renderTarget(state, name string) string {
	c := ui.Current()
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
	ui.Row().Style(s.Basis(152), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(8)).Children(func() {
		chromeIcon(k.link.icon(), 20, colBlueD)
		info := ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2), s.Align(s.Stretch))
		width := c.Size().Get().Width
		switcherTooltip(info, identity, width-24)
		info.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(state).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(colBlueD), s.NoShrink(true), s.NoWrap(true))
				if name != "" {
					ui.Text(name).Style(s.MinWidth(0), s.Shrink(1), s.FontSize(13), s.TextColor(colTxt), s.SingleLine(true)).TruncateMiddle()
				}
			})
			ui.Text(target).Style(s.FontSize(11), s.TextColor(colTxt2), s.SingleLine(true)).TruncateMiddle()
		})
	})
	return identity
}

func (a *App) deviceStatusStrip(d Device, key detailSessionKey) {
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
	line := s.RGB(0xC8, 0xE4, 0xFF)
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(colBluePale), s.BorderWidth(1), s.BorderColor(line), s.Radius(6)).Children(func() {
		// Every callback verifies its target, even before the next refresh.
		header := ui.Row().Key(key).Style(s.Width(s.Fill), s.Wrap(true), s.Padding(7, 10), s.Gap(6), s.Justify(s.End), s.Align(s.Center))
		header.Children(func() {
			identity := key.renderTarget(state, d.Name)
			// Keep the two hit targets together, below the identity if necessary.
			ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Align(s.Center)).Children(func() {
				a.detailStopButton(header, key, stop, kind+" · "+identity)
				label, caret := "展开连接详情", iconChevronDown
				if opened {
					label, caret = "收起连接详情", iconChevronUp
				}
				iconButton(label, caret, 30, 30, 17, opened, func() {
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
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(line))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Padding(8, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text("本机会话："+kind).Style(s.FontSize(12), s.TextColor(colTxt), s.NoWrap(true))
				ui.Text(hint).Style(s.FontSize(12), s.TextColor(colTxt2))
			})
		}
	})
}

func (a *App) detailStopButton(header ui.Element, key detailSessionKey, label, description string) {
	c := ui.Current()
	var end func()
	if key.accountID != "" {
		end = a.Account.Desktop.OnCancel
	} else if a.OnDisconnectSession != nil {
		end = func() { a.disconnectSession(key.addr) }
	}
	// Changing the button's identity also cancels a held press when the
	// window deactivates without losing keyboard focus.
	enabled := end != nil && c.WindowActive().Get() && !c.WindowHidden().Get()
	b := ui.ButtonBase().Key(enabled).Style(s.Width(96), s.Height(30), s.NoShrink(true), s.Radius(5), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.Align(s.Center), s.Justify(s.Center)).Label(label).Description(description).Disabled(!enabled)
	if enabled {
		// OnCancel belongs to one window. Do not pick up its replacement,
		// even at the same account ID, between press and release.
		// A fresh button owns a single callback for its entire lifetime.
		// Losing focus during a press must invalidate it even after Tab back.
		interrupted := false
		visible := header.InView(ui.InViewOptions{Amount: .95})
		b.OnPress(func(down bool) {
			if down {
				interrupted = false
			}
		}).OnFocusLeave(func() { interrupted = true }).OnKey(func(ev ui.KeyEvent) bool {
			if ev.Key == ui.KeyEnter {
				if ev.Repeat {
					return true
				}
				interrupted = false
			}
			return false
		}).OnClick(func() {
			// A roster change may arrive before the release is processed.
			// Reject it and retire the stale controls before another press.
			if !key.current(a) || (key.accountID != "" && a.Account.Desktop.OnCancel == nil) {
				Refresh()
				return
			}
			if interrupted || !b.Focused() || !c.WindowActive().Peek() || c.WindowHidden().Peek() {
				return
			}
			// Reveal a scrolled-off keyboard target before accepting a fresh activation.
			if !visible.Peek() {
				header.ScrollIntoView(ui.ScrollIntoViewOptions{})
				return
			}
			end()
			Refresh()
		})
		highlight := s.Of(s.Background(colField), s.BorderColor(colBlue))
		b.Style(s.Hover(highlight), s.Focused(highlight))
	}
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(colTxt), s.NoWrap(true)).PassThrough(true)
	})
}
