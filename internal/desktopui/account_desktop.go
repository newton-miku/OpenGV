package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type AccountReceiveMode uint8

const (
	AccountReceiveOff AccountReceiveMode = iota
	AccountReceiveAsk
	AccountReceiveTrusted

	AccountReceiveDefault = AccountReceiveTrusted
)

type DesktopWindowPhase uint8

const (
	DesktopWaiting DesktopWindowPhase = iota // No rendered frame yet; ID distinguishes idle.
	DesktopStreaming
	DesktopEnded // Session ended; the child may still be showing an error.
)

// AccountDesktopControls contains only UI state; credentials and receive
// policy leases are not held by the view.
type AccountDesktopControls struct {
	Mode             AccountReceiveMode
	ResumeMode       AccountReceiveMode // Last enabled policy, including when the switch is off.
	ReceiveOnLogin   bool               // Can remain enabled if the current lease failed.
	ReceiveNotice    string             // Preference errors outlive lease updates.
	Applying         bool
	Status, Outgoing string
	OutgoingID       string // Set only while the child is open.
	OutgoingTargetID string // Also scopes a retained terminal notice.
	OutgoingPhase    DesktopWindowPhase
	OutgoingWatch    bool
	// DirectoryPreview returns an image only for the currently live directory session.
	DirectoryPreview            func(deviceID string) ui.ImageSource
	OnMode                      func(AccountReceiveMode)
	OnConnect, OnWatch          func(id string)
	OnShow                      func(id string) error
	ShowError                   string
	OnCancel                    func()
	OnConnectID                 func(id, password string)
	ReadTemporaryForShare       func(deviceID string) string // UI thread, explicit clipboard action only.
	IDTemporary                 string
	IDPermanent, IDPasswordBusy bool
	IDPasswordStatus            string
	OnRotateIDPassword          func()
	OnSetIDPassword             func(password string)
	idShowTemporary             bool
	idNewPermanent              string
	Guest                       GuestDesktopControls
	GuestLookupPending          bool
	GuestLookupNotice           string
	GuestDisplayID              string // Broker-issued, display-only; survives ending a guest lease.
}

// GuestDesktopControls exposes only the information shown to this receiver.
type GuestDesktopControls struct {
	Enabled, Busy               bool
	DeviceID, Temporary, Status string
	OnSet                       func(bool)
	OnRotateTemporary           func()
	Permanent, PasswordBusy     bool
	PasswordStatus              string
	OnSetPassword               func(string)
	showTemporary               bool
	guestNewPermanent           string
}

func (d *AccountDesktopControls) receiveSummary() string {
	if d.Applying {
		if d.Mode == AccountReceiveOff {
			return "正在关闭接收…"
		}
		return "正在更新接收设置…"
	}
	switch d.Mode {
	case AccountReceiveAsk:
		return "同账号远控 · 逐次确认"
	case AccountReceiveTrusted:
		return "同账号远控 · 免密"
	default:
		return "远程接收已关闭"
	}
}

// A press on a previous login or a superseded policy must not authorize
// receiving. Stopping an active receiver remains possible during transitions.
func (p *AccountPage) receiveAction(want AccountReceiveMode) func() {
	d := &p.Desktop
	allowed := func() bool {
		if !p.Configured || p.Username == "" || d.OnMode == nil {
			return false
		}
		if want == AccountReceiveOff {
			return d.Mode != AccountReceiveOff || d.ReceiveOnLogin || d.ReceiveNotice != ""
		}
		return !p.Busy && !d.Applying && (want != d.Mode || d.ReceiveNotice != "")
	}
	if !allowed() {
		return nil
	}
	login, mode, resume := p.loginGeneration, d.Mode, d.ResumeMode
	return func() {
		if p.loginGeneration == login && d.Mode == mode && d.ResumeMode == resume && allowed() {
			d.OnMode(want)
		}
	}
}

func (p *AccountPage) receiveLoginNotice() {
	if p.Configured && p.Desktop.OnMode != nil && p.Username == "" {
		ui.Text("登录或恢复登录后，默认允许同账号设备免密远控。可在「设置 → 安全」改为逐次确认或关闭。").Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTxt2))
	}
}

func (a *App) desktopSettings() {
	p := &a.Account
	d := &p.Desktop
	appSection(func() {
		if d.OnMode != nil {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(d.receiveSummary()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(colTxt))
				settingsAction("安全设置", func() {
					a.selectSettingsTab(settingsSecurityTab)
					a.setNav(navSettings)
				})
			})
		}
		d.receiveMessages()
	})

	ui.Show(func() bool {
		revision()
		return d.OnMode != nil && d.OnRotateIDPassword != nil
	}, p.idPasswordSettings)
	appSection(func() {
		if d.OnMode == nil {
			return
		}
		if d.Outgoing != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(d.Outgoing).Style(s.FontSize(12), s.TextColor(colTxt2), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				if d.OnCancel != nil {
					accountButton("关闭公网会话窗口", d.OnCancel, false)
				}
			})
		}
	})
}

func (d *AccountDesktopControls) receiveMessages() {
	for _, text := range []string{d.ReceiveNotice, d.Status} {
		if text != "" {
			ui.Text(text).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
		}
	}
}
