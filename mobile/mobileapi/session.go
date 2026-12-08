package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"opengv/internal/account"
	"opengv/internal/mobiledial"
)

type liveState struct {
	epoch                                    int64
	presented, inputEnabled, switchSupported bool
	activeDisplay                            int
	displays                                 []string
}

// No renderer or caller can obtain a liveStream before the grant + desktop handshake.
type liveStream interface {
	Run(context.Context) error
	Close()
	state() liveState
	nextFrame() *Frame
	Submitted(int64, int64) bool
	Rendered(int64, int64) bool
	SetInput(int64, bool) bool
	Input(int64, string, int64, int64) bool
	SwitchDisplay(int64, int) bool
}

type connector func(context.Context, *account.Client, string, string, string, string, string, func(string), func(context.Context, liveStream) error) error

type attempt struct {
	id             int64
	ctx            context.Context
	stop           context.CancelFunc
	state, message string
	live           liveStream
}

type screenInfo struct {
	Index int    `json:"index"`
	Label string `json:"label"`
}

type snapshot struct {
	State           string       `json:"state"`
	Message         string       `json:"message"`
	Epoch           int64        `json:"epoch"`
	Presented       bool         `json:"presented"`
	InputEnabled    bool         `json:"inputEnabled"`
	SwitchSupported bool         `json:"switchSupported"`
	ActiveDisplay   int          `json:"activeDisplay"`
	Displays        []screenInfo `json:"displays"`
}

