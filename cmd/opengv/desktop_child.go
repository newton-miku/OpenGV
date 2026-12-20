package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/media"
	"opengv/internal/mediapref"
	"opengv/internal/nat"
)

const desktopChildFlag = "account-desktop-child"
const desktopWallpaperMax = 48 << 10
const desktopChildMax = 8192 + desktopWallpaperMax/3*4 // base64 of a bounded, local-only thumbnail

// The record travels only over the inherited pipe, never via process arguments,
// environment, disk or logs. Closing the pipe ends the child's session.
type desktopChildRequest struct {
	Token, Self, Target, Label string
	ICE                        desktopICE
	Access                     account.DesktopAccess
	ViewOnly                   bool `json:",omitempty"` // same-account video invitation; no control fallback
	BrokerICE                  bool `json:",omitempty"` // control child resolves after acceptance
	Password                   string
	Tool                       string `json:",omitempty"` // tool window the child opens after connecting
	Wallpaper                  []byte `json:",omitempty"` // private pipe, never an invitation field
}

func desktopDeviceID(s string) bool {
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

func (r desktopChildRequest) validate() error {
	if len(r.Wallpaper) > desktopWallpaperMax || (len(r.Wallpaper) > 0 && r.Access != account.DesktopDirectory) {
		return errors.New("设备壁纸参数无效")
	}
	if !account.ValidSecret(r.Token) || !desktopDeviceID(r.Self) || !desktopDeviceID(r.Target) || r.Self == r.Target ||
		len(r.Label) == 0 || len(r.Label) > 160 || !utf8.ValidString(r.Label) || strings.IndexFunc(r.Label, unicode.IsControl) >= 0 {
		return errors.New("公网会话启动信息无效")
	}
	if r.ViewOnly && (r.Access != account.DesktopDirectory || r.Password != "" || r.Tool != "") {
		return errors.New("仅观看只接受同账号设备邀请")
	}
	if r.Tool != "" && (!r.allowToolWindow() || !desktopui.ValidDeviceTool(r.Tool)) {
		return errors.New("公网会话工具参数无效")
	}
	switch r.Access {
	case account.DesktopDirectory, account.DesktopIDAsk:
		if r.Password != "" {
			return errors.New("会话授权参数无效")
		}
	case account.DesktopIDPassword:
		if len(r.Password) == 0 || len(r.Password) > 128 || !utf8.ValidString(r.Password) || strings.IndexFunc(r.Password, unicode.IsControl) >= 0 {
			return errors.New("设备密码格式无效")
		}
	default:
		return errors.New("会话授权方式无效")
	}
	if r.BrokerICE {
		ice := r.ICE
		if r.ViewOnly || ice.LoopbackOnly || ice.hasManualICE() || (ice.DirectOnly && ice.RelayOnly) {
			return errors.New("按会话获取公网配置时只接受一种本机连接策略")
		}
		return nil
	}
	if r.ICE.DirectOnly {
		return errors.New("仅直连会话须在获准后向服务器获取 STUN 配置")
	}
	_, err := r.ICE.options()
	return err
}

func (r desktopChildRequest) controlICE(ctx context.Context, api *account.Client) (nat.ProbeOptions, error) {
	ice := r.ICE
	if r.BrokerICE {
		resolver := accountDesktopController{api: api, ice: ice}
		var err error
		if ice.DirectOnly {
			ice, err = resolver.resolveDirectICE(ctx)
		} else {
			ice, err = resolver.resolveICE(ctx, r.Token)
		}
		if err != nil {
			return nat.ProbeOptions{}, err
		}
	}
	return ice.options()
}

func readDesktopChildRequest(in *bufio.Reader) (desktopChildRequest, error) {
	b, err := in.ReadSlice('\n')
	defer clear(b)
	if err != nil || len(b) > desktopChildMax {
		return desktopChildRequest{}, errors.New("公网会话启动信息不完整或过长")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var req desktopChildRequest
	if err := d.Decode(&req); err != nil || d.Decode(new(any)) != io.EOF {
		return desktopChildRequest{}, errors.New("公网会话启动信息格式无效")
	}
	if err := req.validate(); err != nil {
		return desktopChildRequest{}, err
	}
	return req, nil
}

// renderedDesktopWindow is a local reference to the specific child that rendered a frame.
// It is never sent on the wire or supplied by a remote peer.
type renderedDesktopWindow struct {
	hwnd     uintptr
	show     func() error
	openTool func(string) error
	preview  *image.RGBA
	live     context.Context
}

// A terminal update carries no window, thumbnail, or peer-supplied text.
type desktopWindowState struct {
	window *renderedDesktopWindow
	reason sessionEndReason
}

func readChildDesktopWindow(ctx context.Context, r io.Reader, child *os.Process, directory bool, publish func(desktopWindowState)) {
	rec := &sessionRecord{pid: child.Pid, process: child}
	readDesktopWindowEvents(ctx, r, directory, func(hwnd uintptr, action func(uintptr) error) error {
		return rec.withOwnedWindow(hwnd, sessionWindowPID, action)
	}, publish)
}

// Only an explicitly launched directory session may attach one thumbnail of its
// rendered peer frame to ready. Other launches carry lifecycle only. An error window is not
// an active session, even when it remains open until its owner dismisses it.
func readDesktopWindowEvents(ctx context.Context, r io.Reader, directory bool, owned func(uintptr, func(uintptr) error) error, publish func(desktopWindowState)) {
	live, retire := context.WithCancel(ctx)
	defer retire()
	end := func(reason sessionEndReason) {
		retire() // An already-queued UI click must not reactivate an ended session.
		if publish != nil {
			publish(desktopWindowState{reason: reason})
		}
	}
	ready, ended := false, false
	readWindowRecords(r, directory, func(ev sessionEvent) {
		if ended {
			return
		}
		switch ev.Event {
		case "ready":
			hwnd := ev.HWND
			if !ready && ev.Reason == "" && live.Err() == nil && hwnd != 0 && owned(hwnd, nil) == nil {
				ready = true
				if publish != nil {
					publish(desktopWindowState{window: &renderedDesktopWindow{hwnd: hwnd, live: live, preview: decodeDetailPreview(ev.Preview), show: func() error {
						if live.Err() != nil {
							return errors.New("会话窗口已结束")
						}
						return owned(hwnd, showSessionWindow)
					}}})
				}
			}
		case "ended":
			if ev.HWND == 0 {
				ended = true
				var reason sessionEndReason
				if !ready && live.Err() == nil && ev.Reason.notice() != "" {
					reason = ev.Reason
				}
				end(reason)
			}
		}
	})
	if !ended {
		end("")
	} // An early EOF also drops the connected badge.
}

func launchAccountDesktopWindow(ctx context.Context, req desktopChildRequest, devHTTP bool, videoState func(desktopWindowState)) error {
	if err := req.validate(); err != nil {
		return err
	}
	child, err := os.Executable()
	if err != nil {
		return err
	}
	release, err := acquireSessionRole(false)
	if err != nil {
		return err
	}
	defer release()
	b, err := json.Marshal(req)
	if err != nil || len(b)+1 > desktopChildMax {
		clear(b)
		return errors.New("公网会话启动信息过长")
	}
	b = append(b, '\n')
	defer clear(b)
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	defer w.Close()
	statusIn, statusOut, err := os.Pipe()
	if err != nil {
		return err
	}
	defer statusIn.Close()
	defer statusOut.Close()
	args := []string{"--" + desktopChildFlag, reportSessionStateFlag}
	if devHTTP {
		args = append(args, "--account-dev-http")
	}
	// The session lives in the child, so the punch switch has to travel with it.
	if desktopPunchEnabled() {
		args = append(args, "--desktop-punch")
	}
	cmd := exec.CommandContext(ctx, child, args...)
	cmd.Dir = filepath.Dir(child)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r, statusOut, os.Stderr
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		_ = w.Close()
		return os.ErrProcessDone
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开公网会话窗口：%w", err)
	}
	// The child checks its own role before creating an invitation.
	release()
	_ = r.Close()
	_ = statusOut.Close()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		readChildDesktopWindow(ctx, statusIn, cmd.Process, req.Access == account.DesktopDirectory, func(s desktopWindowState) {
			if win := s.window; win != nil && req.allowToolWindow() {
				win.openTool = desktopToolLauncher(win.live, w)
			}
			if videoState != nil {
				videoState(s)
			}
		})
	}()
	// Let already-written terminal records reach the parent even when the
	// child exited first. Bound the wait if another writer kept the pipe open.
	defer func() {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-drained:
		case <-timer.C:
			_ = statusIn.Close()
			<-drained
		}
	}()
	_, writeErr := w.Write(b)
	clear(b)
	if writeErr != nil {
		_ = w.Close()
		_ = cmd.Wait()
		return fmt.Errorf("向会话窗口传递启动信息：%w", writeErr)
	}
	if err := cmd.Wait(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("公网会话窗口已退出：%w", err)
	}
	return ctx.Err()
}

