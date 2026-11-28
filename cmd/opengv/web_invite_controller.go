package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"opengv/internal/desktopui"
	"opengv/internal/hostedinvite"
)

type inviteRun func(context.Context, hostedinvite.Config, hostedinvite.Acquire, func(hostedinvite.Event)) error

type webInviteDeps struct {
	load    func() (hostedinvite.Config, error)
	run     inviteRun
	local   inviteLocal
	visible func() bool        // UI thread only; a share click needs a visible window
	reveal  func()             // UI thread only; optional, brings the window forward for consent
	write   func(string) error // UI thread only; a failed write is not a successful share
	relay   *webIDRelay        // optional; lets browsers fetch the live link by device ID
}

type webInviteController struct {
	ctx     context.Context
	a       *desktopui.App
	post    func(func())
	d       webInviteDeps
	current *foregroundRound // UI thread only; pointer is the generation token
	closed  bool             // UI thread only; also reject already-captured click callbacks
	workers sync.WaitGroup
}

type foregroundRound struct {
	ctx     context.Context
	cancel  context.CancelFunc
	ended   string                       // UI thread only, never a provider error
	session *desktopui.AssistanceSession // published only once RTC is connected
	started time.Time

	// Joining/closing can precede its UI callback. Order that transition
	// against the actual clipboard write, not just against queue delivery.
	shareMu     sync.Mutex
	unshareable bool
	expiresAt   time.Time       // UI thread only
	signalDone  <-chan struct{} // UI thread only; may close before Run finishes teardown
	relay       *webIDRelay
}

func attachWebInvite(ctx context.Context, w *mygo.Window, a *desktopui.App, config string) func() {
	c := bindWebInvite(ctx, a, w.Update, webInviteDeps{
		load:    func() (hostedinvite.Config, error) { return loadWebInviteConfig(config) },
		run:     hostedinvite.Run,
		local:   realWebInviteLocal,
		visible: func() bool { return w.IsVisible() && !w.IsMinimized() },
		reveal: func() {
			if w.IsMinimized() {
				w.Restore()
			}
			w.Show()
			w.Focus()
		},
		write: func(link string) error {
			return mygo.Clipboard.Write(transfer.TextData(link), mygo.ClipboardOptions{Concealed: true})
		},
		relay: liveWebInvite,
	})
	// Hiding to the tray or minimizing keeps the invitation and any live
	// session; only an explicit stop, the peer, expiry or exit ends a round.
	w.OnClosed(c.windowClosed)
	return c.workers.Wait // owner cancels ctx first, after App.Run returns
}

// Binding starts neither a goroutine nor a network listener. Only the local
// share button starts a round; subsequent clicks may re-copy the same live
// invite, but cannot create another round until teardown has joined.
func bindWebInvite(ctx context.Context, a *desktopui.App, post func(func()), d webInviteDeps) *webInviteController {
	c := &webInviteController{ctx: ctx, a: a, post: post, d: d}
	a.OnCreateWebInvite = c.create
	return c
}

