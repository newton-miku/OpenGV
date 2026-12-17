package main

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"opengv/internal/appupdate"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

// Set only by the official release workflow and matching online previews.
// A self-hosted or local build must not replace itself with another service.
var updateSource string

const (
	updateCheckInterval = 12 * time.Hour
	updateCheckRetry    = 15 * time.Minute
	updateIdleRetry     = time.Minute
)

type updatePackage interface {
	Apply(func(string) error) error
	Discard()
}

type updateController struct {
	ctx      context.Context
	post     func(func())
	ui       *desktopui.SoftwareUpdates
	store    mediapref.UpdateStore
	check    func(context.Context) (*appupdate.Release, error)
	download func(context.Context, *appupdate.Release, func(int)) (updatePackage, error)
	acquire  func() (func(), error)
	quit     func()

	// UI-thread state, read after the window loop has stopped during exit.
	offer      *appupdate.Release
	ready      updatePackage
	guard      func()
	cancel     context.CancelFunc
	background bool
	timer      *time.Timer
	generation uint64
	workers    sync.WaitGroup
	// The UI loop may close before consuming a successful worker result.
	staged chan updatePackage
}

func attachUpdates(ctx context.Context, post func(func()), a *desktopui.App, sessions *sessionRegistry, quit func()) *updateController {
	if updateSource != "github" || runtime.GOARCH != "amd64" || !appupdate.ValidVersion(version) {
		return nil
	}
	c := &updateController{
		ctx: ctx, post: post, ui: &a.Updates, store: mediapref.LocalUpdateStore(), quit: quit,
		check: func(ctx context.Context) (*appupdate.Release, error) { return appupdate.Check(ctx, version) },
		download: func(ctx context.Context, r *appupdate.Release, progress func(int)) (updatePackage, error) {
			p, err := r.Download(ctx, progress)
			if err != nil {
				return nil, err
			}
			return p, nil
		},
		acquire: func() (func(), error) {
			// Include children that have launched but not yet reported an HWND.
			sessions.mu.Lock()
			pending := len(sessions.byAddr) != 0
			sessions.mu.Unlock()
			if pending || a.HasInboundSession() {
				return nil, errSessionRoleBusy
			}
			return acquireSessionRole(true)
		},
	}
	c.bind()
	c.schedule(30 * time.Second)
	return c
}

// The UI owns both the timer and the network state. Even a tick already
// posted to MyGo must not override a manual check or a later opt-out.
func (c *updateController) schedule(delay time.Duration) {
	c.generation++
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if delay <= 0 || c.ctx.Err() != nil || !c.ui.Automatic || c.ready != nil {
		return
	}
	generation := c.generation
	c.timer = time.AfterFunc(delay, func() {
		if c.ctx.Err() == nil {
			c.post(func() {
				if generation == c.generation {
					c.start(true, false)
				}
			})
		}
	})
}

func (c *updateController) bind() {
	c.staged = make(chan updatePackage, 1)
	u := c.ui
	u.Progress = -1
	u.OnCheck = func() { c.start(false, false) }
	u.Status = "从 GitHub 获取 OpenGV 发布版本"
	enabled, err := c.store.Read()
	if err != nil {
		u.Status = "无法读取自动更新设置，仍可手动检查"
		return
	}
	u.Automatic = enabled
	u.OnAutomatic = func(on bool) {
		if c.ctx.Err() != nil || c.guard != nil || on == u.Automatic {
			return
		}
		if err := c.store.Save(on); err != nil {
			u.SettingError = "更新设置保存失败，请重试"
			return
		}
		u.SettingError = ""
		u.Automatic = on
		if !on {
			c.schedule(0)
			if c.background && c.cancel != nil {
				c.cancel()
			}
		}
		if c.ready != nil {
			c.readyStatus()
			return
		}
		if on {
			c.start(true, false)
		}
	}
}

