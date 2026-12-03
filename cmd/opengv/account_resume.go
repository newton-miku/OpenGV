package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
)

type accountVault interface {
	Load() (accountsession.Record, error)
	Save(accountsession.Record) error
	Clear() error
}

func openAccountVault(origin string) accountVault {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	vault, err := accountsession.New(filepath.Join(dir, "OpenGV", "account-sessions"), origin)
	if err != nil {
		return nil
	}
	return vault
}

func (c *accountController) remember(result account.LoginResult) error {
	if c.vault == nil {
		return accountsession.ErrUnsupported
	}
	err := c.vault.Save(accountsession.Record{Token: result.Token, Username: result.Snapshot.Username,
		DeviceID: result.Snapshot.DeviceID, ExpiresAt: result.ExpiresAt})
	if err != nil {
		// Do not silently fall back to a previous account on the next start.
		err = errors.Join(err, c.vault.Clear())
	}
	return err
}

func (c *accountController) forgetAccount() error {
	if c.vault != nil {
		return c.vault.Clear()
	}
	return nil
}

func (c *accountController) stopRestore() {
	if c.cancelRestore != nil {
		c.cancelRestore()
		c.cancelRestore = nil
	}
}

func (c *accountController) useAccount(token string, expires time.Time, snapshot account.Snapshot, restored bool) {
	c.guestDisplay.stop()
	c.token, c.deviceID, c.expiresAt = token, snapshot.DeviceID, expires
	c.profile.setTarget(&profileTarget{ctx: c.ctx, token: token, expires: expires})
	c.showSnapshot(snapshot)
	if c.desktop != nil {
		c.desktop.signIn(token, snapshot.DeviceID)
		if !restored {
			// An interactive login retains the existing default (ask every time).
			c.desktop.setMode(desktopui.AccountReceiveAsk)
		}
	}
	c.startPoll()
}

func (c *accountController) restoreAccount() {
	if c.ctx.Err() != nil || c.token != "" || c.cancelRestore != nil {
		return
	}
	if c.vault == nil {
		c.showGuestIdentity()
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.cancelRestore = cancel
	post := func(f func()) {
		c.publish(func() {
			if ctx.Err() == nil {
				f()
			}
		})
	}
	c.authWorkers.Go(func() {
		record, err := c.vault.Load()
		if err != nil {
			post(func() {
				c.stopRestore()
				if errors.Is(err, accountsession.ErrExpired) {
					_ = c.forgetAccount()
					c.page.Message = account.ErrSession.Error()
				} else if !errors.Is(err, os.ErrNotExist) {
					c.page.Message = "读取已保存的登录失败，请重新登录。"
				}
				c.showGuestIdentity()
			})
			return
		}
		for ctx.Err() == nil {
			var snapshot account.Snapshot
			var err error
			if !time.Now().Before(record.ExpiresAt) {
				err = account.ErrSession
			} else {
				snapshot, err = c.api.Devices(ctx, record.Token)
			}
			if err == nil || errors.Is(err, account.ErrSession) {
				post(func() {
					c.stopRestore()
					if err != nil || !time.Now().Before(record.ExpiresAt) ||
						snapshot.Username != record.Username || snapshot.DeviceID != record.DeviceID {
						_ = c.forgetAccount()
						c.page.Message = account.ErrSession.Error()
						c.showGuestIdentity()
						return
					}
					c.page.Message = ""
					c.useAccount(record.Token, record.ExpiresAt, snapshot, true)
				})
				return
			}
			post(func() { c.page.Message = "账户服务暂不可用，正在重试恢复登录。" })
			delay := min(account.HeartbeatPeriod, time.Until(record.ExpiresAt))
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	})
}
