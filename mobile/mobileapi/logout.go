package mobileapi

import (
	"context"
	"errors"
	"time"

	"opengv/internal/account"
)

func revoke(api *account.Client, token string) error {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	err := api.Logout(ctx, token)
	if errors.Is(err, account.ErrSession) {
		return nil // the broker already regards the bearer as invalid
	}
	return err
}

// RevokeSaved signs out a saved login at its original HTTPS origin. It neither
// restores a client identity nor creates a desktop grant. No redirects or retries.
func RevokeSaved(origin, token string) error {
	if !account.ValidSecret(token) {
		return account.ErrSession
	}
	api, err := account.NewClient(origin, false)
	if err != nil {
		return err
	}
	return revoke(api, token)
}

// expire detaches only the exact identity that received the unsuccessful response.
// Service policy suspends access but does not necessarily delete the durable login.
func (c *Client) expire(want *identity, cause error) {
	c.mu.Lock()
	if c.user != want || want == nil {
		c.mu.Unlock()
		return
	}
	c.user = nil
	if !errors.Is(cause, account.ErrSession) {
		c.revokeOnly = want.token
	}
	label := "登录已失效，请重新登录"
	if errors.Is(cause, account.ErrPolicyBlocked) {
		label = account.ErrPolicyBlocked.Error()
	}
	l, stop := c.stopAttemptLocked(c.attempt, label)
	c.mu.Unlock()
	cleanStream(l, stop)
	want.stop()
}

// clear strips local authority before any I/O. Only explicit logout acquires the remote-revocation fence.
func (c *Client) clear(closing bool) (string, error) {
	if c == nil {
		return "", errClosed
	}
	c.mu.Lock()
	if c.closed || c.api == nil {
		c.mu.Unlock()
		return "", errClosed
	}
	if closing {
		c.closed = true
	} else if c.loggingOut {
		c.mu.Unlock()
		return "", errAuthBusy
	} else {
		c.loggingOut = true
	}
	u, op := c.user, c.op
	token := c.revokeOnly
	if u != nil {
		token = u.token
	} else if op != nil && op.restoreToken != "" {
		token = op.restoreToken
	}
	c.user, c.op, c.revokeOnly = nil, nil, ""
	l, stop := c.stopAttemptLocked(c.attempt, "会话已结束")
	c.mu.Unlock()
	if op != nil {
		op.stop()
	}
	cleanStream(l, stop)
	if u != nil {
		u.stop()
	}
	if closing {
		c.end()
	}
	return token, nil
}

// Logout always removes local authority. If the broker is unavailable, it reports
// failure and keeps only a revocation handle until retry or Close.
func (c *Client) Logout() error {
	token, err := c.clear(false)
	if err != nil {
		return err
	}
	if token != "" {
		err = revoke(c.api, token)
	}
	c.mu.Lock()
	if err != nil && !c.closed {
		c.revokeOnly = token
	}
	c.loggingOut = false
	c.mu.Unlock()
	return err
}

// Close is local only: it releases resources and never remotely signs out the saved login.
func (c *Client) Close() { _, _ = c.clear(true) }
