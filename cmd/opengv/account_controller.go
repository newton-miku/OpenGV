package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	// 用户要求默认共享设备信息：登录（含恢复）或访客注册成功后自动上报一次，
	// 之后仍可手动重新共享（见 profile_share.go 的按钮文案）。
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
		}, serve: func(c context.Context, p *nat.DesktopPeer, id, name string, relayMaxKbps uint32) error {
			return host.ServeAccountDesktopWithOptions(c, p, id, name, host.ServerDesktopOptions{RelayMaxKbps: relayMaxKbps})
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
	if c.ctx.Err() != nil || c.page.Busy {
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
			c.useAccount(res.Token, res.ExpiresAt, res.Snapshot)
			if saveErr != nil {
				c.page.Message = "已登录，但本机未能保存凭据；重开客户端需要重新登录。"
			}
		})
	})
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
	if c.token == "" || !c.begin() {
		return
	}
	token := c.token
	go func() {
		snapshot, err := c.api.Devices(c.ctx, token)
		c.publish(func() {
			c.page.Busy = false
			c.acceptSnapshot(snapshot, err)
			c.startPoll()
		})
	}()
}

func (c *accountController) remove(id string) {
	if c.token == "" || id == c.deviceID || !c.begin() {
		return
	}
	token := c.token
	go func() {
		err := c.api.RemoveDevice(c.ctx, token, id)
		var snapshot account.Snapshot
		removed := err == nil
		if removed {
			snapshot, err = c.api.Devices(c.ctx, token)
		}
		c.publish(func() {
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
			c.startPoll()
		})
	}()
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
	if errors.Is(err, account.ErrSession) || (!c.expiresAt.IsZero() && !time.Now().Before(c.expiresAt)) {
		_ = c.forgetAccount() // already expired or revoked; a stale disk copy cannot authorize
		c.clearSession(account.ErrSession.Error())
		c.showGuestIdentity()
		return
	}
	if err != nil {
		if errors.Is(err, account.ErrPolicyBlocked) {
			c.stopWallpapers()
		}
		c.page.Message = err.Error() + "，设备状态可能已过期。"
		return
	}
	if snapshot.DeviceID != c.deviceID || snapshot.Username != c.page.Username {
		c.stopWallpapers()
		c.page.Message = "账户服务返回的设备身份不一致，已保留上次列表。"
		return
	}
	c.page.Message = ""
	c.showSnapshot(snapshot)
}

func (c *accountController) showSnapshot(snapshot account.Snapshot) {
	rows := make([]desktopui.AccountDevice, 0, len(snapshot.Devices))
	for _, d := range snapshot.Devices {
		rows = append(rows, desktopui.AccountDevice{ID: d.ID, Name: d.Name, Online: d.Online, Current: d.ID == snapshot.DeviceID, ViewAvailable: d.ViewAvailable})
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
	if c.token == "" || c.ctx.Err() != nil {
		return
	}
	c.pausePoll()
	ctx, cancel := context.WithCancel(c.ctx)
	c.pollCancel = cancel
	token := c.token
	go func() {
		ticker := time.NewTicker(account.HeartbeatPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				snapshot, err := c.api.Devices(ctx, token)
				c.publish(func() {
					if ctx.Err() == nil {
						c.acceptSnapshot(snapshot, err)
					}
				})
			}
		}
	}()
}