func runAccountDesktopChild(in *os.File, devHTTP, report bool) error {
	defer in.Close()
	reader := bufio.NewReaderSize(in, desktopChildMax+1)
	timeout := time.AfterFunc(6*time.Second, func() { _ = in.Close() })
	req, err := readDesktopChildRequest(reader)
	if !timeout.Stop() && err == nil {
		return errors.New("公网会话启动超时")
	}
	if err != nil {
		return err
	}
	api, err := account.NewClient(accountServerURL, devHTTP)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var current atomic.Pointer[livePresenter]
	allowed := req.allowToolWindow()
	go func() {
		defer cancel() // pipe closure, malformed command, or cancellation
		readDesktopToolRequests(reader, allowed, func(tool string) {
			if p := current.Load(); p != nil {
				p.scheduleDirectoryTool(ctx, tool)
			}
		})
	}()
	// A stale or unreadable wallpaper must not prevent a real connection.
	var backdrop wallpaperPreview
	if len(req.Wallpaper) != 0 {
		backdrop, _ = decodeWallpaper(req.Wallpaper, "")
		req.Wallpaper = nil
	}
	var probe *sessionDecoderProbe
	if !req.ViewOnly && mediapref.PreferHardwareDecode() {
		probe = newSessionDecoderProbe(media.PublicDecoderMask)
	}
	return runLiveWindow(ctx, req.Label, req.ViewOnly, report, req.Access == account.DesktopDirectory && backdrop.source == nil, req.Tool, probe, backdrop.source, func(ctx context.Context, p *livePresenter, input *liveInputQueue) error {
		if req.ViewOnly {
			options, err := req.ICE.options()
			if err != nil {
				return err
			}
			return connectAccountView(ctx, api, req.Token, req.Self, req.Target, options, func(phase string) {
				p.update(func(m *liveSessionModel) { m.status = phase })
			}, func(link context.Context, g account.ViewGrant, peer *nat.ViewPeer, info nat.ViewStreamInfo) error {
				return playAccountView(link, g, peer, info, p)
			})
		}
		password := req.Password
		req.Password = ""
		current.Store(p)
		defer current.Store(nil)
		return connectDesktopWithICE(ctx, api, req.Token, req.Self, req.Target, func(ctx context.Context) (nat.ProbeOptions, error) {
			return req.controlICE(ctx, api)
		}, req.Access, password, func(phase string) {
			p.update(func(m *liveSessionModel) { m.status = phase })
		}, func(ctx context.Context, v account.DesktopInvitation, peer *nat.DesktopPeer) error {
			return playAccountDesktop(ctx, api, req.Token, v, peer, p, input, probe)
		})
	})
}
