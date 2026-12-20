package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/deviceprofilecollector"
	"opengv/internal/host"
	"opengv/internal/nat"
)

// Set at build time with -ldflags "-X main.accountServerURL=https://...".
// Empty means this build works without an account service.
var accountServerURL string

func attachAccount(ctx context.Context, w *mygo.Window, a *desktopui.App, devHTTP, lookupGuestID bool, ice desktopICE, iceErr error, identityChanged func()) func() {
	if strings.TrimSpace(accountServerURL) == "" {
		return func() {}
	}
	client, err := account.NewClient(accountServerURL, devHTTP)
	if err != nil {
		a.Account.Message = err.Error()
		return func() {}
	}
	c := &accountController{
		ctx: ctx, api: client, page: &a.Account, update: desktopui.Updater(w),
		installation: loadAccountInstallation, deviceName: a.Self.Name, identityChanged: identityChanged,
	}
	// Automatic reports go to the administrator. Only an explicit per-device
	// switch on a supporting broker makes a summary visible to this account.
	c.profile = &deviceProfileShare{page: c.page, post: c.publish, api: client, collect: deviceprofilecollector.Collect, autoShare: true}
	c.wallpapers.configure(client, devHTTP)
	c.bind()
	c.vault = openAccountVault(accountServerURL)
	key := reuseGuestDeviceKey(loadGuestDeviceKey)
	c.guestDisplay = newGuestDisplayIdentity(ctx, c.page, c.publish, key, accountServerURL, guestIDReservation(client, lookupGuestID))
	// Both launch pages disclose automatic reporting. Draw the notice before
	// even a fast saved login can bind a profile, including on ICE errors.
	w.OnReadyToShow(c.restoreAccount)
	options, err := ice.initialOptions()
	if iceErr != nil {
		err = iceErr
	}
	if err != nil {
		a.Account.Desktop.Status = "公网远控配置有误：" + err.Error()
		return func() { c.authWorkers.Wait(); c.guestDisplay.workers.Wait(); c.profile.workers.Wait() }
	}
	d := &accountDesktopController{ctx: ctx, app: a, api: client, update: desktopui.Updater(w), ice: ice, options: options, devHTTP: devHTTP,
		identityChanged: identityChanged,
		authorize: func(ctx context.Context) (func(), error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return acquireSessionRole(true)
		}, serve: func(c context.Context, p *nat.DesktopPeer, id, name string, relayMaxKbps uint32, consent desktopExtraConsent) error {
			return host.ServeAccountDesktopWithOptions(c, p, id, name, host.ServerDesktopOptions{RelayMaxKbps: relayMaxKbps, ApproveAppWindows: consent.windows, ApproveTerminal: consent.terminal})
		}, view: newAccountViewSource(), launch: launchAccountDesktopWindow}
	d.profile = c.profile
	d.guestKey, d.guestDisplay = key, c.guestDisplay
	c.desktop = d
	d.bind()
	return func() {
		c.authWorkers.Wait()
		d.workers.Wait()
		c.guestDisplay.workers.Wait()
		c.profile.workers.Wait()
	}
}

func loadAccountInstallation() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return account.LoadInstallation(filepath.Join(dir, "OpenGV"))
}

type accountAPI interface {
	Login(context.Context, account.LoginRequest) (account.LoginResult, error)
	Register(context.Context, string, string, string) error
	RegisterMeta(context.Context) (account.RegisterMetaResponse, error)
	ForgotPassword(context.Context, string) error
	ResetPassword(context.Context, string, string, string) error
	Devices(context.Context, string) (account.Snapshot, error)
	RemoveDevice(context.Context, string, string) error
	Logout(context.Context, string) error
}

// Controller state is owned by the UI thread. Workers capture only immutable
// request values; pausing a poll invalidates all of its queued UI updates.
type accountController struct {
	ctx             context.Context
	api             accountAPI
	page            *desktopui.AccountPage
	update          func(func())
	installation    func() (string, error)
	deviceName      string
	identityChanged func() // UI-thread notification for the LAN display label

	vault           accountVault
	authWorkers     sync.WaitGroup
	cancelRestore   context.CancelFunc
	expiresAt       time.Time
	token, deviceID string
	pollCancel      context.CancelFunc
	desktop         *accountDesktopController
	guestDisplay    *guestDisplayIdentity
	profile         *deviceProfileShare
	wallpapers      accountWallpapers
}

