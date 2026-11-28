package desktopui

// localAssistSwitch binds the home 允许他人远程协助 switch to device-ID
// receiving, the channel the displayed ID and 验证码 belong to: the guest
// lease while signed out, the account receiver once signed in. LAN assistance
// is an independent listener managed in 设置 → 安全, so neither blocks the
// other. Builds without an account service (and the demo) keep LAN here so
// there is still one obvious control.
func (a *App) localAssistSwitch() (bool, func()) {
	p := &a.Account
	switch {
	case a.AssistDemo || !p.Configured:
		return a.RemoteAssistEnabled, a.assistanceToggle()
	case p.Username == "":
		g := &p.Desktop.Guest
		if g.OnSet == nil || g.Busy || (p.Busy && !g.Enabled) {
			return g.Enabled, nil
		}
		return g.Enabled, func() { g.OnSet(!g.Enabled) }
	default:
		d := &p.Desktop
		on := d.Mode != AccountReceiveOff
		if d.OnMode == nil || d.Applying || (p.Busy && !on) {
			return on, nil
		}
		next := AccountReceiveAsk
		if on {
			next = AccountReceiveOff
		}
		return on, func() { d.OnMode(next) }
	}
}

// ShareDeviceCredentials returns only the ID and current temporary code that
// belong to the active device-ID receiver. Never send a LAN code, a stale
// code during rotation, or a permanent password with a web invitation.
// Read on the UI thread at the time of each explicit clipboard write.
func (a *App) ShareDeviceCredentials() (id, temporary string) {
	if !a.Account.Configured || a.AssistDemo {
		return "", ""
	}
	id = a.CurrentDeviceID()
	d := &a.Account.Desktop
	if id == "" || (a.Account.Username != "" && (d.Mode == AccountReceiveOff || d.Applying)) {
		return "", "" // A displayed account ID is not necessarily receiving.
	}
	if (a.Account.Username == "" && d.Guest.PasswordBusy) || (a.Account.Username != "" && d.IDPasswordBusy) {
		return id, ""
	}
	if d.ReadTemporaryForShare != nil {
		return id, d.ReadTemporaryForShare(id)
	}
	code, _ := a.localAssistCode()
	return id, code
}

// localAssistCode is the secret a partner types after the device ID, with its
// refresh action when one is available. It is empty while receiving is off.
func (a *App) localAssistCode() (code string, rotate func()) {
	p := &a.Account
	switch {
	case a.AssistDemo || !p.Configured:
		if a.RemoteAssistEnabled {
			return a.RemoteAssistCode, nil
		}
	case p.Username == "":
		if g := p.Desktop.Guest; g.Enabled && !g.Busy && assistID(g.DeviceID) != "" {
			if !g.PasswordBusy {
				rotate = g.OnRotateTemporary
			}
			return g.Temporary, rotate
		}
	default:
		if d := p.Desktop; d.Mode != AccountReceiveOff && !d.Applying {
			if !d.IDPasswordBusy {
				rotate = d.OnRotateIDPassword
			}
			return d.IDTemporary, rotate
		}
	}
	return "", nil
}
