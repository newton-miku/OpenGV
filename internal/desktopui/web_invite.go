package desktopui

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// WebInviteStatus belongs only to the foreground invitation. The secret URL
// exists solely while it can be copied; it is never displayed, saved or logged.
type WebInviteStatus struct {
	State, URL, Message string
	Stop                func(WebInviteStop)
	resultHidden        bool // a dismissed terminal result stays hidden on every page
}

type WebInviteStop uint8

const (
	WebInviteByOwner WebInviteStop = iota
	WebInviteRoleConflict
)

func (a *App) webInviteBusy() bool {
	return a.WebInvite.State != "" && a.WebInvite.State != "closed"
}

// WebInviteBlockReason is the create-only guard. It does not stop a listener
// or an existing invitation to make room for another role.
func (a *App) WebInviteBlockReason() string {
	if a.webInviteBusy() {
		return "请先结束本次网页邀请。"
	}
	return a.ShareInviteRoleBlockReason()
}

// Invited is the only live phase in which the owner may copy the existing link.
func (a *App) shareInviteBlockReason() string {
	if reason := a.ShareInviteRoleBlockReason(); reason != "" {
		return reason
	}
	if a.webInviteBusy() && (a.WebInvite.State != "invited" || a.WebInvite.URL == "") {
		return a.WebInvite.caption()
	}
	return ""
}

// ShareInviteRoleBlockReason checks current role conflicts independently of the invite phase.
func (a *App) ShareInviteRoleBlockReason() string {
	switch {
	case a.AssistDemo:
		return "演示模式不能分享邀请链接。"
	case a.OnCreateWebInvite == nil:
		return "未找到网页协助配置，请联系管理员或将 opengv-webinvite.json 放在程序旁。"
	case a.pendingAssistance() != nil || a.WebInviteRoleOccupied():
		return "请先处理本机当前的协助请求或会话，再分享邀请链接。"
	default:
		return ""
	}
}

// WebInviteRoleOccupied only consults other live sessions; it must not revoke
// a round because of its own active session. A merely listening LAN or
// device-ID receiver is not a conflict: the process-wide session role already
// lets only one incoming session run. Pending account requests remain a
// distinct higher-priority consent source until someone accepts one.
func (a *App) WebInviteRoleOccupied() bool {
	return a.assistReceiver.Session != nil ||
		a.accountAssistance.Session != nil || a.Account.Desktop.OutgoingID != "" || a.Account.Desktop.OnCancel != nil ||
		(a.LANSessionWindows != nil && len(a.LANSessionWindows()) != 0)
}

// Unlike a LAN snapshot, this source has no public address or assistance code.
func (a *App) SetWebAssistanceStatus(request *AssistanceRequest, session *AssistanceSession, elapsed time.Duration) {
	previousRequest, previousSession := a.pendingAssistance(), a.activeAssistance().Session
	a.webAssistance = AssistanceStatus{Request: request, Session: session, Elapsed: elapsed}
	a.refreshAssistance(previousRequest, previousSession)
}

func (s WebInviteStatus) caption() string {
	switch s.State {
	case "creating":
		return "正在生成邀请链接…"
	case "invited":
		return "等待受邀者加入（最多 5 分钟）"
	case "preparing":
		return "受邀者已加入，正在准备本机审批…"
	case "waiting":
		return "网页协助正在等待本机审批"
	case "negotiating":
		return "本机已同意，正在建立网页连接…"
	case "connected":
		return "网页协助已连接 · 受邀浏览器可观看并控制本机"
	case "stopping":
		return "正在结束本次网页邀请…"
	case "closed":
		return s.Message
	default:
		return "本次邀请处理中，请稍后再分享。"
	}
}

func (s WebInviteStatus) stopAction() func() {
	if s.Stop == nil || s.State == "stopping" {
		return nil
	}
	return func() { s.Stop(WebInviteByOwner) }
}

// An invitation is revocable from every regular page, including the home page.
// Once connected, the global receiver overview/sidebar already owns its Stop.
func (a *App) webInviteIndicator() {
	s := a.WebInvite
	result := s.State == "closed" && s.Message != "" && !s.resultHidden
	var note, actionLabel string
	var action func()
	switch {
	case a.webAssistance.Session != nil:
		return
	case result:
		note, actionLabel = s.Message, "收起邀请通知"
		action = func() {
			if a.WebInvite.State == "closed" && a.WebInvite.Message == s.Message {
				a.WebInvite.resultHidden = true
			}
		}
	case a.webInviteBusy():
		note = s.caption()
		if s.Message != "" && (s.State == "invited" || s.State == "creating" || s.State == "preparing" || s.State == "waiting") {
			note = s.Message
		}
		actionLabel, action = "撤销网页邀请", s.stopAction()
		if s.State == "connected" {
			actionLabel = "结束网页协助"
		}
	case a.Nav == navRemote && !a.AssistDemo && a.OnCreateWebInvite != nil:
		// Show a conflict only while it prevents sharing; the healthy idle page has no bar.
		note = a.ShareInviteRoleBlockReason()
	default:
		return
	}
	if note == "" {
		return
	}
	ui.Row().Role(ui.RoleStatus).Label("邀请状态").Description(note).Style(style.Width(style.Fill), style.MinHeight(38), style.NoShrink(true), style.Padding(3, 14), style.Gap(8), style.Align(style.Center), style.Background(colBluePale)).Children(func() {
		ui.Text(note).Style(style.FontSize(12), style.TextColor(colTxt), style.Grow(1), style.Basis(0), style.MinWidth(0))
		if actionLabel != "" {
			accountButton(actionLabel, action, false)
		}
	})
}