func (c *webInviteController) create() {
	if c.closed || c.ctx.Err() != nil {
		return
	}
	if r := c.current; r != nil {
		c.copy(r) // creating, claimed and stopping are not shareable
		return
	}
	if !c.d.visible() {
		return
	}
	if reason := c.a.WebInviteBlockReason(); reason != "" {
		c.a.WebInvite = desktopui.WebInviteStatus{State: "closed", Message: reason}
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	r := &foregroundRound{ctx: ctx, cancel: cancel, relay: c.d.relay}
	c.current = r
	c.a.WebInvite = desktopui.WebInviteStatus{
		State: "creating", Message: "正在生成邀请链接…",
		Stop: func(why desktopui.WebInviteStop) { c.stop(r, why) },
	}
	c.workers.Add(1)
	go c.serve(r)
}

func (c *webInviteController) windowClosed() {
	// The owner also cancels the parent. Drop UI references now: the main
	// loop need not pump the eventual teardown notification after closing.
	c.closed = true
	c.a.OnCreateWebInvite = nil
	if r := c.current; r != nil {
		r.cancel()
		c.current = nil
		c.a.WebInvite = desktopui.WebInviteStatus{}
		c.a.SetWebAssistanceStatus(nil, nil, 0)
	}
}

func (r *foregroundRound) retireLink() {
	r.shareMu.Lock()
	r.unshareable = true
	r.shareMu.Unlock()
	r.withdraw()
}

// withdraw stops answering device-ID requests with this round's link. It
// takes no round lock, so the UI thread may call it while copying.
func (r *foregroundRound) withdraw() {
	if r.relay != nil {
		r.relay.retire(r)
	}
}

// The URL comes from hostedinvite.Run, which constructs the fragment locally.
// Only copy a single link for the already validated viewer, never provider text.
func isViewerLink(base, link string) bool {
	fragment, ok := strings.CutPrefix(link, base+"#")
	if !ok || fragment == "" {
		return false
	}
	for _, ch := range fragment {
		if ch < 0x21 || ch > 0x7e || ch == '#' || ch == '\\' {
			return false
		}
	}
	return true
}

const (
	inviteCopiedMessage  = "已复制协助信息，请仅发给预期协助者。"
	inviteRetryMessage   = "邀请链接已生成，但复制失败。请再点「复制并分享」重试。"
	inviteWaitingMessage = "受邀者已加入，等待你在本机审批。"
)

func (c *webInviteController) copy(r *foregroundRound) {
	s := &c.a.WebInvite
	if s.State != "invited" || s.URL == "" || !c.live(r) {
		return
	}
	r.shareMu.Lock()
	defer r.shareMu.Unlock()
	// Check again after a native write too. A canceled/expired round must
	// not display success just because the clipboard returned without error.
	shareable := func() bool {
		select {
		case <-r.signalDone:
			r.unshareable = true
		default:
		}
		if r.unshareable || r.ctx.Err() != nil {
			s.URL, s.Message = "", "本次邀请链接已不可再分享。"
			return false
		}
		if !time.Now().Before(r.expiresAt) {
			r.ended = webInviteEndMessage("expired")
			c.stopping(r)
			r.cancel()
			return false
		}
		return true
	}
	if !shareable() {
		return
	}
	// An unrelated request can arrive while the broker reply waits in the UI
	// queue. Do not copy behind that consent prompt or claim its role; keep
	// this invitation available for a deliberate retry when the prompt is gone.
	if reason := c.a.ShareInviteRoleBlockReason(); reason != "" {
		s.Message = reason
		return
	}
	id, code := c.a.ShareDeviceCredentials()
	shareText := buildShareText(id, code, s.URL)
	ok := c.d.write != nil && c.d.write(shareText) == nil
	if shareable() {
		if ok {
			s.Message = inviteCopiedMessage
		} else {
			s.Message = inviteRetryMessage
		}
	}
}

func (c *webInviteController) stop(r *foregroundRound, why desktopui.WebInviteStop) {
	if r == nil || c.current != r || r.ctx.Err() != nil {
		return
	}
	if r.ended == "" {
		switch why {
		case desktopui.WebInviteRoleConflict:
			r.ended = "本机已有其他协助会话，本次网页邀请已撤销。"
		default:
			r.ended = "你已撤销本次网页邀请。"
			if r.session != nil {
				r.ended = "你已结束本次网页协助。"
			}
		}
	}
	c.stopping(r) // remove the secret and the approval affordance before cancel
	r.cancel()
}

func (c *webInviteController) stopping(r *foregroundRound) {
	s := &c.a.WebInvite
	s.State, s.URL, s.Message = "stopping", "", r.ended
	r.withdraw()
	c.a.SetWebAssistanceStatus(nil, r.session, roundElapsed(r))
}

func roundElapsed(r *foregroundRound) time.Duration {
	if r.session == nil {
		return 0
	}
	return time.Since(r.started).Truncate(time.Second)
}

// All actionable callbacks are UI-thread scoped to this generation and window.
// A callback left in the event queue cannot resurrect an old link or approval.
func (c *webInviteController) live(r *foregroundRound) bool {
	if c.current != r || r.ctx.Err() != nil || c.a.WebInvite.State == "stopping" {
		return false
	}
	if c.a.WebInviteRoleOccupied() {
		c.stop(r, desktopui.WebInviteRoleConflict)
		return false
	}
	return true
}

func (c *webInviteController) serve(r *foregroundRound) {
	defer c.workers.Done()
	defer r.cancel()
	var wireReason, nativeReason atomic.Value // safe, closed enums only
	end := "signal"
	defer func() {
		if code, ok := wireReason.Load().(string); ok {
			end = code
		}
		if code, ok := nativeReason.Load().(string); ok {
			end = code
		}
		msg := webInviteEndMessage(end)
		c.post(func() {
			if c.ctx.Err() != nil || c.current != r {
				return
			}
			if r.ended != "" {
				msg = r.ended
			}
			c.a.SetWebAssistanceStatus(nil, nil, 0)
			c.a.WebInvite = desktopui.WebInviteStatus{State: "closed", Message: msg}
			c.current = nil // only after Run has joined its Media.Close/Acquire
		})
	}()
	cfg, err := c.d.load()
	switch {
	case errors.Is(err, errWebInviteNoConfig):
		end = "missing"
		return
	case err != nil || cfg.Validate() != nil:
		end = "config"
		return
	case r.ctx.Err() != nil:
		end = "closed"
		return
	}
	// No idle watcher. During a live round also detect a role/window change
	// that has no consent event, and advance the connected-session clock.
	watch, stopWatch := context.WithCancel(r.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-t.C:
				c.post(func() {
					if c.live(r) && r.session != nil {
						c.a.SetWebAssistanceStatus(nil, r.session, roundElapsed(r))
					}
				})
			}
		}
	}()
	defer func() { stopWatch(); <-done }()
	acquire := func(ctx context.Context, waiting func()) (hostedinvite.Media, error) {
		// Run calls Acquire only after checking the joined proof. Remove the
		// claimed URL on the UI thread before opening the ephemeral local host.
		r.retireLink()
		enter := make(chan bool, 1)
		c.post(func() {
			ok := c.live(r) && ctx.Err() == nil && c.a.WebInvite.State == "invited"
			if ok {
				c.a.WebInvite.State, c.a.WebInvite.URL, c.a.WebInvite.Message = "preparing", "", "受邀者已加入，正在准备本机审批…"
			}
			enter <- ok
		})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-r.ctx.Done():
			return nil, r.ctx.Err()
		case ok := <-enter:
			if !ok {
				return nil, errWebNativeDeny
			}
		}
		m, err := c.d.local(ctx, waiting, func(decide func(bool) bool) {
			c.post(func() { c.ask(r, ctx, decide) })
		})
		switch {
		case errors.Is(err, errWebNativeBusy):
			nativeReason.Store("busy")
		case errors.Is(err, errWebNativeDown):
			nativeReason.Store("native")
		case errors.Is(err, errWebNativeDeny):
			nativeReason.Store("denied")
		}
		return m, err
	}
	var offered atomic.Bool
	err = c.d.run(r.ctx, cfg, acquire, func(e hostedinvite.Event) {
		switch e.State {
		case "invited":
			if !offered.CompareAndSwap(false, true) {
				return // duplicate notification cannot overwrite or re-copy the first link
			}
			if !isViewerLink(cfg.ViewerBase, e.URL) {
				e.URL = ""
			}
		case "waiting", "connected":
			r.retireLink()
		case "closed":
			r.retireLink()
			// Keep only an allowlisted public reason, never a host URL or SDP.
			code := e.Message
			switch code {
			case "closed", "denied", "invalid", "expired", "busy", "signal", "media", "rtc", "config":
			default:
				code = "signal"
			}
			wireReason.Store(code)
		}
		e.Message = "" // UI gets only local text, not raw provider messages
		c.post(func() { c.event(r, e) })
	})
	r.retireLink() // even a runner returning without a closed notification invalidates pending copy
	if err == nil || r.ctx.Err() != nil {
		end = "closed"
	}
}

