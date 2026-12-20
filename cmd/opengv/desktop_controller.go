package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

type desktopModeRun struct {
	cancel context.CancelFunc
}

type desktopWindowRun struct {
	cancel        context.CancelFunc
	closing       bool
	openTool      func(string) error // inherited pipe of the current rendered directory child
	failureNotice string             // UI thread only, retained after closing the diagnosis
}

// UI state is owned by the MyGo thread. Workers get immutable copies of the
// login and policy; late callbacks never apply to a replacement operation.
type accountDesktopController struct {
	ctx             context.Context
	app             *desktopui.App
	api             *account.Client
	update          func(func())
	identityChanged func() // UI-thread guest ID transitions
	profile         *deviceProfileShare
	guestKey        func() (*account.ViewKey, error)
	guestDisplay    *guestDisplayIdentity
	ice             desktopICE
	options         nat.ProbeOptions
	devHTTP         bool
	authorize       func(context.Context) (func(), error)
	serve           desktopServeFunc
	view            *incomingViewSource
	launch          func(context.Context, desktopChildRequest, bool, func(desktopWindowState)) error

	login           desktopLogin
	receivePath     string
	unsavedReceive  map[string]bool // A failed write must not restore stale consent on re-login.
	receiver        *desktopModeRun
	previous        <-chan struct{}
	window          *desktopWindowRun
	shown           *desktopui.AssistanceSession
	elapsed         time.Duration
	workers         sync.WaitGroup
	passwords       *idPasswords
	guestStore      *idPasswords
	passwordPending *idPasswords
	passwordBusy    bool
}

func (d *accountDesktopController) bind() {
	// The device detail page asks for a tool before any session exists.
	d.app.OnAccountTool = d.connectTool
	v := &d.app.Account.Desktop
	v.OnMode, v.OnConnect, v.OnWatch = d.setMode, d.connect, d.watch
	v.OnConnectID = d.connectID
	v.ReadTemporaryForShare = d.temporaryForShare
	v.Guest.OnSet = d.setGuestReceiving
	v.Guest.OnRotateTemporary = d.rotateGuestPassword
	v.Guest.OnSetPassword = d.setGuestPassword
	v.OnRotateIDPassword = d.rotateIDPassword
	v.OnSetIDPassword = d.setIDPassword
	v.Status = d.readyNotice()
}

func (d *accountDesktopController) readyNotice() string {
	if d.ice.LoopbackOnly {
		return "本机测试：ICE 仅使用回环地址。"
	}
	if d.ice.STUN == "" && d.ice.TURN == "" {
		return "会话建立时从服务器获取 STUN/TURN 配置与短期凭证。"
	}
	if d.ice.RelayOnly {
		return "当前仅使用 TURN 中继，不尝试直连。"
	}
	if d.ice.TURN == "" {
		return "优先尝试 ICE 直连；未配置 TURN 中继。"
	}
	return "优先尝试 ICE 直连，必要时使用 TURN 中继。"
}

func (d *accountDesktopController) post(f func()) {
	if d.ctx.Err() == nil {
		d.update(func() {
			if d.ctx.Err() == nil {
				f()
			}
		})
	}
}

func (d *accountDesktopController) signIn(token, id string) {
	d.guestDisplay.stop()
	d.setGuestReceiving(false)
	d.login = desktopLogin{token: token, deviceID: id}
	v := &d.app.Account.Desktop
	v.IDPasswordBusy = d.passwordBusy
	v.ResumeMode, v.ReceiveOnLogin, v.ReceiveNotice = desktopui.AccountReceiveDefault, false, ""
	v.Status = d.readyNotice()
	configDir, err := os.UserConfigDir()
	d.receivePath = accountReceivePath(configDir, accountServerURL, d.app.Account.Username, id)
	if err == nil {
		service := fmt.Sprintf("%x", sha256.Sum256([]byte(accountServerURL)))
		dir := filepath.Join(configDir, "OpenGV", "device-passwords", service)
		if pending := d.passwordPending; pending != nil && pending.path == filepath.Join(dir, "id-password-"+id) {
			d.passwords = pending
			d.passwords.Rotate()
		} else {
			d.passwords, err = newIDPasswords(dir, id)
		}
	}
	if err != nil {
		d.passwords = nil
		v.IDPasswordStatus = "读取设备密码失败：" + err.Error()
	} else {
		v.IDPasswordStatus = ""
		d.refreshIDPasswords()
	}
}

