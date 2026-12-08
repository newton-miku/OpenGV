// Package mobileapi is the narrow Android binding for the OpenGV controller.
// It never enables a desktop receiver, enrols a guest or connects merely on login.
package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"opengv/internal/account"
)

var (
	errClosed   = errors.New("客户端已关闭")
	errChanged  = errors.New("登录状态已改变，请重试")
	errAuthBusy = errors.New("请先完成当前登录操作或退出账户")
)

type authentication struct {
	ctx          context.Context
	stop         context.CancelFunc
	restoreToken string // known bearer, revocable on explicit logout even before validation returns
}

type identity struct {
	token, self, username string
	ctx                   context.Context
	stop                  context.CancelFunc
}

// Client owns one origin, one validated login, and at most one admitted attempt.
// Network operations run off the Android UI thread; mu never covers network I/O.
type Client struct {
	mu      sync.Mutex
	api     *account.Client
	base    context.Context
	end     context.CancelFunc
	op      *authentication
	user    *identity
	attempt *attempt
	seq     int64
	closed  bool
	dial    connector

	// Neither field grants an identity or is read by Connect or Devices.
	revokeOnly string // unconfirmed saved bearer; usable for sign-out or revalidation of itself
	loggingOut bool   // prevents reattaching an identity while remote sign-out is in flight
}

// NewClient permits HTTPS origins only; no redirect, public fallback or test origin is injected.
func NewClient(origin string) (*Client, error) {
	api, err := account.NewClient(origin, false)
	if err != nil {
		return nil, err
	}
	return makeClient(api, productDial), nil
}

func makeClient(api *account.Client, dial connector) *Client {
	ctx, end := context.WithCancel(context.Background())
	return &Client{api: api, base: ctx, end: end, dial: dial}
}

func (c *Client) beginAuth(restoreToken string) (*authentication, error) {
	if c == nil {
		return nil, errClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.base == nil {
		return nil, errClosed
	}
	if c.api == nil {
		return nil, errNoAccount
	}
	if c.loggingOut || c.op != nil || c.user != nil || (c.revokeOnly != "" && c.revokeOnly != restoreToken) {
		return nil, errAuthBusy
	}
	ctx, stop := context.WithCancel(c.base)
	c.op = &authentication{ctx: ctx, stop: stop, restoreToken: restoreToken}
	return c.op, nil
}

// finishAuth never attaches a canceled or stale request to a newer login.
func (c *Client) finishAuth(op *authentication, token string, s account.Snapshot, err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer op.stop()
	if c.closed || c.op != op || op.ctx.Err() != nil {
		return errChanged
	}
	c.op = nil
	c.revokeOnly = ""
	if err != nil {
		if !errors.Is(err, account.ErrSession) {
			c.revokeOnly = op.restoreToken
		}
		return err
	}
	ctx, stop := context.WithCancel(c.base)
	c.user = &identity{token: token, self: s.DeviceID, username: s.Username, ctx: ctx, stop: stop}
	return nil
}

// Login returns only the validated bearer for origin-bound Android Keystore storage.
func (c *Client) Login(username, password, installation, deviceName string) (string, error) {
	op, err := c.beginAuth("")
	if err != nil {
		return "", err
	}
	res, netErr := c.api.Login(op.ctx, account.LoginRequest{Username: username, Password: password, Installation: installation, DeviceName: deviceName})
	if err = c.finishAuth(op, res.Token, res.Snapshot, netErr); err != nil {
		// A successful late login must not leave a newly-issued bearer usable on the server.
		if netErr == nil && account.ValidSecret(res.Token) {
			_ = revoke(c.api, res.Token)
		}
		return "", err
	}
	return res.Token, nil
}

// Restore validates a saved token with the origin before any device can be shown or dialed.
func (c *Client) Restore(token string) error {
	if !account.ValidSecret(token) {
		return account.ErrSession
	}
	op, err := c.beginAuth(token)
	if err != nil {
		return err
	}
	s, err := c.api.Devices(op.ctx, token)
	return c.finishAuth(op, token, s, err)
}

func (c *Client) identity() (*identity, error) {
	if c == nil {
		return nil, errClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.api == nil {
		return nil, errClosed
	}
	if c.user == nil {
		return nil, account.ErrSession
	}
	return c.user, nil
}

// Devices forwards the validated account snapshot, not local discovery or inferred authorization.
func (c *Client) Devices() (string, error) {
	u, err := c.identity()
	if err != nil {
		return "", err
	}
	s, err := c.api.Devices(u.ctx, u.token)
	if err != nil {
		if errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrPolicyBlocked) {
			c.expire(u, err)
		}
		return "", err
	}
	if s.Username != u.username || s.DeviceID != u.self {
		c.expire(u, account.ErrService)
		return "", account.ErrService
	}
	c.mu.Lock()
	current := c.user == u && !c.closed
	c.mu.Unlock()
	if !current {
		return "", errChanged
	}
	b, err := json.Marshal(s)
	return string(b), err
}