func (c *accountController) bind() {
	c.page.Configured = true
	c.page.Profile.Automatic = c.profile != nil && c.profile.autoShare
	c.page.OnLogin = c.login
	if api, ok := c.api.(qrLoginAPI); ok {
		c.page.OnQRLogin = func() { c.startQRLogin(api) }
	}
	c.page.OnRegister = c.register
	c.page.OnForgot = c.forgot
	c.page.OnReset = c.resetPassword
	c.page.OnRefresh = c.refresh
	c.page.OnRemove = c.remove
	c.page.OnLogout = c.logout
}

func (c *accountController) publish(f func()) {
	if c.ctx.Err() != nil {
		return
	}
	c.update(func() {
		if c.ctx.Err() == nil {
			f()
		}
	})
}

func (c *accountController) begin() bool {
	if c.ctx.Err() != nil || c.page.Busy || c.page.QRLogin != nil {
		return false
	}
	c.pausePoll()
	c.page.Busy = true
	c.page.Message = ""
	return true
}

func (c *accountController) login(username, password string) {
	if c.token != "" || !c.begin() {
		return
	}
	c.stopRestore()
	c.authWorkers.Go(func() {
		installation, err := c.installation()
		if err != nil {
			c.publish(func() {
				c.page.Busy = false
				c.page.Message = "读取或保存本机设备标识失败，请检查应用配置目录后重试。"
				c.guestDisplay.retryIfUnknown()
			})
			return
		}
		res, err := c.api.Login(c.ctx, account.LoginRequest{
			Username: username, Password: password, Installation: installation, DeviceName: c.deviceName,
		})
		var saveErr error
		if err == nil {
			saveErr = c.remember(res)
		}
		c.publish(func() {
			c.page.Busy = false
			if err != nil {
				c.page.Message = err.Error()
				c.guestDisplay.retryIfUnknown()
				return
			}
			c.finishLogin(res, saveErr)
		})
	})
}

func (c *accountController) finishLogin(res account.LoginResult, saveErr error) {
	c.useAccount(res.Token, res.ExpiresAt, res.Snapshot)
	if saveErr != nil && c.token == res.Token {
		c.page.Message = "已登录，但本机未能保存凭据；重开客户端需要重新登录。"
	}
}

// register creates a new account and auto-logs in on success.
func (c *accountController) register(username, password string) {
	if !c.begin() {
		return
	}
	c.authWorkers.Go(func() {
		// Fetch registration metadata to discover captcha requirements.
		meta, metaErr := c.api.RegisterMeta(c.ctx)
		if metaErr == nil && !meta.Open {
			c.publish(func() {
				c.page.Busy = false
				c.page.Message = "注册失败：" + account.ErrRegistrationClosed.Error()
			})
			return
		}
		// A server without /v1/register/meta still answers POST /v1/register
		// (404 there becomes ErrRegistrationClosed).
		var captchaToken string
		if metaErr == nil && meta.CaptchaSceneID != nil && *meta.CaptchaSceneID != "" {
			// Captcha is required: open the account server captcha page in the
			// system browser. The page posts the token back to the server polling
			// endpoint, which we receive via the captchaToken future below.
			// For now we surface a helpful error guiding the user; a full
			// webview integration can replace this in a future release.
			c.publish(func() {
				c.page.Busy = false
				c.page.Message = "此服务器要求人机验证。请在浏览器完成验证后，将验证令牌粘贴到注册表单（开发中）。"
			})
			return
		}
		err := c.api.Register(c.ctx, username, password, captchaToken)
		c.publish(func() {
			c.page.Busy = false
			if err != nil {
				c.page.Message = "注册失败：" + err.Error()
				return
			}
			// Auto-login after successful registration.
			c.page.Message = "账户已创建，正在登录…"
			c.login(username, password) // UI thread: login reads and writes page state
		})
	})
}