func (d *accountDesktopController) signOut() {
	// Retire the lease without changing the user's next-login preference.
	d.applyReceiveMode(desktopui.AccountReceiveOff)
	d.login = desktopLogin{}
	d.receivePath = ""
	if d.window != nil {
		d.window.cancel()
		d.window = nil
	}
	v := &d.app.Account.Desktop
	v.ResumeMode, v.ReceiveOnLogin, v.ReceiveNotice = desktopui.AccountReceiveOff, false, ""
	v.Outgoing, v.OutgoingID, v.OutgoingTargetID, v.OutgoingPhase, v.OnCancel, v.OutgoingWatch = "", "", "", desktopui.DesktopWaiting, nil, false
	v.OnShow, v.ShowError, v.DirectoryPreview = nil, "", nil
	v.IDTemporary, v.IDPermanent, v.IDPasswordStatus = "", false, ""
	v.IDPasswordBusy = false
	d.passwords = nil
}

func (d *accountDesktopController) setMode(want desktopui.AccountReceiveMode) {
	v := &d.app.Account.Desktop
	if d.ctx.Err() != nil || d.login.token == "" || want > desktopui.AccountReceiveTrusted {
		return
	}
	if want != desktopui.AccountReceiveOff {
		if v.Applying || d.app.Account.Busy || d.api == nil || !account.ValidSecret(d.login.token) ||
			!desktopDeviceID(d.login.deviceID) || d.app.Account.Username == "" ||
			(want == desktopui.AccountReceiveTrusted && d.app.CurrentDeviceID() != d.login.deviceID) {
			return
		}
		v.ResumeMode = want
	}
	// An explicit stop always cancels the local session, even if saving fails.
	d.applyReceiveMode(want)
	v.ReceiveOnLogin = want != desktopui.AccountReceiveOff
	d.rememberReceiving()
}

func (d *accountDesktopController) applyReceiveMode(want desktopui.AccountReceiveMode) {
	if d.ctx.Err() != nil || want == d.app.Account.Desktop.Mode {
		return
	}
	mode := account.DesktopOff
	switch want {
	case desktopui.AccountReceiveOff:
	case desktopui.AccountReceiveAsk:
		mode = account.DesktopAsk
	case desktopui.AccountReceiveTrusted:
		mode = account.DesktopTrusted
	default:
		return
	}
	d.replaceReceiver(want, mode, false)
}

func (d *accountDesktopController) setGuestReceiving(enable bool) {
	g := &d.app.Account.Desktop.Guest
	if d.ctx.Err() != nil || enable == g.Enabled || (enable && (d.api == nil || g.Busy || d.login.token != "" || d.app.Account.Busy)) {
		return
	}
	mode := account.DesktopOff
	if enable {
		d.guestDisplay.stop()
		mode = account.DesktopAsk
	}
	d.replaceReceiver(desktopui.AccountReceiveOff, mode, enable)
}