func validTarget(s string) bool {
	if len(s) != 9 || s[0] == '0' {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Connect initiates a new viewer attempt on explicit action, never on ID entry or device refresh.
func (c *Client) Connect(target, method, credential string) (int64, error) {
	target = strings.TrimSpace(target)
	if !validTarget(target) {
		return 0, errors.New("伙伴 ID 必须是九位数字且不以零开头")
	}
	switch method {
	case "directory", "consent":
		if credential != "" {
			return 0, errors.New("此连接方式不接受验证码或密码")
		}
	case "password":
		if !mobiledial.ValidDevicePassword(credential) {
			return 0, errors.New("请输入有效的验证码或设备密码")
		}
	default:
		return 0, errors.New("未知的连接方式")
	}
	if c == nil {
		return 0, errClosed
	}
	c.mu.Lock()
	if c.closed || c.api == nil {
		c.mu.Unlock()
		return 0, errClosed
	}
	u := c.user
	if u == nil {
		c.mu.Unlock()
		return 0, account.ErrSession
	}
	if target == u.self {
		c.mu.Unlock()
		return 0, errors.New("不能连接本机")
	}
	if a := c.attempt; a != nil && (a.state == "connecting" || a.state == "streaming") {
		c.mu.Unlock()
		return 0, errors.New("请先结束当前会话")
	}
	if c.seq == math.MaxInt64 {
		c.mu.Unlock()
		return 0, errors.New("请重新打开应用")
	}
	c.seq++
	ctx, stop := context.WithCancel(u.ctx)
	a := &attempt{id: c.seq, ctx: ctx, stop: stop, state: "connecting", message: "正在请求授权…"}
	c.attempt = a
	c.mu.Unlock()
	go c.run(a, u, target, method, credential)
	return a.id, nil
}

func (c *Client) run(a *attempt, u *identity, target, method, credential string) {
	defer a.stop()
	phase := func(p string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.attempt != a || a.state != "connecting" || a.ctx.Err() != nil {
			return
		}
		switch p {
		case "waiting":
			a.message = "等待对方确认或验证…"
		case "connecting":
			a.message = "授权处理中，正在协商网络连接…"
		}
	}
	run := func(ctx context.Context, l liveStream) error {
		if l == nil {
			return errors.New("媒体通道不可用")
		}
		defer l.Close() // concrete implementation is idempotent, including concurrent Disconnect.
		c.mu.Lock()
		if c.attempt != a || c.user != u || a.ctx.Err() != nil || a.state != "connecting" {
			c.mu.Unlock()
			return context.Canceled
		}
		a.live = l
		a.state = "streaming"
		a.message = "已获授权，等待当前屏幕呈现"
		c.mu.Unlock()
		defer func() { c.mu.Lock(); a.live = nil; c.mu.Unlock() }()
		return l.Run(ctx)
	}
	err := c.dial(a.ctx, c.api, u.token, u.self, target, method, credential, phase, run)
	credential = ""
	if errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrPolicyBlocked) {
		c.expire(u, err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempt != a || a.state == "closed" || c.user != u {
		return
	}
	a.state = "closed"
	a.message = "会话已结束"
	if err != nil && a.ctx.Err() == nil {
		a.state = "failed"
		a.message = failureMessage(err)
	}
}

// The caller holds c.mu; no media cleanup with network effects takes place under it.
func (c *Client) stopAttemptLocked(a *attempt, why string) (liveStream, context.CancelFunc) {
	if a == nil {
		return nil, nil
	}
	l, stop := a.live, a.stop
	a.live = nil
	a.state = "closed"
	a.message = why
	return l, stop
}

func cleanStream(l liveStream, stop context.CancelFunc) {
	if l != nil {
		l.Close()
	} // flush held input via the live coordinator before canceling the link.
	if stop != nil {
		stop()
	}
}

func (c *Client) Disconnect(id int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	a := c.attempt
	if a == nil || a.id != id {
		c.mu.Unlock()
		return
	}
	l, stop := c.stopAttemptLocked(a, "已断开")
	c.mu.Unlock()
	cleanStream(l, stop)
}

func (c *Client) stream(id int64) liveStream {
	if c == nil || id <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.user == nil || c.attempt == nil || c.attempt.id != id || c.attempt.state != "streaming" {
		return nil
	}
	return c.attempt.live
}

// Status is metadata only. Streaming means admitted network/media, NOT a displayed frame.
func (c *Client) Status(id int64) string {
	s := snapshot{State: "closed", Message: "会话已结束", ActiveDisplay: -1, Displays: []screenInfo{}}
	if c != nil {
		c.mu.Lock()
		a := c.attempt
		if !c.closed && a != nil && a.id == id {
			s.State, s.Message = a.state, a.message
			if a.live != nil && a.state == "streaming" {
				v := a.live.state() // locked snapshot, never performs I/O
				if v.presented {
					s.Message = "当前屏幕已呈现"
				}
				s.Epoch, s.Presented, s.InputEnabled, s.SwitchSupported, s.ActiveDisplay = v.epoch, v.presented, v.inputEnabled, v.switchSupported, v.activeDisplay
				for i, d := range v.displays {
					s.Displays = append(s.Displays, screenInfo{i, d})
				}
			}
		}
		c.mu.Unlock()
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func (c *Client) NextFrame(id int64) *Frame {
	if l := c.stream(id); l != nil {
		return l.nextFrame()
	}
	return nil
}
func (c *Client) Submitted(id, epoch, pts int64) bool {
	l := c.stream(id)
	return l != nil && l.Submitted(epoch, pts)
}
func (c *Client) Rendered(id, epoch, pts int64) bool {
	l := c.stream(id)
	return l != nil && l.Rendered(epoch, pts)
}
func (c *Client) SetInput(id, epoch int64, enabled bool) bool {
	l := c.stream(id)
	return l != nil && l.SetInput(epoch, enabled)
}
func (c *Client) Input(id, epoch int64, kind string, p1, p2 int64) bool {
	l := c.stream(id)
	return l != nil && l.Input(epoch, kind, p1, p2)
}
func (c *Client) SwitchDisplay(id, epoch, index int64) bool {
	if index < 0 || index >= 32 {
		return false
	}
	l := c.stream(id)
	return l != nil && l.SwitchDisplay(epoch, int(index))
}
