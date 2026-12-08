package desktopui

import (
	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
)

// Power actions end the session, so neither runs on a menu click: the menu only
// opens this dialog and the request leaves the machine after the user confirms.

// askPower records the pending action and opens the confirmation dialog.
func (s *Session) askPower(action power.Action) {
	if s.Ended || s.powerHandler(action) == nil {
		return
	}
	s.powerOpen = true
	s.powerAction = action
}

// powerHandler picks the callback for an action, so the menu, the dialog and the
// confirm path all agree on which request they are talking about.
func (s *Session) powerHandler(action power.Action) func() {
	if action == power.Shutdown {
		return s.OnShutdownDevice
	}
	return s.OnRestartDevice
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

// powerItem keeps both menu entries identical: disabled with a reason, or opens
// the dialog. Chosen() on a disabled item is false, so a blocked entry can never
// fall through to the request.
func powerItem(sub *ui.Menu, s *Session, label string, action power.Action, run func()) {
	blocked, reason := s.powerBlocked(run)
	item := sub.Item(label).Disabled(blocked)
	if blocked {
		item.Tooltip(reason)
		return
	}
	if item.Chosen() {
		s.askPower(action)
	}
}

// confirmPower delivers the request and closes the dialog. The status line is
// filled by the peer's result, so nothing here claims the machine went down:
// that message could not arrive, because the machine is already off.
func (s *Session) confirmPower(action power.Action) {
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

// powerDialog is the confirmation dialog. It is rebuilt from Session state, so a
// repaint keeps naming the same action and never silently switches to the other.
func (s *Session) powerDialog(c *ui.Context) {
	if !s.powerOpen {
		return
	}
	action := s.powerAction
	if action == 0 || s.powerHandler(action) == nil || s.Ended {
		// The channel disappeared while the dialog was open; a confirm button
		// that cannot deliver anything would be a lie.
		s.closePower()
		return
	}
	w, h := c.Size()
	ui.DialogBase(c, &s.powerOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label(action.Label()+"被控端").Size(min(420, max(1, w-32)), min(296, max(1, h-32))).Radius(8).Clip().Background(colWhite)
		ui.Column(c).Fill().Padding(16).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, action.Label()+" · "+s.peerLabel()).FontSize(18).Bold().TextColor(colTxt).FillWidth()
			ui.Text(c, "被控端将在 "+power.DelayText()+"后"+action.Label()+"，远控连接会立即中断，本次会话到此结束。").FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Text(c, "连接断开后不会再有回执，所以本机不会显示「已"+action.Label()+"」；OpenGV 只如实显示被控端「已受理」或「已拒绝」。").FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Text(c, power.AbortHint).FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Spacer(c)
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
				accountButton(c.Key("power-cancel"), "取消", func() { s.closePower() }, false)
				accountButton(c.Key("power-confirm"), "确认"+action.Label(), func() { s.confirmPower(action) }, true)
			})
		})
	})
	if !s.powerOpen || s.powerAction != action {
		// Dismissed by Escape, by the backdrop, or by a newer request: a stale
		// action must not linger for the next repaint.
		s.powerAction = 0
	}
}
