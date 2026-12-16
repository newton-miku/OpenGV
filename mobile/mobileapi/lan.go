package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"strings"
	"unicode"
	"unicode/utf8"

	"opengv/internal/lanlink"
	"opengv/internal/mobilelive"
)

// errNoAccount marks a controller without a login. That is a supported state:
// the desktop path needs an address and the host's own password, nothing else.
var errNoAccount = errors.New("此应用未登录账户，只能连接局域网设备")

const (
	maxLANPasswordBytes = 63
	maxLANNameBytes     = 96
)

// NewLANClient returns a controller that can only join hosts on the local
// network: no directory, invitation, relay or account token is involved.
func NewLANClient() (*Client, error) {
	return makeClient(nil, productDial), nil
}

// validLANPassword accepts what the host accepts for a session password: any
// non-empty UTF-8 text without control characters, up to the wire limit of the
// host's password field (lanlink.MaxPasswordLen).
func validLANPassword(s string) bool {
	if s == "" || len(s) > maxLANPasswordBytes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// lanPeerInfo mirrors the JSON the host reads into ident.PeerInfo. This
// controller cannot import that package: it is bound for Android, where its
// Windows-only syscall helpers do not compile.
type lanPeerInfo struct {
	DeviceName        string `json:"deviceName"`
	OS                string `json:"os"`
	Version           string `json:"version"`
	GameLayoutV1      bool   `json:"gameLayoutV1,omitempty"`
	SmartMouseV1      bool   `json:"smartMouseV1,omitempty"`
	MediaBindingV1    bool   `json:"mediaBindingV1"`
	ClipboardTextOnly bool   `json:"clipboardTextOnly,omitempty"`
}

// lanIdentity is the label the host shows beside its consent prompt. It never
// authorizes anything: the password does. MediaBindingV1 tells the embedded
// desktop receiver that this controller registers its UDP media sockets with the
// per-session binding; that receiver drops any client which does not say so.
func lanIdentity(name string, watchOnly bool) []byte {
	return platformIdentity(name, watchOnly, controllerOS)
}

func platformIdentity(name string, watchOnly bool, goos string) []byte {
	osName := "OpenGV"
	switch goos {
	case "android":
		osName = "Android"
	case "darwin":
		osName = "macOS"
	case "ios":
		osName = "iOS"
	case "ohos":
		osName = "HarmonyOS"
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if len(name) > maxLANNameBytes {
		end := maxLANNameBytes
		for end > 0 && !utf8.RuneStart(name[end]) {
			end--
		}
		name = name[:end]
	}
	if name == "" {
		name = osName + " 控制端"
	}
	b, _ := json.Marshal(lanPeerInfo{
		DeviceName: name, OS: osName, Version: "0.1", MediaBindingV1: true,
		SmartMouseV1: !watchOnly, GameLayoutV1: !watchOnly, ClipboardTextOnly: !watchOnly,
	})
	return b
}

// ConnectLAN joins one host on the local network on explicit action. The
// address is normalized first, so the attempt target shown to the user is the
// endpoint actually dialed, not the raw entry.
func (c *Client) ConnectLAN(addr, password, deviceName string, watchOnly bool) (int64, error) {
	endpoint, err := lanlink.ParseAddr(addr)
	if err != nil {
		return 0, err
	}
	if !validLANPassword(password) {
		return 0, errors.New("请输入被控端的访问密码（1–63 字节，不含控制字符）")
	}
	if c == nil {
		return 0, errClosed
	}
	c.mu.Lock()
	if c.closed || c.base == nil {
		c.mu.Unlock()
		return 0, errClosed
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
	ctx, stop := context.WithCancel(c.base)
	a := &attempt{id: c.seq, ctx: ctx, stop: stop, state: "connecting",
		message: "正在连接局域网设备…", target: endpoint, method: "lan", lan: true}
	c.attempt = a
	c.mu.Unlock()
	go c.runLAN(a, endpoint, password, deviceName, watchOnly)
	return a.id, nil
}

// runLAN owns one local attempt: admission, media negotiation, then the stream.
// The password dies with this call and is never stored on the attempt.
func (c *Client) runLAN(a *attempt, endpoint, password, deviceName string, watchOnly bool) {
	defer a.stop()
	link, err := lanlink.Dial(a.ctx, lanlink.Options{
		Addr: endpoint, Password: password, Identity: lanIdentity(deviceName, watchOnly), WatchOnly: watchOnly,
		OnWait: func() { c.lanPhase(a, "waiting", "等待被控端确认…") },
	})
	if err != nil {
		c.finishLAN(a, err)
		return
	}
	stream, err := mobilelive.OpenWith(a.ctx, link, link.Setup())
	if err != nil {
		link.Close()
		c.finishLAN(a, err)
		return
	}
	defer stream.Close()
	if watchOnly {
		// Fix the local scope before publishing the session or reading peer reports.
		stream.RestrictClipboard()
	}
	c.mu.Lock()
	if c.attempt != a || a.ctx.Err() != nil || a.state != "connecting" {
		c.mu.Unlock()
		return
	}
	a.live = sessionAdapter{stream}
	a.state = "streaming"
	a.phase = "media"
	a.message = "连接已建立，等待当前屏幕呈现"
	c.mu.Unlock()
	defer func() { c.mu.Lock(); a.live = nil; c.mu.Unlock() }()
	err = stream.Run(a.ctx)
	c.finishLAN(a, err)
}

// lanPhase only moves an attempt that is still connecting for this client.
func (c *Client) lanPhase(a *attempt, phase, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempt != a || a.state != "connecting" || a.ctx.Err() != nil {
		return
	}
	a.phase, a.message = phase, message
}

// finishLAN settles the attempt once, and never turns a local cancel into a
// failure the user has to read.
func (c *Client) finishLAN(a *attempt, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempt != a || a.state == "closed" {
		return
	}
	a.state = "closed"
	a.message = "会话已结束"
	if err != nil && a.ctx.Err() == nil {
		a.state = "failed"
		a.message = lanMessage(err)
		a.reason = lanReason(err)
	}
}

// lanMessage keeps transport detail out of the UI while still naming the one
// action the user can take.
func lanMessage(err error) string {
	switch {
	case errors.Is(err, lanlink.ErrAuth):
		return "访问密码不正确，或被控端拒绝了这次连接"
	case errors.Is(err, lanlink.ErrRefused):
		return "对方取消了本次连接"
	case errors.Is(err, lanlink.ErrIncompatible):
		return "被控端版本或画质参数不受支持，请更新被控端后重试"
	case errors.Is(err, lanlink.ErrUnreachable):
		return "无法连接到该地址，请确认手机与电脑在同一网络、地址与端口正确"
	case errors.Is(err, context.DeadlineExceeded):
		return "等待被控端响应超时"
	case errors.Is(err, context.Canceled):
		return "已取消"
	default:
		return "连接失败或已中断"
	}
}

func lanReason(err error) string {
	switch {
	case errors.Is(err, lanlink.ErrAuth):
		return "auth"
	case errors.Is(err, lanlink.ErrRefused):
		return "refused"
	case errors.Is(err, lanlink.ErrIncompatible):
		return "incompatible"
	case errors.Is(err, lanlink.ErrUnreachable):
		return "network"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "interrupted"
	}
}