func (c *webInviteController) ask(r *foregroundRound, ctx context.Context, decide func(bool) bool) {
	s := &c.a.WebInvite
	if !c.live(r) || ctx.Err() != nil || decide == nil || (s.State != "preparing" && s.State != "waiting") {
		return
	}
	s.State, s.URL, s.Message = "waiting", "", inviteWaitingMessage
	req := &desktopui.AssistanceRequest{Peer: "本次一次性网页邀请的受邀者", WebInvite: true}
	req.Decide = func(allow bool) bool {
		if !c.live(r) || ctx.Err() != nil || c.a.WebInvite.State != "waiting" || !decide(allow) {
			return false
		}
		if allow {
			c.a.WebInvite.State, c.a.WebInvite.Message = "negotiating", ""
			c.a.SetWebAssistanceStatus(nil, nil, 0)
		} else {
			r.ended = "你已拒绝本次网页协助。"
			c.stopping(r) // let native denial reach the signaling peer
		}
		return true
	}
	c.a.SetWebAssistanceStatus(req, nil, 0)
	// The window may be in the tray; consent must be seen to be given.
	if c.d.reveal != nil {
		c.d.reveal()
	}
}

func (c *webInviteController) event(r *foregroundRound, e hostedinvite.Event) {
	if !c.live(r) {
		return
	}
	s := &c.a.WebInvite
	switch e.State {
	case "invited":
		if s.State != "creating" {
			return
		}
		if e.URL == "" || e.ExpiresAt.IsZero() {
			r.ended = webInviteEndMessage("invalid")
			c.stopping(r)
			r.cancel()
			return
		}
		r.expiresAt, r.signalDone = e.ExpiresAt, e.Done
		s.State, s.URL, s.Message = "invited", e.URL, ""
		if i := strings.IndexByte(e.URL, '#'); i >= 0 && r.relay != nil {
			r.relay.publish(r, e.URL[i:], e.ExpiresAt)
		}
		c.copy(r) // first invited event completes the original local click
	case "waiting":
		if s.State == "preparing" {
			s.State, s.Message = "waiting", inviteWaitingMessage
		}
	case "connected":
		if s.State != "negotiating" || r.session != nil {
			return
		}
		r.started = time.Now()
		r.session = &desktopui.AssistanceSession{Peer: "本次邀请的浏览器", WebInvite: true, Disconnect: func() { c.stop(r, desktopui.WebInviteByOwner) }}
		s.State, s.URL, s.Message = "connected", "", ""
		c.a.SetWebAssistanceStatus(nil, r.session, 0)
	case "closed":
		c.stopping(r) // actual release is acknowledged by serve after Run returns
	}
}