// Serialize account and guest receivers so a replacement cannot start before
// the previous local session stops and its broker lease is closed.
func (d *accountDesktopController) replaceReceiver(want desktopui.AccountReceiveMode, mode account.DesktopMode, guest bool) {
	v := &d.app.Account.Desktop
	g := &v.Guest
	guestChange := guest || (mode == account.DesktopOff && (g.Enabled || g.Busy))
	d.profile.clearGuest()
	if d.receiver != nil {
		d.receiver.cancel()
	}
	ctx, cancel := context.WithCancel(d.ctx)
	op := &desktopModeRun{cancel: cancel}
	previous, done, login := d.previous, make(chan struct{}), d.login
	username := d.app.Account.Username
	passwords := d.passwords
	if guest {
		passwords = d.guestPasswordStore()
		d.guestStore = passwords
	}
	d.receiver, d.previous = op, done
	*g = desktopui.GuestDesktopControls{OnSet: g.OnSet, OnRotateTemporary: g.OnRotateTemporary, OnSetPassword: g.OnSetPassword, Enabled: guest, Busy: guestChange}
	if d.identityChanged != nil {
		d.identityChanged()
	}
	v.Mode, v.Applying = want, !guestChange
	switch {
	case guest:
		g.Status = "正在开启远程协助…"
	case guestChange:
		g.Status = "正在关闭访客接收…"
	default:
		v.Status = "正在更新远程接收设置…"
	}
	d.app.SetAccountAssistanceStatus(nil, d.shown, d.elapsed)

	finish := func(err error) {
		d.post(func() {
			if d.receiver != op {
				return
			}
			op.cancel()
			d.profile.clearGuest()
			d.receiver = nil
			v.Mode, v.Applying, v.Status = desktopui.AccountReceiveOff, false, d.readyNotice()
			*g = desktopui.GuestDesktopControls{OnSet: g.OnSet, OnRotateTemporary: g.OnRotateTemporary, OnSetPassword: g.OnSetPassword}
			d.guestStore = nil
			if guestChange {
				d.guestDisplay.retryIfUnknown()
			}
			if d.identityChanged != nil {
				d.identityChanged()
			}
			if err != nil {
				if guest {
					g.Status = "访客接收已关闭：" + err.Error()
					if errors.Is(err, account.ErrDesktopUnavailable) {
						g.Status = "此服务尚未开启访客接收。"
					}
				} else {
					v.Status = "公网接收已关闭：" + err.Error()
				}
			}
			d.shown, d.elapsed = nil, 0
			d.app.SetAccountAssistanceStatus(nil, nil, 0)
		})
	}
	d.workers.Go(func() {
		defer close(done)
		// Always join, even for a superseded operation, to preserve the
		// ordering of DELETE for the old lease and PUT for the new lease.
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		if mode == account.DesktopOff {
			finish(nil)
			return
		}
		resolve := func(ctx context.Context) (nat.ProbeOptions, error) {
			var ice desktopICE
			var err error
			if guest {
				ice, err = d.resolveGuestICE(ctx)
			} else {
				ice, err = d.resolveICE(ctx, login.token)
			}
			if err != nil {
				return nat.ProbeOptions{}, err
			}
			return ice.options()
		}
		if guest && !d.ice.DirectOnly {
			// Preserve the default guest readiness check. Strict control
			// resolves only after consent and a matching authenticated offer.
			if _, err := resolve(ctx); err != nil {
				finish(err)
				return
			}
		}
		r := desktopReceiver{api: d.api, login: login, username: username, guest: guest, mode: mode, options: d.options, resolve: resolve,
			decisions: make(chan desktopDecision, 1), authorize: d.authorize, serve: d.serve, passwords: passwords, webID: liveWebInvite}
		if guest && d.guestKey != nil {
			key, err := d.guestKey()
			if err != nil {
				finish(err)
				return
			}
			r.idKey = key
		}
		if d.ice.DirectOnly {
			r.resolveDirect = func(ctx context.Context) (nat.ProbeOptions, error) {
				ice, err := d.resolveDirectICE(ctx)
				if err != nil {
					return nat.ProbeOptions{}, err
				}
				return ice.options()
			}
		}
		if !guest && login.token != "" {
			r.view = d.view
		}
		var rememberedID string
		err := r.run(ctx, func(state desktopReceiverState, ready chan struct{}) {
			d.post(func() {
				if d.receiver != op || ctx.Err() != nil {
					return
				}
				if guest {
					if r.idKey != nil && state.guestID != rememberedID && desktopDeviceID(state.guestID) {
						// An explicitly opened lease also supplies a label on legacy brokers.
						rememberedID = state.guestID
						v.GuestDisplayID = state.guestID
						d.guestDisplay.persist(r.idKey.Public(), state.guestID)
					}
					d.profile.setTarget(state.guestProfile)
					g.Busy, g.DeviceID, g.Temporary, g.Status = false, state.guestID, state.temporary, state.notice
					d.refreshGuestPasswords()
					if d.identityChanged != nil {
						d.identityChanged()
					}
				} else {
					v.Applying, v.Status = false, state.notice
					v.IDTemporary = state.temporary
					if v.Status == "" {
						v.Status = d.readyNotice()
					}
				}
				d.shown, d.elapsed = nil, 0
				if state.active != nil && state.active.ctx.Err() == nil {
					d.shown, d.elapsed = state.active.session, state.elapsed
				}
				d.app.SetAccountAssistanceStatus(state.request, d.shown, d.elapsed)
				if ready != nil && d.shown != nil {
					close(ready)
				}
			})
		})
		if ctx.Err() == nil {
			finish(err)
		}
	})
}

