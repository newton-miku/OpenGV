package desktopui

import "github.com/egoist/mygo/ui"

// PartnerWindow is the native, independently closable window hosting one form.
// The form and window are accessed only on the UI thread.
type PartnerWindow interface {
	Focus()
	Close()
}

// A credential must never follow a changed target or controller login. The
// generation distinguishes logout/login even with the same account and ID.
type partnerBinding struct {
	id, username, selfID string
	loginGeneration      uint64
}

func (a *App) partnerBinding() partnerBinding {
	return partnerBinding{assistID(a.RemotePartnerID), a.Account.Username, a.DisplayDeviceID(), a.Account.loginGeneration}
}

// The only home-side credential is the temporary code of an explicit paste.
// Move it once to the matching form. Typed permanent passwords stay there.
type pastedPartnerCode struct {
	partnerBinding
	code string
}

// AssistancePartner holds one attempt, not a credential store. A stale
// window can neither submit nor clear a newer attempt.
type AssistancePartner struct {
	app *App
	partnerBinding
	window   PartnerWindow
	password string
}

func (a *App) partnerBlockReason(id string) string {
	switch {
	case a.outboundBlocked():
		return outboundLockMessage
	case a.AssistDemo:
		return "设备 ID 寻址尚未接入，可使用下方的「输入地址连接」。"
	case id == "":
		return "请输入 9 位伙伴设备 ID。"
	case id == a.DisplayDeviceID():
		return "输入的是本机设备 ID。"
	}
	for _, d := range a.Account.Devices {
		if assistID(d.ID) == id {
			return "同账号设备请从「我的设备」进入详情页后发起远控，无需协助密码。"
		}
	}
	if !a.Account.Configured || a.Account.Username == "" || a.Account.Desktop.OnConnectID == nil {
		return "主控端请先登录；接收方无需登录，可直接通过设备 ID 接收。"
	}
	if a.Account.Busy || a.Account.Desktop.OnCancel != nil || a.Account.Desktop.OutgoingID != "" {
		return "已有连接或账号操作正在处理，请稍后重试。"
	}
	return ""
}

func (a *App) submitAssist() {
	binding := a.partnerBinding()
	if reason := a.partnerBlockReason(binding.id); reason != "" {
		a.DismissAssistancePartner()
		a.assistStatus = reason
		return
	}
	if old := a.partnerForm; old != nil {
		if old.partnerBinding == binding {
			if old.window != nil {
				old.window.Focus()
			}
			return
		}
		old.dismiss()
	}
	paste := a.partnerPaste
	a.partnerPaste = pastedPartnerCode{}
	if a.OpenAssistancePartner == nil {
		a.assistStatus = "协助验证窗口不可用，未发起连接。"
		return
	}
	f := &AssistancePartner{app: a, partnerBinding: binding}
	if paste.partnerBinding == binding {
		f.password = paste.code
	}
	a.partnerForm, a.assistStatus = f, ""
	w := a.OpenAssistancePartner(f)
	if a.partnerForm != f { // A native close can arrive during construction.
		if w != nil {
			w.Close()
		}
		return
	}
	if w == nil {
		f.Closed()
		a.assistStatus = "协助验证窗口不可用，未发起连接。"
		return
	}
	f.window = w
}

func (a *App) partnerTargetEdited() {
	a.DismissAssistancePartner()
	a.assistStatus = ""
}

// DismissAssistancePartner handles navigation and hiding/closing the main
// window. It never requests access to the remote device.
func (a *App) DismissAssistancePartner() {
	a.partnerPaste = pastedPartnerCode{}
	if f := a.partnerForm; f != nil {
		f.dismiss()
	}
}

// Main-window frames include account and inbound-session updates. Submit
// also rechecks even when there was no intervening frame.
func (a *App) refreshAssistancePartner() {
	if p := a.partnerPaste; p.code != "" && (p.partnerBinding != a.partnerBinding() || a.partnerBlockReason(p.id) != "") {
		a.partnerPaste = pastedPartnerCode{}
	}
	if f := a.partnerForm; f != nil {
		if reason := f.blockReason(); reason != "" {
			a.assistStatus = reason
			f.dismiss()
		}
	}
}

func (f *AssistancePartner) blockReason() string {
	if f.partnerBinding != f.app.partnerBinding() {
		return "设备或登录身份已更改，请重新核对伙伴设备 ID。"
	}
	return f.app.partnerBlockReason(f.id)
}

// Closed is also called by the native close button and parent-window teardown.
func (f *AssistancePartner) Closed() {
	f.password, f.window = "", nil
	if f.app.partnerForm == f {
		f.app.partnerForm = nil
	}
}

func (f *AssistancePartner) dismiss() {
	w := f.window
	f.Closed() // Invalidate first; a late close must not affect the next form.
	if w != nil {
		w.Close()
	}
}

func (f *AssistancePartner) submit(usePassword bool) {
	a := f.app
	if a.partnerForm != f {
		return
	}
	if reason := f.blockReason(); reason != "" {
		a.assistStatus = reason
		f.dismiss()
		return
	}
	var password string
	if usePassword {
		password = f.password
		if password == "" {
			return // An empty field is not consent to the passwordless path.
		}
	}
	w := f.window
	f.Closed() // Consume once before dispatch, without running native close callbacks first.
	if w != nil {
		defer w.Close()
	}
	a.assistStatus = ""
	a.Account.Desktop.OnConnectID(f.id, password)
}

func (f *AssistancePartner) View(c *ui.Context) {
	if f.app.partnerForm != f {
		return
	}
	c.OnShortcut(0, ui.KeyEscape, f.dismiss)
	ui.Column(c).Fill().Padding(20).Gap(10).AlignItems(ui.Stretch).Background(colWhite).Children(func() {
		ui.Text(c, "伙伴设备 ID").FontSize(12).TextColor(colTxt2)
		ui.Text(c, formatAssistID(f.id)).FontSize(24).Bold().TextColor(colTxt).SingleLine()
		ui.Text(c, "可输入对方提供的临时验证码或已设置的永久密码，也可请求对方手动同意。").FontSize(13).TextColor(colTxt2).FillWidth()
		passwordSubmit := func() { f.submit(true) }
		accountInput(c.Key("partner-password"), &f.password, "临时验证码或永久密码", true, passwordSubmit)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if f.password == "" {
				passwordSubmit = nil
			}
			accountButton(c.Key("use-password"), "使用密码连接", passwordSubmit, true)
			accountButton(c.Key("request-consent"), "等待对方同意", func() { f.submit(false) }, false)
			ui.Spacer(c)
			accountButton(c.Key("cancel"), "取消", f.dismiss, false)
		})
	})
}
