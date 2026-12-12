package desktopui

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// AssistanceRequest represents one pending connection; Decide never applies
// an answer to another request, even when both requests have the same address.
type AssistanceRequest struct {
	Peer       string
	WatchOnly  bool
	AppWindows bool
	FilesOnly  bool
	Public     bool
	ByID       bool
	WebInvite  bool
	Decide     func(bool) bool
}

// AssistanceSession describes one approved connection. Disconnect closes only it.
type AssistanceSession struct {
	Peer       string
	WatchOnly  bool
	FilesOnly  bool
	Public     bool
	ByID       bool
	WebInvite  bool
	Disconnect func()
}

// AssistanceStatus is a snapshot of the local receiver, delivered on the UI thread.
type AssistanceStatus struct {
	Enabled       bool
	Address, Code string
	Message       string
	Request       *AssistanceRequest
	Session       *AssistanceSession
	Elapsed       time.Duration
}

func (a *App) activeAssistance() AssistanceStatus {
	if a.accountAssistance.Session != nil {
		return a.accountAssistance
	}
	if a.webAssistance.Session != nil {
		return a.webAssistance
	}
	return a.assistReceiver
}

func (a *App) pendingAssistance() *AssistanceRequest {
	// This is an extra permission on the active LAN session, not an inbound connection.
	if r, s := a.assistReceiver.Request, a.assistReceiver.Session; r != nil && r.AppWindows {
		if !a.assistBusy && s != nil && !s.WatchOnly && s == a.activeAssistance().Session && s.Peer == r.Peer {
			return r
		}
		return nil
	}
	if a.outboundBlocked() {
		return nil
	}
	if r := a.accountAssistance.Request; r != nil {
		return r
	}
	if r := a.webAssistance.Request; r != nil {
		return r
	}
	if !a.assistBusy {
		return a.assistReceiver.Request
	}
	return nil
}

func (a *App) SetAssistanceStatus(s AssistanceStatus) {
	previousRequest, previousSession := a.pendingAssistance(), a.activeAssistance().Session
	if !s.Enabled || s.Code != a.assistReceiver.Code {
		a.assistCodeVisible = false
	}
	a.assistReceiver = s
	a.RemoteAssistEnabled, a.RemoteAssistCode = s.Enabled, s.Code
	a.assistBusy = false
	a.refreshAssistance(previousRequest, previousSession)
}

// SetAccountAssistanceStatus changes the public account session only. It never
// turns on the LAN receiver or replaces its code, address or switch state.
func (a *App) SetAccountAssistanceStatus(request *AssistanceRequest, session *AssistanceSession, elapsed time.Duration) {
	previousRequest, previousSession := a.pendingAssistance(), a.activeAssistance().Session
	a.accountAssistance = AssistanceStatus{Request: request, Session: session, Elapsed: elapsed}
	a.refreshAssistance(previousRequest, previousSession)
	if session != nil && a.webInviteBusy() && a.WebInvite.Stop != nil {
		a.WebInvite.Stop(WebInviteRoleConflict)
	}
}

func (a *App) refreshAssistance(previousRequest *AssistanceRequest, previousSession *AssistanceSession) {
	request, session := a.pendingAssistance(), a.activeAssistance().Session
	if request != previousRequest || session != previousSession {
		if request != nil || session != nil {
			a.closeSessionSwitcher()
		}
		a.assistCodeVisible = false
	}
	if request != previousRequest {
		a.assistConsentOpen = request != nil
		wasWindow := previousRequest != nil && previousRequest.AppWindows
		isWindow := request != nil && request.AppWindows
		if a.OnWindowConsent != nil && wasWindow != isWindow {
			a.OnWindowConsent(isWindow)
		}
		if request != nil {
			a.mainMenuOpen, a.deviceMenuOpen = false, false
			a.closeMoreTools()
		}
	}
	if session != previousSession {
		a.assistExpanded, a.assistEnding = session != nil, false
		if session != nil {
			a.AccessPassword, a.ConnectStatus = "", ""
			a.mainMenuOpen, a.deviceMenuOpen = false, false
			a.closeMoreTools()
		} else {
			if a.ConnectStatus == outboundLockMessage {
				a.ConnectStatus = ""
			}
			if a.assistStatus == outboundLockMessage {
				a.assistStatus = ""
			}
		}
	}
}