// forgot asks the server to mail a reset code. The reply never says whether
// the address is registered.
func (c *accountController) forgot(username string) {
	if !c.begin() {
		return
	}
	c.authWorkers.Go(func() {
		err := c.api.ForgotPassword(c.ctx, username)
		c.publish(func() {
			c.page.Busy = false
			if err != nil {
				c.page.Message = "发送失败：" + err.Error()
				return
			}
			c.page.Message = "如果该邮箱已注册，验证码已发送，10 分钟内有效。"
		})
	})
}

// resetPassword sets a new password with the mailed code, then signs in.
func (c *accountController) resetPassword(username, code, password string) {
	if c.token != "" || !c.begin() {
		return
	}
	c.authWorkers.Go(func() {
		err := c.api.ResetPassword(c.ctx, username, code, password)
		c.publish(func() {
			c.page.Busy = false
			if err != nil {
				c.page.Message = "重置失败：" + err.Error()
				return
			}
			c.page.LeaveReset()
			c.login(username, password)
		})
	})
}

func (c *accountController) refresh() {
	if c.api == nil || c.token == "" || !c.begin() {
		return
	}
	token, user, self := c.token, c.page.Username, c.deviceID
	c.page.Message = "正在刷新设备列表…"
	c.authWorkers.Go(func() {
		snapshot, err := c.api.Devices(c.ctx, token)
		c.publish(func() {
			if c.token != token || c.page.Username != user || c.deviceID != self {
				return
			}
			c.page.Busy = false
			c.acceptSnapshot(snapshot, err)
			c.startPoll()
		})
	})
}

func (c *accountController) remove(id string) {
	// Check both the login's own ID and the current directory, independently
	// of the UI confirmation. Online presence is not required for revocation.
	token, user, self := c.token, c.page.Username, c.deviceID
	if c.api == nil || token == "" || user == "" || !desktopDeviceID(self) || id == self || !desktopDeviceID(id) {
		return
	}
	var hasSelf, hasPeer bool
	for _, d := range c.page.Devices {
		if d.Current {
			if d.ID != self {
				return
			}
			hasSelf = true
		} else if d.ID == id {
			hasPeer = true
		}
	}
	if !hasSelf || !hasPeer || !c.begin() {
		return
	}
	c.page.Message = "正在删除设备 " + id + "…"
	c.authWorkers.Go(func() {
		err := c.api.RemoveDevice(c.ctx, token, id)
		var snapshot account.Snapshot
		removed := err == nil
		if removed {
			snapshot, err = c.api.Devices(c.ctx, token)
		}
		c.publish(func() {
			if c.token != token || c.page.Username != user || c.deviceID != self {
				return
			}
			c.page.Busy = false
			if removed {
				c.wallpapers.remove(id)
				rows := make([]desktopui.AccountDevice, 0, len(c.page.Devices))
				for _, row := range c.page.Devices {
					if row.ID != id {
						rows = append(rows, row)
					}
				}
				c.page.SetDirectory(c.page.Username, rows)
			}
			c.acceptSnapshot(snapshot, err)
			if c.token == token {
				switch {
				case !removed && (errors.Is(err, account.ErrService) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)):
					// DELETE may already have committed. Never replay it on an
					// ambiguous reply: the same ID could have signed in again.
					c.page.Message = "未能确认设备 " + id + " 的退出结果，请刷新列表核对。" + c.page.Message
				case !removed:
					c.page.Message = "删除设备 " + id + " 失败，请刷新列表后重试。" + c.page.Message
				case c.page.Message != "":
					c.page.Message = "已删除设备 " + id + "，但列表刷新失败。" + c.page.Message
				case slices.ContainsFunc(snapshot.Devices, func(d account.Device) bool { return d.ID == id }):
					c.page.Message = "已撤销设备 " + id + " 的原登录，但设备仍在列表中，可能已重新登录。请核对设备信息。"
				default:
					c.page.Message = "已删除设备 " + id + "，远端登录已撤销。"
				}
			}
			c.startPoll()
		})
	})
}

