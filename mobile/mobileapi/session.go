package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"opengv/internal/account"
	"opengv/internal/mobiledial"
	"opengv/internal/mobilelive"
	"opengv/internal/proto"
)

type liveState struct {
	epoch                                    int64
	presented, inputEnabled, switchSupported bool
	activeDisplay                            int
	textInputV1                              bool
	gameTag                                  string
	relativeMouse                            bool
	videoRates                               bool
	captureFPS10, encodeFPS10                uint32
	displays                                 []string
	// The picture profile: what the host can run, what we asked for, what it applied.
	qualitySupported, qualityPending            bool
	peerMaxFPS, peerHz                          uint32
	appliedKbps, appliedFPS, appliedColor       uint32
	requestedKbps, requestedFPS, requestedColor uint32
	width, height                               int
}

// audioView is the playback snapshot the UI shows. Ready only means decoded
// blocks exist: a host without a capture device never sends any, and AudioTrack
// playback is never inferred from negotiation.
type audioView struct {
	Enabled  bool  `json:"enabled"`
	Ready    bool  `json:"ready"`
	Muted    bool  `json:"muted"`
	Rate     int   `json:"rate"`
	Channels int   `json:"channels"`
	Blocks   int64 `json:"blocks"`
	Dropped  int64 `json:"dropped"`
	Queued   int   `json:"queued"`
}

// clipView is the clipboard row's evidence: opt-in state, queue depth and
// counters. Pending is what the client has not yet written to its clipboard.
type clipView struct {
	Available bool  `json:"available"`
	Enabled   bool  `json:"enabled"`
	Epoch     int64 `json:"epoch"`
	Grant     int64 `json:"grant"`
	Pending   int   `json:"pending"`
	Sent      int64 `json:"sent"`
	Received  int64 `json:"received"`
	Rejected  int64 `json:"rejected"`
	Limit     int   `json:"limit"`
}

// No renderer or caller can obtain a liveStream before the grant + desktop handshake.
type liveStream interface {
	Run(context.Context) error
	Close()
	state() liveState
	nextFrame() *Frame
	RejectFrame(int64, int64) bool
	Submitted(int64, int64) bool
	Rendered(int64, int64) bool
	SetInput(int64, bool) bool
	Input(int64, string, int64, int64) bool
	SwitchDisplay(int64, int) bool
	RequestQuality(int64, uint32, uint32, uint32) bool
	// SendText types text on the host as Unicode input. It is control input, so
	// it needs the same grant as the keyboard and a presented epoch.
	SendText(int64, string) bool
	// Audio playback and bidirectional clipboard sync are independent opt-ins
	// for this exact grant.
	audioState() audioView
	clipState() clipView
	setAudio(int64, bool) bool
	muteAudio(int64, bool) bool
	nextAudio() []byte
	setClipboard(int64, bool) bool
	nextClipboard() string
	sendClipboard(int64, string) bool
	RestrictClipboard()
	NextClipboardForGrant(int64, int64) string
	SendClipboardForGrant(int64, int64, string) bool
}

type connector func(context.Context, *account.Client, string, string, string, string, string, func(string), func(context.Context, liveStream) error) error

