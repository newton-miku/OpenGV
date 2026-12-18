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

func (p *AccountPage) desktopSettings() {
	d := &p.Desktop
	appSection(func() {
		if d.OnMode == nil {
			if d.Status != "" {
				ui.Text(d.Status).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
			}
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.Padding(8), s.Radius(5), s.Background(colField)).Children(func() {
			label := "已关闭"
			switch d.Mode {
			case AccountReceiveAsk:
				label = "逐次确认"
			case AccountReceiveTrusted:
				label = "同账号免密"
			}
			if d.Applying {
				label = "正在更新"
			}
			ui.Text("本机公网接收："+label).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Text("免密仅用于同账号远控。观看模式每次都需在本机同意，只共享画面，不共享声音、键鼠或文件。关闭接收或切换确认方式会结束当前公网会话。").Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, choice := range []struct {
					mode  AccountReceiveMode
					label string
				}{
					{AccountReceiveOff, "关闭公网接收"}, {AccountReceiveAsk, "逐次确认"}, {AccountReceiveTrusted, "开启同账号免密"},
				} {
					var action func()
					if d.Mode != choice.mode && (choice.mode == AccountReceiveOff || (!p.Busy && !d.Applying)) {
						action = func() { d.OnMode(choice.mode) }
					}
					accountButton(choice.label, action, false)
				}
			})
			if d.Status != "" {
				ui.Text(d.Status).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
			}
		})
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