func (c *updateController) start(auto, download bool) {
	u := c.ui
	if c.ctx.Err() != nil || u.Busy || c.ready != nil || auto && !u.Automatic || download && c.offer == nil {
		return
	}
	if auto {
		// Don't compete with real-time video. Recheck before downloading.
		unlock, err := c.acquire()
		if err != nil {
			u.Status = "等待远程会话结束后自动检查"
			if download {
				u.Status = "发现新版本，会话结束后自动下载"
			}
			c.schedule(updateIdleRetry)
			return
		}
		unlock()
	}
	c.schedule(0)
	ctx, cancel := context.WithCancel(c.ctx)
	c.cancel, c.background = cancel, auto
	u.Busy = true
	u.Progress = -1
	u.OnDownload = nil
	if !download {
		u.Status = "正在检查更新…"
		u.Latest = ""
		c.offer = nil
		c.workers.Go(func() {
			defer cancel()
			r, err := c.check(ctx)
			cancelled := ctx.Err() != nil
			c.post(func() {
				if c.ctx.Err() != nil {
					return
				}
				u.Busy = false
				c.cancel = nil
				switch {
				case cancelled || auto && !u.Automatic:
					u.Status = "已取消自动检查"
				case err != nil:
					u.Status = "检查失败，请稍后重试"
					c.schedule(updateCheckRetry)
					if errors.Is(err, appupdate.ErrMetadata) {
						u.Status = "发布包信息不完整，暂不更新"
					}
				case r == nil:
					u.Status = "当前已是最新版本"
					c.schedule(updateCheckInterval)
				default:
					c.offer = r
					u.Latest = r.Tag
					u.Status = "发现新版本"
					u.OnDownload = func() { c.start(false, true) }
					if u.Automatic {
						c.start(true, true)
					}
				}
			})
		})
		return
	}
	r := c.offer
	u.Progress = 0
	u.Status = "正在下载更新…"
	// Protect sessions that start after the download. This is only polled
	// on progress and never for a download explicitly started by the user.
	nextProbe := time.Now().Add(time.Second)
	interrupted := false
	c.workers.Go(func() {
		defer cancel()
		p, err := c.download(ctx, r, func(n int) {
			if ctx.Err() != nil {
				return
			}
			c.post(func() {
				if c.ctx.Err() == nil && u.Busy && c.offer == r && n > u.Progress {
					u.Progress = n
					if auto && !interrupted && time.Now().After(nextProbe) {
						nextProbe = time.Now().Add(time.Second)
						unlock, err := c.acquire()
						if err != nil {
							interrupted = true
							cancel()
						} else {
							unlock()
						}
					}
				}
			})
		})
		cancelled := ctx.Err() != nil
		if p != nil {
			c.staged <- p
		}
		c.post(func() {
			if c.ctx.Err() != nil {
				return
			}
			u.Busy = false
			c.cancel = nil
			u.Progress = -1
			if p != nil {
				p = <-c.staged
			}
			if interrupted || cancelled || auto && !u.Automatic || err != nil || p == nil {
				if p != nil {
					p.Discard()
				}
				u.Status = "下载失败，请检查网络和程序目录权限"
				if interrupted && u.Automatic {
					u.Status = "已暂停，会话结束后重新下载"
					c.schedule(updateIdleRetry)
				} else if cancelled || auto && !u.Automatic {
					u.Status = "已取消自动下载"
				} else if errors.Is(err, appupdate.ErrIntegrity) {
					u.Status = "更新包校验失败，已拒绝安装"
					c.schedule(updateCheckInterval)
				} else {
					c.schedule(updateCheckRetry)
				}
				u.OnDownload = func() { c.start(false, true) }
				return
			}
			c.ready = p
			c.readyStatus()
			u.OnRestart = c.restart
		})
	})
}

func (c *updateController) readyStatus() {
	c.ui.Status = "更新包已校验，可立即重启安装"
	if c.ui.Automatic {
		c.ui.Status = "更新包已校验，退出 OpenGV 时自动安装"
	}
}

func (c *updateController) restart() {
	if c.ctx.Err() != nil || c.ready == nil || c.guard != nil {
		return
	}
	release, err := c.acquire()
	if err != nil {
		c.ui.Status = "请先结束远程会话，再重启更新"
		return
	}
	c.guard = release
	c.ui.Busy = true
	c.quit()
}

// Called once after the main loop and all session workers have stopped.
// The main-instance lock must be released before the new process starts.
func (c *updateController) finish(clean bool, releaseMain func()) {
	if c == nil {
		return
	}
	c.schedule(0)
	c.workers.Wait()
	select {
	case p := <-c.staged:
		p.Discard()
	default:
	}
	if c.ready == nil {
		return
	}
	defer c.ready.Discard()
	restart := c.guard != nil
	if restart {
		defer c.guard()
	}
	if !clean || !restart && !c.ui.Automatic {
		return
	}
	if !restart {
		release, err := c.acquire()
		if err != nil {
			return
		}
		defer release()
	}
	var launch func(string) error
	if restart {
		launch = func(exe string) error {
			return launchUpdatedClient(exec.Command(exe), releaseMain)
		}
	}
	if err := c.ready.Apply(launch); err != nil {
		log.Print("OpenGV 更新未完成，请检查程序目录写入权限和备份。")
		if restart {
			startupNotice("OpenGV 更新未完成，请重新打开程序并重试。")
		}
	}
}