type attempt struct {
	id             int64
	ctx            context.Context
	stop           context.CancelFunc
	state, message string
	live           liveStream
	target, method string
	phase          string
	reason         string
	// lan marks the attempt that never had an account: it stays usable while
	// the client holds no identity.
	lan bool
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
	VideoRatesV1    bool         `json:"videoRatesV1,omitempty"`
	CaptureFPS10    uint32       `json:"captureFPS10,omitempty"`
	EncodeFPS10     uint32       `json:"encodeFPS10,omitempty"`
	TextInputV1     bool         `json:"textInputV1,omitempty"`
	GameTag         string       `json:"gameTag,omitempty"`
	RelativeMouse   bool         `json:"relativeMouse,omitempty"`
	Displays        []screenInfo `json:"displays"`
	// Quality fields are additive: an older UI ignores them, a newer one can show
	// the requested tier, the values the host reported, and why a tier is unavailable.
	QualitySupported bool   `json:"qualitySupported"`
	QualityPending   bool   `json:"qualityPending"`
	PeerMaxFPS       uint32 `json:"peerMaxFps"`
	PeerHz           uint32 `json:"peerHz"`
	AppliedKbps      uint32 `json:"appliedKbps"`
	AppliedFPS       uint32 `json:"appliedFps"`
	AppliedColor     uint32 `json:"appliedColor"`
	RequestedKbps    uint32 `json:"requestedKbps"`
	RequestedFPS     uint32 `json:"requestedFps"`
	RequestedColor   uint32 `json:"requestedColor"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	// Progress and failure context are additive local metadata, never wire fields:
	// the UI shows the stage the attempt reached and picks its action from a stable
	// code instead of pattern-matching a translated sentence.
	Phase  string `json:"phase"`
	Reason string `json:"reason"`
	Target string `json:"target"`
	Method string `json:"method"`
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
	if c.closed || c.base == nil {
		c.mu.Unlock()
		return 0, errClosed
	}
	if c.api == nil {
		c.mu.Unlock()
		return 0, errNoAccount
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
	// The credential is deliberately not kept: a new attempt always authorizes again.
	a := &attempt{id: c.seq, ctx: ctx, stop: stop, state: "connecting", message: "正在请求授权…", target: target, method: method}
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
			a.phase, a.message = "waiting", "等待对方确认或验证…"
		case "connecting":
			a.phase, a.message = "connecting", "授权处理中，正在协商网络连接…"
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
		a.phase = "media"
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
		a.reason = failureReason(err)
	}
}

// The caller holds c.mu; no media cleanup with network effects takes place under it.
func (c *Client) stopAttemptLocked(a *attempt, why string) (liveStream, context.CancelFunc) {
	if a == nil {
		return nil, nil
	}
	l, stop := a.live, a.stop
	if l != nil {
		// State only. A sender that already resolved this attempt must lose
		// its grant even if graceful close is blocked on a prior wire write.
		l.RestrictClipboard()
	}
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
	c.disconnect(id, false)
}

// DisconnectAsync detaches the exact attempt and revokes its clipboard before
// returning. Held-key release and transport close can then run off the UI thread.
func (c *Client) DisconnectAsync(id int64) {
	c.disconnect(id, true)
}

func (c *Client) disconnect(id int64, async bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	a := c.attempt
	if a == nil || a.id != id || a.state == "closed" {
		c.mu.Unlock()
		return
	}
	l, stop := c.stopAttemptLocked(a, "已断开")
	c.mu.Unlock()
	if async && l != nil {
		go cleanStream(l, stop)
		return
	}
	cleanStream(l, stop)
}

func (c *Client) stream(id int64) liveStream {
	if c == nil || id <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.attempt == nil || c.attempt.id != id || c.attempt.state != "streaming" {
		return nil
	}
	if c.user == nil && !c.attempt.lan {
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
			s.Target, s.Method, s.Phase, s.Reason = a.target, a.method, a.phase, a.reason
			if a.live != nil && a.state == "streaming" {
				v := a.live.state() // locked snapshot, never performs I/O
				if v.presented {
					s.Message = "当前屏幕已呈现"
				}
				s.Epoch, s.Presented, s.InputEnabled, s.SwitchSupported, s.ActiveDisplay = v.epoch, v.presented, v.inputEnabled, v.switchSupported, v.activeDisplay
				// Account sessions supported Unicode before the optional LAN flag.
				s.TextInputV1 = !a.lan || v.textInputV1
				s.RelativeMouse = v.relativeMouse
				if v.relativeMouse {
					s.GameTag = v.gameTag
				}
				if v.videoRates && v.presented {
					s.VideoRatesV1, s.CaptureFPS10, s.EncodeFPS10 = true, v.captureFPS10, v.encodeFPS10
				}
				s.QualitySupported, s.QualityPending = v.qualitySupported, v.qualityPending
				s.PeerMaxFPS, s.PeerHz = v.peerMaxFPS, v.peerHz
				s.AppliedKbps, s.AppliedFPS, s.AppliedColor = v.appliedKbps, v.appliedFPS, v.appliedColor
				s.RequestedKbps, s.RequestedFPS, s.RequestedColor = v.requestedKbps, v.requestedFPS, v.requestedColor
				s.Width, s.Height = v.width, v.height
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

// RejectFrame requests a fresh decode chain for an unsubmitted frame.
func (c *Client) RejectFrame(id, epoch, pts int64) bool {
	l := c.stream(id)
	return l != nil && l.RejectFrame(epoch, pts)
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

// RequestQuality asks the host for one picture profile (kbps, fps, colour) and
// reports only whether the request was written. Status() carries what the host
// actually applied; a request is never shown as an applied value.
func (c *Client) RequestQuality(id, epoch, kbps, fps, color int64) bool {
	if kbps < int64(proto.MinQualityKbps) || kbps > int64(proto.MaxQualityKbps) ||
		fps < 0 || fps > int64(proto.MaxQualityFPS) || color < 0 || color > int64(proto.QualityColorHDR) {
		return false
	}
	l := c.stream(id)
	return l != nil && l.RequestQuality(epoch, uint32(kbps), uint32(fps), uint32(color))
}

// SendText types text on the host through the same control grant as the
// keyboard. The payload is refused whole when it is empty, not valid UTF-8, or
// longer than proto.MaxTextInputBytes, so a caller can never type half a line.
func (c *Client) SendText(id, epoch int64, text string) bool {
	if !proto.ValidTextInput([]byte(text)) {
		return false
	}
	l := c.stream(id)
	return l != nil && l.SendText(epoch, text)
}

// AudioStatus is metadata only. Ready comes from decoded packets, so a silent
// host is reported as having no audio track instead of as a working one.
func (c *Client) AudioStatus(id int64) string {
	v := audioView{Rate: int(proto.AudioRate), Channels: int(proto.AudioChannels)}
	if l := c.stream(id); l != nil {
		v = l.audioState()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// SetAudio turns local playback on or off for the current grant. Off is the
// default; decoding keeps running so the row can still show 无音频轨.
func (c *Client) SetAudio(id, epoch int64, on bool) bool {
	l := c.stream(id)
	return l != nil && l.setAudio(epoch, on)
}

// SetAudioMuted silences playback without discarding the decoded block count.
func (c *Client) SetAudioMuted(id, epoch int64, muted bool) bool {
	l := c.stream(id)
	return l != nil && l.muteAudio(epoch, muted)
}

// NextAudioPCM returns one 10 ms block of interleaved 16-bit little-endian
// stereo samples at 48 kHz, or nil when playback is off or nothing arrived.
func (c *Client) NextAudioPCM(id int64) []byte {
	if l := c.stream(id); l != nil {
		return l.nextAudio()
	}
	return nil
}

// ClipboardStatus reports whether sync can be enabled, the user's switch,
// the UTF-8 byte limit for this transport, and the queue and counters.
func (c *Client) ClipboardStatus(id int64) string {
	v := clipView{Limit: mobilelive.MaxClipboardBytes}
	if l := c.stream(id); l != nil {
		v = l.clipState()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// SetClipboardSync changes local state only, without taking the wire lock.
// Opt-in requires a presented epoch. The same live attempt can always opt out.
func (c *Client) SetClipboardSync(id, epoch int64, on bool) bool {
	l := c.stream(id)
	return l != nil && l.setClipboard(epoch, on)
}

// NextClipboard pops the oldest remote text, or "" when nothing is waiting.
func (c *Client) NextClipboard(id int64) string {
	if l := c.stream(id); l != nil {
		return l.nextClipboard()
	}
	return ""
}

// SendClipboard publishes local text after the same consent gate. It reports
// only that the text was written; the peer's clipboard is never asserted.
func (c *Client) SendClipboard(id, epoch int64, text string) bool {
	l := c.stream(id)
	return l != nil && l.sendClipboard(epoch, text)
}

// NextClipboardForGrant consumes text only for the clipboard grant observed
// by this listener. Grant and epoch are local metadata, never sent to the host.
func (c *Client) NextClipboardForGrant(id, epoch, grant int64) string {
	if l := c.stream(id); l != nil {
		return l.NextClipboardForGrant(epoch, grant)
	}
	return ""
}

// SendClipboardForGrant rejects a delayed call from a previous opt-in even
// when the same attempt and picture are already enabled again.
func (c *Client) SendClipboardForGrant(id, epoch, grant int64, text string) bool {
	l := c.stream(id)
	return l != nil && l.SendClipboardForGrant(epoch, grant, text)
}
