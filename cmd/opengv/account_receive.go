package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// A preference belongs to one enrollment at one broker. It contains neither
// a login secret nor an authority to accept an invitation.
func accountReceivePath(dir, origin, username, deviceID string) string {
	if dir == "" || username == "" || !desktopDeviceID(deviceID) {
		return ""
	}
	key := sha256.Sum256([]byte(origin + "\x00" + username + "\x00" + deviceID))
	return filepath.Join(dir, "OpenGV", "account-receive", fmt.Sprintf("%x.v1", key))
}

// Older clients chose Ask on login and Off on restore without writing a
// preference. Only absence gets the new default. Never promote a saved Ask
// or interpret an unreadable or unrecognized record as consent.
func loadAccountReceive(path string) (enabled bool, resume desktopui.AccountReceiveMode, err error) {
	if path == "" {
		return false, desktopui.AccountReceiveAsk, os.ErrInvalid
	}
	// A missing record is distinct from an inaccessible preferences folder
	// or a non-regular record (including a dangling link).
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, desktopui.AccountReceiveAsk, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, desktopui.AccountReceiveDefault, nil
	}
	if err != nil {
		return false, desktopui.AccountReceiveAsk, err
	}
	if !info.Mode().IsRegular() {
		return false, desktopui.AccountReceiveAsk, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return false, desktopui.AccountReceiveAsk, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16))
	if err != nil {
		return false, desktopui.AccountReceiveAsk, err
	}
	switch string(b) {
	case "trusted":
		return true, desktopui.AccountReceiveTrusted, nil
	case "ask":
		return true, desktopui.AccountReceiveAsk, nil
	case "off-trusted":
		return false, desktopui.AccountReceiveTrusted, nil
	case "off-ask":
		return false, desktopui.AccountReceiveAsk, nil
	default:
		return false, desktopui.AccountReceiveAsk, os.ErrInvalid
	}
}

func saveAccountReceive(path string, enabled bool, resume desktopui.AccountReceiveMode) error {
	if path == "" {
		return os.ErrInvalid
	}
	var value string
	switch resume {
	case desktopui.AccountReceiveAsk:
		value = "ask"
	case desktopui.AccountReceiveTrusted:
		value = "trusted"
	default:
		return os.ErrInvalid
	}
	if !enabled {
		value = "off-" + value
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".receive-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(value)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (d *accountDesktopController) rememberReceiving() {
	v := &d.app.Account.Desktop
	if err := saveAccountReceive(d.receivePath, v.ReceiveOnLogin, v.ResumeMode); err != nil {
		if d.unsavedReceive == nil {
			d.unsavedReceive = make(map[string]bool)
		}
		d.unsavedReceive[d.receivePath] = true
		v.ReceiveNotice = "接收设置未能保存，重启客户端后可能恢复之前的设置。请在「设置 → 安全」重试。"
		return
	}
	delete(d.unsavedReceive, d.receivePath)
	v.ReceiveNotice = ""
}

func (d *accountDesktopController) applyLoginReceiving(expires time.Time) {
	v := &d.app.Account.Desktop
	if d.ctx.Err() != nil || d.api == nil || !account.ValidSecret(d.login.token) || !time.Now().Before(expires) ||
		d.app.Account.Username == "" || d.app.CurrentDeviceID() != d.login.deviceID || !desktopDeviceID(d.login.deviceID) {
		return
	}
	if d.unsavedReceive[d.receivePath] {
		v.ResumeMode, v.ReceiveOnLogin = desktopui.AccountReceiveAsk, false
		v.ReceiveNotice = "上次接收设置未能保存，已关闭接收。请在「设置 → 安全」重新选择。"
		return
	}
	enabled, resume, err := loadAccountReceive(d.receivePath)
	v.ResumeMode, v.ReceiveOnLogin = resume, enabled
	if err != nil {
		v.ReceiveNotice = "接收设置读取失败，已关闭接收。请在「设置 → 安全」重新选择。"
		return
	}
	if enabled {
		d.applyReceiveMode(resume)
	}
}
