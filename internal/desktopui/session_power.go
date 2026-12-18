package desktopui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
)

// Power actions end the session, so neither runs on a menu click: the menu only
// opens this dialog and the request leaves the machine after the user confirms.

// askPower records the pending action and opens the confirmation dialog.
func (s *Session) askPower(action power.Action) {
	if s.powerHandler(action) == nil {
		return
	}
	s.powerOpen = true
	s.powerAction = action
}

// Resolve the current callback and recheck the menu's restrictions on open,
// repaint and confirmation. An unknown action has no handler.
func (s *Session) powerHandler(action power.Action) func() {
	var run func()
	switch action {
	case power.Restart:
		run = s.OnRestartDevice
	case power.Shutdown:
		run = s.OnShutdownDevice
	}
	if blocked, _ := s.powerBlocked(run); blocked {
		return nil
	}
	return run
}

// powerBlocked explains why an entry cannot be used. The menu keeps both entries
// visible: a missing item reads as "OpenGV cannot do this at all", while a
// disabled item that says why stays honest about what is missing.
func (s *Session) powerBlocked(run func()) (bool, string) {
	switch {
	case s.Ended:
		return true, "会话已结束"
	case s.ViewOnly:
		return true, "仅观看的会话不能操作被控端电源"
	case run == nil:
		return true, "当前控制端没有电源通道"
	}
	return false, ""
}

// Disabled items still explain why a power command isn't available.
func powerItem(sub *ui.Menu, s *Session, label string, cmd power.Action, run func()) {
	blocked, reason := s.powerBlocked(run)
	item := sub.Item(label).Disabled(blocked)
	if blocked {
		item.Tooltip(reason)
		return
	}
	item.OnClick(action(func() { s.askPower(cmd) }))
}

// confirmPower delivers the request and closes the dialog. The status line is
// filled by the peer's result, so nothing here claims the machine went down:
// that message could not arrive, because the machine is already off.
func (s *Session) confirmPower(action power.Action) {
	if !s.powerOpen || s.powerAction != action {
		return
	}
	run := s.powerHandler(action)
	s.closePower()
	if run != nil {
		run()
	}
}

func (s *Session) closePower() {
	s.powerOpen = false
	s.powerAction = 0
}

// Keep the pending action bound to the button which received the press.
// Changing the pending action unmounts that button, even in the same dialog.
func (s *Session) powerDialog() {
	c := ui.Current()
	open := boolSignal(&s.powerOpen)
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			s.closePower()
		}
	})
	ui.Watch(revision, func(_, _ uint64) {
		if s.powerOpen && s.powerHandler(s.powerAction) == nil {
			s.closePower()
			open.Set(false)
			Refresh()
		}
	})
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(style.Background(style.RGBA(0, 0, 0, .32)))
		panel.Label(func() string { revision(); return s.powerAction.Label() + "被控端" }).Style(
			style.Width(func() float32 { return min(420, max(1, c.Size().Get().Width-32)) }),
			style.Height(func() float32 { return min(296, max(1, c.Size().Get().Height-32)) }),
			style.Radius(8), style.Overflow(style.Clip), style.Background(colWhite))
		ui.DynamicOn(func() power.Action { revision(); return s.powerAction }, func(action power.Action) {
			if action == 0 {
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16), style.Gap(10), style.Align(style.Stretch)).Children(func() {
				ui.Text(func() string { revision(); return action.Label() + " · " + s.peerLabel() }).Style(style.FontSize(18), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Width(style.Fill), style.NoShrink(true), style.SingleLine(true)).TruncateMiddle().Tooltip(func() string { revision(); return s.peerLabel() })
				body := ui.ScrollView().Key("power-body").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).KeepScrollbars(true)
				body.Style(style.Padding(0, 12, 0, 0), style.Gap(10)).Children(func() {
					ui.Text("被控端将在 "+power.DelayText()+"后"+action.Label()+"，远控连接会立即中断，本次会话到此结束。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
					ui.Text("连接断开后不会再有回执，所以本机不会显示「已"+action.Label()+"」；OpenGV 只如实显示被控端「已受理」或「已拒绝」。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
					ui.Text(power.AbortHint).Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
				})
				ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Justify(style.End), style.Align(style.Center), style.Gap(8)).Children(func() {
					accountButton("取消", func() { s.closePower() }, false)
					// A press on one action must not carry over to its replacement.
					accountButton("确认"+action.Label(), func() { s.confirmPower(action) }, true)
				})
			})
		})
	})
}
