package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"opengv/internal/desktopui"
)

// Read from the live verifier, not a one-second display snapshot. The receiver
// may have consumed or expired its last code since the last UI update.
func (d *accountDesktopController) temporaryForShare(deviceID string) string {
	v := &d.app.Account.Desktop
	if d.receiver == nil || d.passwordBusy || deviceID == "" {
		return ""
	}
	if g := &v.Guest; d.login.token == "" && g.Enabled && !g.Busy && g.DeviceID == deviceID && d.guestStore != nil {
		g.Temporary = d.guestStore.Temporary()
		return g.Temporary
	}
	if d.login.token != "" && d.login.deviceID == deviceID && v.Mode != desktopui.AccountReceiveOff && !v.Applying && d.passwords != nil {
		v.IDTemporary = d.passwords.Temporary()
		return v.IDTemporary
	}
	return ""
}

func (d *accountDesktopController) refreshIDPasswords() {
	v := &d.app.Account.Desktop
	if d.passwords == nil {
		v.IDTemporary = ""
		v.IDPermanent = false
		return
	}
	v.IDTemporary = d.passwords.Temporary()
	v.IDPermanent = d.passwords.HasPermanent()
}
func (d *accountDesktopController) rotateIDPassword() {
	if d.passwords == nil || d.passwordBusy {
		return
	}
	d.passwords.Rotate()
	d.refreshIDPasswords()
}
func (d *accountDesktopController) setIDPassword(password string) {
	if d.passwords == nil || d.passwordBusy {
		return
	}
	p := d.passwords
	d.passwordPending = p
	d.passwordBusy = true
	d.app.Account.Desktop.IDPasswordBusy = true
	d.workers.Go(func() {
		err := p.SetPermanent(password)
		password = ""
		d.post(func() {
			d.passwordPending = nil
			d.passwordBusy = false
			v := &d.app.Account.Desktop
			v.IDPasswordBusy = false
			if d.passwords != p {
				return
			}
			v.IDPasswordStatus = "设备密码已更新"
			if err != nil {
				v.IDPasswordStatus = err.Error()
			}
			d.refreshIDPasswords()
		})
	})
}

// devicePasswordDir scopes local verifiers to the account service so a different
// broker never reuses the same files.
func devicePasswordDir() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	service := fmt.Sprintf("%x", sha256.Sum256([]byte(accountServerURL)))
	return filepath.Join(configDir, "OpenGV", "device-passwords", service), nil
}
func (d *accountDesktopController) guestPasswordStore() *idPasswords {
	if dir, err := devicePasswordDir(); err == nil {
		if p, err := newGuestIDPasswords(dir); err == nil {
			return p
		}
	}
	return newTemporaryIDPasswords()
}
func (d *accountDesktopController) refreshGuestPasswords() {
	g := &d.app.Account.Desktop.Guest
	if d.guestStore == nil {
		g.Permanent = false
		return
	}
	g.Temporary = d.guestStore.Temporary()
	g.Permanent = d.guestStore.HasPermanent()
}
func (d *accountDesktopController) rotateGuestPassword() {
	if d.guestStore == nil || d.passwordBusy {
		return
	}
	d.guestStore.Rotate()
	d.refreshGuestPasswords()
}
func (d *accountDesktopController) setGuestPassword(password string) {
	if d.guestStore == nil || d.passwordBusy {
		return
	}
	p := d.guestStore
	d.passwordPending = p
	d.passwordBusy = true
	d.app.Account.Desktop.Guest.PasswordBusy = true
	d.workers.Go(func() {
		err := p.SetPermanent(password)
		password = ""
		d.post(func() {
			d.passwordPending = nil
			d.passwordBusy = false
			g := &d.app.Account.Desktop.Guest
			g.PasswordBusy = false
			if d.guestStore != p {
				return
			}
			g.PasswordStatus = "访客长期密码已更新"
			if err != nil {
				g.PasswordStatus = err.Error()
			}
			d.refreshGuestPasswords()
		})
	})
}