// publishedICE takes a fresh broker snapshot for each WAN session. A cache,
// old peer, guest or failed request must never select a previously configured relay.
func (d *accountDesktopController) publishedICE(ctx context.Context) (account.ClientConfig, error) {
	req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
	defer cancel()
	cfg, err := d.api.ClientConfig(req)
	if err != nil {
		return account.ClientConfig{}, fmt.Errorf("读取服务器公网连接配置：%w", err)
	}
	if cfg.Revision == 0 {
		return account.ClientConfig{}, errors.New("服务器尚未发布公网连接配置")
	}
	return cfg, nil
}

// resolveDirectICE only reads the public, current manifest. It does not
// request relay credentials, even when the broker advertises TURN.
func (d *accountDesktopController) resolveDirectICE(ctx context.Context) (desktopICE, error) {
	cfg, err := d.publishedICE(ctx)
	if err != nil {
		return desktopICE{}, err
	}
	if err := ctx.Err(); err != nil {
		return desktopICE{}, err
	}
	if cfg.ICE.RelayOnly {
		return desktopICE{}, errors.New("服务器要求仅中继，与本机仅直连模式冲突")
	}
	ice := desktopICE{STUN: cfg.ICE.STUN, STUNURLs: cfg.ICE.STUNURLs, DirectOnly: true}
	if _, err := ice.options(); err != nil {
		return desktopICE{}, err
	}
	return ice, nil
}

func (d *accountDesktopController) resolveICE(ctx context.Context, token string) (desktopICE, error) {
	if d.ice.LoopbackOnly {
		return d.ice, nil
	}
	cfg, err := d.publishedICE(ctx)
	if err != nil {
		return desktopICE{}, err
	}
	refreshed := false
	for {
		if err := ctx.Err(); err != nil {
			return desktopICE{}, err
		}
		ice := desktopICE{STUN: cfg.ICE.STUN, STUNURLs: cfg.ICE.STUNURLs, RelayOnly: d.ice.RelayOnly || cfg.ICE.RelayOnly}
		if cfg.ICE.TURNEnabled && cfg.ICE.TURN != "" {
			req, cancel := context.WithTimeout(ctx, desktopRequestLimit)
			cred, err := d.api.ICECredentials(req, token)
			cancel()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return desktopICE{}, ctxErr
			}
			disabled := errors.Is(err, account.ErrTURNDisabled)
			mismatch := err == nil && (cfg.Revision != cred.Revision || cfg.ICE.TURN != cred.TURN)
			switch {
			case disabled || mismatch:
				// Reconcile one publication during setup; never combine STUN
				// from one revision with a relay credential from another.
				changed := errors.New("服务器公网配置仍在更新，请重新连接")
				if refreshed {
					return desktopICE{}, changed
				}
				next, err := d.publishedICE(ctx)
				if err != nil {
					return desktopICE{}, err
				}
				// A disable response has no revision. Since the previous
				// manifest advertised TURN, require a newer one in that case.
				if next.Revision < max(cfg.Revision, cred.Revision) || (disabled && next.Revision == cfg.Revision) {
					return desktopICE{}, changed
				}
				cfg, refreshed = next, true
				continue
			case err != nil:
				// Preserve optional STUN-only setup without a TURN
				// credential, but not when reconciling a known mismatch.
				if ice.RelayOnly || refreshed {
					return desktopICE{}, fmt.Errorf("获取短期 TURN 凭证：%w", err)
				}
			default:
				ice.TURN, ice.TURNUser, ice.TURNPassword = cred.TURN, cred.Username, cred.Credential
			}
		} else if ice.RelayOnly {
			return desktopICE{}, fmt.Errorf("仅中继模式需要服务器启用 TURN：%w", account.ErrTURNDisabled)
		}
		if _, err := ice.options(); err != nil {
			return desktopICE{}, err
		}
		return ice, nil
	}
}