func (c *accountController) logout() {
	if c.token == "" || !c.begin() {
		return
	}
	c.stopWallpapers()
	token := c.token
	localErr := c.forgetAccount()
	if localErr == nil {
		c.clearSession("")
	}
	c.authWorkers.Go(func() {
		err := c.api.Logout(c.ctx, token)
		c.publish(func() {
			c.page.Busy = false
			revoked := err == nil || errors.Is(err, account.ErrSession)
			if !revoked && localErr != nil {
				c.page.Message = "退出未完成：本机凭据未清除，服务器也未确认。请重试。"
				c.startPoll()
				return
			}
			if localErr != nil {
				c.clearSession("服务器已注销；本机保存的旧凭据已失效。")
			} else if !revoked {
				c.page.Message = "已在本机退出；服务器未确认注销。"
			} else {
				c.page.Message = "已退出登录。"
			}
			c.showGuestIdentity()
		})
	})
}

func (c *accountController) clearSession(message string) {
	c.stopRestore()
	c.stopWallpapers()
	c.profile.setTarget(nil)
	c.pausePoll()
	if c.desktop != nil {
		c.desktop.signOut()
	}
	c.token, c.deviceID, c.expiresAt = "", "", time.Time{}
	c.page.SetDirectory("", nil)
	c.page.Message = message
	if c.identityChanged != nil {
		c.identityChanged()
	}
}

func (c *accountController) showGuestIdentity() {
	if c.token == "" {
		c.guestDisplay.lookup()
	}
}

func (c *accountController) acceptSnapshot(snapshot account.Snapshot, err error) {
	// A successful directory response must match the original login, just
	// as on restore. Transport and policy errors do not prove revocation.
	wrongIdentity := err == nil && (snapshot.DeviceID != c.deviceID || snapshot.Username != c.page.Username)
	if wrongIdentity || errors.Is(err, account.ErrSession) || (!c.expiresAt.IsZero() && !time.Now().Before(c.expiresAt)) {
		c.expireLogin(c.token)
		return
	}
	if err != nil {
		if errors.Is(err, account.ErrPolicyBlocked) {
			c.stopWallpapers()
			for i := range c.page.Devices {
				c.page.Devices[i].Profile = desktopui.DeviceProfile{}
			}
		}
		c.page.Message = err.Error() + "，设备状态可能已过期。"
		return
	}
	c.page.Message = ""
	c.showSnapshot(snapshot)
}

func (c *accountController) showSnapshot(snapshot account.Snapshot) {
	showProfiles := c.token != "" && c.deviceID != "" && c.deviceID == snapshot.DeviceID &&
		snapshot.Username != "" && (c.page.Username == "" || c.page.Username == snapshot.Username) &&
		time.Now().Before(c.expiresAt)
	if showProfiles {
		c.profile.syncSharing(c.token, snapshot.ProfileSharing)
	}
	rows := make([]desktopui.AccountDevice, 0, len(snapshot.Devices))
	for _, d := range snapshot.Devices {
		row := desktopui.AccountDevice{
			ID: d.ID, Name: d.Name, Online: d.Online,
			Current: d.ID == snapshot.DeviceID, ViewAvailable: d.ViewAvailable,
		}
		if showProfiles && snapshot.ProfileSharing != nil && !row.Current {
			row.Profile = directoryProfile(d)
		}
		rows = append(rows, row)
	}
	c.page.SetDirectory(snapshot.Username, rows)
	c.syncWallpapers(snapshot)
	if c.identityChanged != nil {
		c.identityChanged()
	}
}

func (c *accountController) pausePoll() {
	if c.pollCancel != nil {
		c.pollCancel()
		c.pollCancel = nil
	}
}

func (c *accountController) startPoll() {
	if c.token == "" || c.api == nil || c.ctx.Err() != nil {
		return
	}
	c.pausePoll()
	ctx, cancel := context.WithCancel(c.ctx)
	c.pollCancel = cancel
	var recheck <-chan struct{}
	if api, ok := c.api.(*account.Client); ok {
		recheck = api.WatchLoginRejections(ctx, c.token)
	}
	go c.pollLogin(ctx, c.token, c.expiresAt, recheck)
}