// buildShareText formats the clipboard payload for 复制并分享, mirroring the
// familiar UU-style share message so the recipient knows exactly what to do.
// deviceID and code may be empty (web-only invite without a registered device).
func buildShareText(id, code, link string) string {
	var b strings.Builder
	if id != "" {
		b.WriteString("【OpenGV】完整复制本消息，打开 OpenGV「开始协助」，点「粘贴协助信息」即可填写伙伴设备。")
		b.WriteString("\n设备ID：")
		b.WriteString(id)
		if code != "" {
			b.WriteString("\n设备验证码：")
			b.WriteString(code)
		}
	} else {
		b.WriteString("【OpenGV】本次为网页协助邀请，请打开下方链接。")
	}
	b.WriteString("\n点击链接可直接发起远程协助：")
	b.WriteString(link)
	return b.String()
}

func webInviteEndMessage(code string) string {
	switch code {
	case "missing":
		return "未找到网页邀请配置。请将 opengv-webinvite.json 放在程序旁，或使用 -web-invite-config 指定文件后重试。"
	case "config":
		return "网页邀请配置无效，请检查 viewerBase 和 hostSignal 后重试。"
	case "denied":
		return "本机未批准，本次网页邀请已结束。"
	case "busy":
		return "协助角色或服务正被占用，本次网页邀请已结束。"
	case "expired":
		return "本次网页邀请已过期，请重新创建。"
	case "invalid":
		return "邀请验证失败，本次网页邀请已结束。"
	case "media", "native":
		return "本机协助画面不可用，本次网页邀请已结束。"
	case "rtc":
		return "无法保持浏览器连接，本次网页邀请已结束。"
	case "closed":
		return "本次网页邀请已结束。"
	default:
		return "网页邀请服务未能建立或保持连接，请检查部署配置和网络后重试。"
	}
}