// A guest receives discovery addresses only. It never requests relay credentials.
func (d *accountDesktopController) resolveGuestICE(ctx context.Context) (desktopICE, error) {
	if d.ice.LoopbackOnly {
		return desktopICE{LoopbackOnly: true}, nil
	}
	cfg, err := d.publishedICE(ctx)
	if err != nil {
		return desktopICE{}, err
	}
	if d.ice.RelayOnly || cfg.ICE.RelayOnly {
		return desktopICE{}, errors.New("当前配置要求本机使用 TURN 中继，请登录后接收")
	}
	ice := desktopICE{STUN: cfg.ICE.STUN, STUNURLs: cfg.ICE.STUNURLs}
	if _, err := ice.options(); err != nil {
		return desktopICE{}, err
	}
	return ice, nil
}

func (d *accountDesktopController) connect(id string) { d.openDirectoryWindow(id, false, "") }
func (d *accountDesktopController) watch(id string)   { d.openDirectoryWindow(id, true, "") }

// connectTool opens an account desktop and asks the child to open tool as soon
// as its control channel is ready. An open window is reused, never duplicated.
func (d *accountDesktopController) connectTool(id, tool string) error {
	return d.openDirectoryWindow(id, false, tool)
}

func (d *accountDesktopController) openDirectoryWindow(id string, watch bool, tool string) error {
	p := &d.app.Account
	if tool != "" && (!desktopui.ValidDeviceTool(tool) || watch) {
		return errors.New("此会话不能打开该工具")
	}
	if tool == "" && d.window != nil {
		return nil
	}
	if d.ctx.Err() != nil || d.login.token == "" || p.Busy || id == d.login.deviceID || d.app.HasInboundSession() {
		if tool != "" {
			return errors.New("当前无法发起远控，请稍后重试")
		}
		return nil
	}
	var target desktopui.AccountDevice
	for _, row := range p.Devices {
		if row.ID == id && row.Online && !row.Current && (!watch || row.ViewAvailable) {
			target = row
			break
		}
	}
	if target.ID == "" {
		if tool != "" {
			return errors.New("设备已离线或已从账号移除")
		}
		return nil
	}
	if tool != "" {
		if why := p.Desktop.ToolBlockReason(id); why != "" {
			return errors.New(why)
		}
		if op := d.window; op != nil {
			if op.closing || p.Desktop.OutgoingID != id || op.openTool == nil {
				return errors.New("请先关闭当前公网会话窗口")
			}
			return op.openTool(tool)
		}
		if p.Desktop.OutgoingID != "" {
			return errors.New("会话正在结束，请稍后重试")
		}
	}
	req := desktopChildRequest{Token: d.login.token, Self: d.login.deviceID, Target: target.ID, Label: target.Name, ICE: d.ice, Access: account.DesktopDirectory, ViewOnly: watch, Tool: tool}
	if p.WallpaperJPEG != nil {
		req.Wallpaper = p.WallpaperJPEG(target.ID)
	}
	d.openDesktopWindow(req)
	return nil
}

func (d *accountDesktopController) connectID(id, password string) {
	p := &d.app.Account
	if d.ctx.Err() != nil || d.login.token == "" || d.window != nil || p.Busy || id == d.login.deviceID || !desktopDeviceID(id) {
		return
	}
	for _, row := range p.Devices {
		if row.ID == id {
			p.Desktop.Outgoing, p.Desktop.OutgoingTargetID = "同账号设备请从「我的设备」进入详情页后发起远控。", id
			return
		}
	}
	if d.app.HasInboundSession() {
		p.Desktop.Outgoing, p.Desktop.OutgoingTargetID = "本机正在被控，请先断开当前会话。", id
		return
	}
	access := account.DesktopIDAsk
	if password != "" {
		access = account.DesktopIDPassword
	}
	d.openDesktopWindow(desktopChildRequest{Token: d.login.token, Self: d.login.deviceID, Target: id, Label: "设备 " + id, ICE: d.ice, Access: access, Password: password})
}