func (a *App) assistanceToggle() func() {
	if a.assistBusy || (!a.AssistDemo && a.OnSetAssistance == nil) {
		return nil
	}
	return func() { a.changeAssistance(!a.RemoteAssistEnabled) }
}

func (a *App) changeAssistance(on bool) {
	if a.assistBusy || a.RemoteAssistEnabled == on {
		return
	}
	a.assistCodeVisible, a.assistStatus = false, ""
	if a.accountAssistance.Request == nil && a.webAssistance.Request == nil {
		a.assistConsentOpen = false
	}
	if a.AssistDemo {
		a.RemoteAssistEnabled = on
		return
	}
	if a.OnSetAssistance != nil {
		a.assistBusy = true
		a.OnSetAssistance(on)
	}
}

func (a *App) disconnectAssistance(s *AssistanceSession) {
	if s == nil || s != a.activeAssistance().Session || a.assistanceStopping(s) || s.Disconnect == nil {
		return
	}
	a.assistEnding = true
	s.Disconnect()
}

func (a *App) assistanceIndicator(c *ui.Context) {
	if !a.assistBusy {
		return
	}
	label := "正在开启局域网协助…"
	if a.assistReceiver.Enabled {
		label = "正在停止局域网协助…"
	}
	ui.Row(c).FillWidth().Height(28).Shrink(0).PaddingX(14).AlignItems(ui.Center).Background(colBluePale).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(colTxt2).Grow(1).MinWidth(0).SingleLine()
	})
}

func (a *App) answerAssistance(r *AssistanceRequest, allow bool) {
	if r == nil || r != a.pendingAssistance() {
		return
	}
	queued := r.Decide != nil && r.Decide(allow)
	if r == a.pendingAssistance() {
		// DialogBase may already have closed on Escape. A busy receiver has
		// not recorded this decision; keep the same request available to retry.
		a.assistConsentOpen = r.Decide != nil && !queued
	}
}

func (a *App) assistanceConsent(c *ui.Context) {
	r := a.pendingAssistance()
	if r == nil || !a.assistConsentOpen {
		return
	}
	title, allow := "远程协助请求", "同意协助"
	scope := "同意后，对方可查看屏幕、听取声音并操作键鼠。"
	switch {
	case r.AppWindows:
		title, allow = "允许独立窗口远程？", "本次允许"
		scope = "对方可读取窗口标题、图标和被遮挡的内容，操作应用并调整窗口大小。桌面仍在共享，仅本次有效。"
	case r.WebInvite:
		title, allow = "网页协助请求", "同意网页协助"
		scope = "同意后，持有本次邀请的人可在浏览器中观看屏幕并操作键鼠。不共享声音、剪贴板或文件。"
	case r.Public && r.FilesOnly:
		title, allow = "同账号文件传输请求", "同意文件会话"
		scope = "同意仅建立本次文件会话，不开放文件或目录，也不共享屏幕、声音或键鼠。"
	case r.Public && r.WatchOnly:
		title, allow = "同账号观看请求", "同意观看"
		scope = "仅共享本机画面，不传声音。对方不能操作键鼠或传输文件。"
	case r.Public && r.ByID:
		title = "设备 ID 远控请求"
	case r.Public:
		title = "同账号公网远控请求"
	case r.WatchOnly:
		scope = "同意后，对方仅可观看屏幕和听取声音。"
	}
	width, _ := c.Size()
	panel := ui.DialogBase(c, &a.assistConsentOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label(title).Size(min(430, max(1, width-32)), 206).Radius(8).Background(colWhite).
			Shadow(0, 12, 30, 0, ui.RGBA(0, 0, 0, .22))
		ui.Column(c).Fill().Padding(20).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, title).FontSize(19).Bold().TextColor(colTxt)
			ui.Text(c, "来源："+r.Peer).FontSize(13).TextColor(colTxt).SingleLine()
			ui.Text(c, scope).FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Text(c, "请核对对方身份，仅批准你正在等待的连接。").FontSize(12).TextColor(colTxt2).FillWidth()
			ui.Spacer(c)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				deviceDialogButton(c.Key("deny"), "不同意", 90, 32, false, func() { a.answerAssistance(r, false) })
				deviceDialogButton(c.Key("allow"), allow, 104, 32, true, func() { a.answerAssistance(r, true) })
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		a.answerAssistance(r, false)
	}
}
