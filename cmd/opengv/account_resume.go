package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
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
	return c.forgetToken(c.token)
}

func (c *accountController) forgetToken(token string) error {
	if c.vault == nil {
		return nil
	}
	if v, ok := c.vault.(interface{ ClearIfToken(string) error }); ok {
		return v.ClearIfToken(token)
	}
	// Single-owner vaults without an atomic compare-and-clear.
	r, err := c.vault.Load()
	switch {
	case errors.Is(err, accountsession.ErrExpired):
		return c.vault.Clear()
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	case r.Token == token && token != "":
		return c.vault.Clear()
	}
	return nil
}

// Expire only the verified login (or the record being restored). Stop all
// local authority first, even when protected storage is unavailable.
func (c *accountController) expireLogin(token string) {
	if c.token != "" && c.token != token {
		return
	}
	if c.token != "" {
		c.clearSession(account.ErrSession.Error())
	} else {
		c.stopRestore()
		c.page.Message = account.ErrSession.Error()
	}
	if err := c.forgetToken(token); err != nil {
		c.page.Message += "；未能清除本机旧凭据。"
	}
	c.showGuestIdentity()
}

func (c *accountController) stopRestore() {
	if c.cancelRestore != nil {
		c.cancelRestore()
		c.cancelRestore = nil
	}
}

// Both paths arrive here only after the broker has authenticated the login.
// Loading a saved token alone must never open an incoming lease.
func (c *accountController) useAccount(token string, expires time.Time, snapshot account.Snapshot) {
	c.stopRestore()
	if !time.Now().Before(expires) {
		c.expireLogin(token)
		return
	}
	if c.token != "" && c.token != token {
		c.clearSession("")
	}
	c.guestDisplay.stop()
	c.token, c.deviceID, c.expiresAt = token, snapshot.DeviceID, expires
	c.startPoll()
	c.profile.setTarget(&profileTarget{ctx: c.ctx, token: token, expires: expires})
	c.showSnapshot(snapshot)
	if c.desktop != nil {
		c.desktop.signIn(token, snapshot.DeviceID)
		c.desktop.applyLoginReceiving(expires)
	}
}

// A receiver or live grant may notice a rejection well before the next
// directory heartbeat. Reuse that heartbeat, with at most one extra check
// per period; neither a hint nor a failed connection logs the user out.
func (c *accountController) pollLogin(ctx context.Context, token string, expires time.Time, recheck <-chan struct{}) {
	query := ctx
	if !expires.IsZero() {
		var stop context.CancelFunc
		query, stop = context.WithDeadline(ctx, expires)
		defer stop()
	}
	ticker := time.NewTicker(account.HeartbeatPeriod)
	defer ticker.Stop()
	var nextRecheck time.Time
	for ctx.Err() == nil {
		select {
		case <-query.Done():
		case <-ticker.C:
		case <-recheck:
			if time.Now().Before(nextRecheck) {
				continue
			}
			nextRecheck = time.Now().Add(account.HeartbeatPeriod)
		}
		var snapshot account.Snapshot
		var err error
		if query.Err() == nil {
			snapshot, err = c.api.Devices(query, token)
		}
		if !expires.IsZero() && !time.Now().Before(expires) {
			err = account.ErrSession // absolute local expiry, even mid-request
		}
		// Pausing polling invalidates snapshots, not a definitive directory
		// rejection for this token. A canceled request alone proves nothing.
		if errors.Is(err, account.ErrSession) {
			c.publish(func() {
				if c.token == "" || c.token != token {
					return
				}
				// Refresh and remove publish progress and ignore completions
				// after a token change. A pending logout owns its own Busy
				// reset even if the local vault could not be cleared.
				if c.page.Message != "" {
					c.page.Busy = false
				}
				c.expireLogin(token)
			})
			return
		}
		if ctx.Err() != nil {
			return
		}
		c.publish(func() {
			if ctx.Err() == nil && c.token == token {
				c.acceptSnapshot(snapshot, err)
			}
		})
	}
}

func (c *accountController) restoreAccount() {
	if c.ctx.Err() != nil || c.token != "" || c.cancelRestore != nil || c.page.Busy || c.page.QRLogin != nil {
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
				if errors.Is(err, accountsession.ErrExpired) {
					c.expireLogin("")
					return
				}
				c.stopRestore()
				if !errors.Is(err, os.ErrNotExist) {
					c.page.Message = "读取已保存的登录失败，请重新登录。"
				}
				c.showGuestIdentity()
			})
			return
		}
		query, stop := context.WithDeadline(ctx, record.ExpiresAt)
		defer stop()
		for query.Err() == nil {
			started := time.Now().UTC() // wall time includes time spent suspended
			snapshot, err := c.api.Devices(query, record.Token)
			if query.Err() != nil {
				break
			}
			if err == nil || errors.Is(err, account.ErrSession) {
				post(func() {
					if err != nil || !time.Now().Before(record.ExpiresAt) ||
						snapshot.Username != record.Username || snapshot.DeviceID != record.DeviceID {
						c.expireLogin(record.Token)
						return
					}
					// A PC can sleep with a successful response in flight or
					// queued on the UI thread. Revalidate before opening leases
					// if a whole heartbeat has elapsed since the request began.
					if age := time.Since(started); age < 0 || age >= account.HeartbeatPeriod {
						c.stopRestore()
						c.restoreAccount()
						return
					}
					c.page.Message = ""
					c.useAccount(record.Token, record.ExpiresAt, snapshot)
				})
				return
			}
			post(func() { c.page.Message = "账户服务暂不可用，正在重试恢复登录。" })
			select {
			case <-query.Done():
			case <-time.After(account.HeartbeatPeriod):
			}
		}
		// A stalled request or a retry delay can outlast the saved login.
		// Replacing the login or closing the app instead cancels ctx.
		if ctx.Err() == nil {
			post(func() { c.expireLogin(record.Token) })
		}
	})
}