func (d *accountDesktopController) openDesktopWindow(req desktopChildRequest) {
	p := &d.app.Account
	ctx, cancel := context.WithCancel(d.ctx)
	op := &desktopWindowRun{cancel: cancel}
	d.window = op
	v := &p.Desktop
	v.OnShow, v.ShowError, v.DirectoryPreview = nil, "", nil
	v.Outgoing = "正在连接，等待远端画面…"
	v.OutgoingWatch = req.ViewOnly
	if req.ViewOnly {
		v.Outgoing = "正在发起观看，等待对方同意…"
	}
	v.OutgoingID, v.OutgoingTargetID, v.OutgoingPhase = req.Target, req.Target, desktopui.DesktopWaiting
	v.OnCancel = func() {
		if d.window == op {
			op.closing = true
			op.openTool = nil
			v.OnShow, v.ShowError, v.DirectoryPreview = nil, "", nil
			if op.failureNotice == "" {
				v.Outgoing, v.OutgoingPhase = "正在关闭公网会话窗口…", desktopui.DesktopEnded
			}
			op.cancel()
		}
	}
	d.workers.Go(func() {
		var iceErr error
		if req.ViewOnly || d.ice.LoopbackOnly {
			req.ICE, iceErr = d.resolveICE(ctx, req.Token)
		} else {
			// The child fetches fresh broker ICE after the remote accepts.
			// The local pipe needs only the locally selected connection policy.
			req.BrokerICE = true
			req.ICE = desktopICE{RelayOnly: d.ice.RelayOnly, DirectOnly: d.ice.DirectOnly}
		}
		var err error
		var failureNotice string // The launcher drains its reader before returning.
		if iceErr == nil {
			err = d.launch(ctx, req, d.devHTTP, func(state desktopWindowState) {
				win := state.window
				var notice string
				if !req.ViewOnly && win == nil {
					notice = state.reason.notice()
					if notice != "" {
						failureNotice = notice
					}
				}
				d.post(func() {
					if d.window == op && ctx.Err() == nil {
						v.OnShow, v.ShowError, v.DirectoryPreview = nil, "", nil
						op.openTool = nil
						if win != nil && (win.live == nil || win.live.Err() == nil) {
							if req.Access == account.DesktopDirectory && !req.ViewOnly && win.live != nil {
								op.openTool = win.openTool
							}
							if req.Access == account.DesktopDirectory && win.preview != nil && win.live != nil {
								bitmap := ui.NewBitmap(win.preview)
								v.DirectoryPreview = func(id string) ui.ImageSource {
									if id != req.Target || v.OutgoingID != id || d.window != op || v.OutgoingPhase != desktopui.DesktopStreaming || d.ctx.Err() != nil || ctx.Err() != nil || win.live.Err() != nil {
										return nil
									}
									return bitmap
								}
							}
							v.OnShow = func(id string) error {
								if d.window != op || ctx.Err() != nil || id != v.OutgoingID || id != req.Target || v.OutgoingPhase != desktopui.DesktopStreaming || d.app.HasInboundSession() {
									return errors.New("所选设备没有可显示的当前会话窗口")
								}
								return win.show()
							}
							v.Outgoing, v.OutgoingPhase = "公网会话窗口："+req.Label, desktopui.DesktopStreaming
							if req.ViewOnly {
								v.Outgoing = "正在观看：" + req.Label
							}
						} else if notice != "" {
							op.failureNotice = notice
							v.Outgoing, v.OutgoingPhase = notice, desktopui.DesktopEnded
						} else {
							v.Outgoing, v.OutgoingPhase = "会话已结束，可关闭窗口。", desktopui.DesktopEnded
						}
					}
				})
			})
		}
		req.Password = ""
		stopped := ctx.Err() != nil
		cancel()
		d.post(func() {
			if d.window != op {
				return
			}
			d.window = nil
			v.OnShow, v.ShowError, v.DirectoryPreview = nil, "", nil
			v.OnCancel, v.Outgoing, v.OutgoingID, v.OutgoingTargetID, v.OutgoingPhase, v.OutgoingWatch = nil, "", "", "", desktopui.DesktopWaiting, false
			showResult := !stopped && !op.closing
			switch {
			case op.failureNotice != "":
				v.Outgoing = op.failureNotice
			case showResult && failureNotice != "":
				v.Outgoing = failureNotice
			case showResult && iceErr != nil:
				v.Outgoing = iceErr.Error()
			case showResult && err != nil:
				v.Outgoing = err.Error()
			}
			if v.Outgoing != "" {
				v.OutgoingTargetID = req.Target
			}
		})
	})
}
