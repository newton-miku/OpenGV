package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
	"opengv/internal/mygowindow"
	"opengv/internal/nativevideo"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

type appReply struct {
	typ  uint32
	body []byte
}

type appWorkspace struct {
	requests chan proto.AppWindowRequest
	replies  chan appReply
	overflow chan struct{}
	videos   sync.Map // proto.WindowStream -> *appVideo, shared with the decoder
	// The viewer window, picker and proxies below are exclusively UI-thread owned.
	parent, picker        *mygo.Window
	desktop               *desktopui.Session
	input                 *liveInputQueue
	view                  desktopui.AppWindowPicker
	windows               map[uint64]*appProxy
	placements            map[proto.WindowStream]appPlacement
	generation            uint32
	closed, desktopParked bool
	native, textInput     bool
}

type appProxy struct {
	proto.WindowStream
	window            *mygo.Window
	view              desktopui.AppWindowView
	thumbnail         *ui.Bitmap
	previewed         time.Time
	renderer          *nativevideo.Renderer
	video             *appVideo
	timer             *time.Timer
	native, presented bool
	size              proxySize
}

func newAppWorkspace(parent *mygo.Window, s *desktopui.Session, input *liveInputQueue) *appWorkspace {
	a := &appWorkspace{parent: parent, desktop: s, input: input, windows: make(map[uint64]*appProxy),
		requests: make(chan proto.AppWindowRequest, 128), replies: make(chan appReply, proto.MaxAppWindows+1), overflow: make(chan struct{}, 1)}
	a.view = desktopui.AppWindowPicker{Refresh: a.refresh, Open: a.open, Desktop: a.showDesktop,
		Activate: a.activatePreview, Close: a.closePreview, ToggleLayout: a.toggleLayout}
	return a
}

// A JPEG or poll from a proxy must not invalidate the desktop model.
func (p *livePresenter) dispatchApp(fn func()) {
	p.mu.Lock()
	post := p.postApp
	p.mu.Unlock()
	if post == nil {
		post = p.schedule
	}
	post(fn)
}

// One ordered worker for the optional window channel. Validate both the reply
// generation and image dimensions before decoding. At most one pull may
// be in flight for each stream. A peer cannot push unsolicited pictures.
func (l *liveLink) runAppWindows(ctx context.Context) error {
	a := l.presenter.apps
	pending := map[proto.WindowStream]byte{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.overflow:
			return errors.New("窗口输入积压，会话已断开")
		case req := <-a.requests:
			if req.Op == proto.WindowPull || req.Op == proto.WindowPullNative || req.Op == proto.WindowList {
				if pending[req.WindowStream] != 0 {
					continue
				}
				pending[req.WindowStream] = req.Op
			}
			if err := l.send(proto.CtrlAppWindowRequest, proto.Blob(req.Marshal())); err != nil {
				return err
			}
		case reply := <-a.replies:
			if reply.typ == proto.CtrlAppWindowList {
				key := proto.WindowStream{}
				if pending[key] != proto.WindowList {
					return errors.New("收到未请求的窗口列表")
				}
				delete(pending, key)
				list, err := proto.ParseAppWindowList(reply.body)
				if err != nil {
					return err
				}
				for i := range list.Windows {
					list.Windows[i].Title = livePeerText(list.Windows[i].Title, 200)
				}
				l.presenter.dispatchApp(func() { a.receiveList(list) })
				continue
			}
			f, err := proto.ParseAppWindowFrame(reply.body)
			if err != nil {
				return err
			}
			if op := pending[f.WindowStream]; op == 0 || (f.Native != nil && op != proto.WindowPullNative) {
				return errors.New("收到未请求的独立窗口画面")
			}
			delete(pending, f.WindowStream)
			var pic *image.RGBA
			if f.Status == proto.WindowImage {
				pic = decodeAppImage(f.JPEG)
				f.JPEG = nil
				if pic == nil {
					f.Status = proto.WindowUnavailable
				}
			}
			a.deliverApp(f, pic, l.presenter.dispatchApp)
		}
	}
}

func decodeAppImage(b []byte) *image.RGBA {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > proto.MaxAppWindowEdge || cfg.Height > proto.MaxAppWindowEdge {
		return nil
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, img.Bounds(), img, image.Point{}, draw.Src)
	return rgba
}

func (l *liveLink) readAppReply(typ uint32) error {
	a := l.presenter.apps
	if a == nil || l.desktop != nil || l.watchOnly || l.videoOnly {
		return errors.New("当前会话不支持独立窗口")
	}
	limit := proto.MaxAppWindowFrame
	if typ == proto.CtrlAppWindowList {
		limit = proto.MaxAppWindowList
	}
	b, err := proto.ReadBlob(l.ctrl, limit)
	if err != nil {
		return err
	}
	select {
	case a.replies <- appReply{typ, b}:
		return nil
	default:
		return errors.New("独立窗口消息积压")
	}
}

func (a *appWorkspace) send(q proto.AppWindowRequest) {
	if a.closed {
		return
	}
	a.enqueue(q)
}

// No window state here: the video worker can repeat a plain pull.
func (a *appWorkspace) enqueue(q proto.AppWindowRequest) {
	if q.Op == proto.WindowInput && q.Event.Type == proto.InMouseAbs && len(a.requests) > 8 {
		return
	}
	select {
	case a.requests <- q:
	default:
		select {
		case a.overflow <- struct{}{}:
		default:
		}
	}
}

func showAppWindow(w *mygo.Window) {
	if !w.IsVisible() {
		w.Show()
	}
	if w.IsMinimized() {
		w.Restore()
	}
	w.Focus()
}

func (a *appWorkspace) showDesktop() {
	if !a.closed {
		a.desktopParked = false
		showAppWindow(a.parent)
	}
}

func (a *appWorkspace) invalidatePicker() {
	if a.picker != nil && a.picker.IsVisible() && !a.picker.IsMinimized() {
		desktopui.Invalidate(a.picker)
	}
}

func (a *appWorkspace) refresh() {
	if a.closed || a.view.Loading || a.view.Denied {
		return
	}
	a.view.Loading = true
	a.view.Windows = nil
	a.view.Notice = ""
	a.send(proto.AppWindowRequest{Op: proto.WindowList})
	a.invalidatePicker()
}

func (a *appWorkspace) refreshAppPolls() {
	for _, p := range a.windows {
		a.pollAppNow(p)
	}
}

func (a *appWorkspace) showPicker() {
	if a.closed || a.desktop.Ended {
		return
	}
	a.desktop.ResetInput()
	if a.picker != nil {
		showAppWindow(a.picker)
		a.refreshAppPolls()
		a.invalidatePicker()
		return
	}
	a.view.Peer = a.desktop.PeerName
	a.picker = mygo.NewWindow(mygo.WindowOptions{Title: "OpenGV · 独立窗口", Width: 540, Height: 645, MinWidth: 420, MinHeight: 450, UseContentSize: true, Content: ui.View(a.view.View)})
	a.picker.OnRestore(a.refreshAppPolls)
	a.picker.OnClosed(func() { a.picker = nil })
	a.refresh()
	a.refreshAppPolls()
}

func (a *appWorkspace) receiveList(list proto.AppWindowList) {
	if a.closed {
		return
	}
	a.view.Loading, a.view.Denied = false, list.Denied
	a.view.Windows = list.Windows
	a.native = list.Native
	if a.textInput != list.TextInput {
		a.textInput = list.TextInput
		for _, p := range a.windows {
			a.configureAppText(p)
			if p.window != nil {
				desktopui.Invalidate(p.window)
			}
		}
	}
	for _, item := range list.Windows {
		if p := a.windows[item.ID]; p != nil {
			p.window.SetTitle(a.title(item.Title))
			if preview := a.preview(p.WindowStream); preview != nil {
				preview.Title = item.Title
			}
		}
	}
	a.invalidatePicker()
}

// Only the approved catalog can enable text. In particular, native size
// support alone does not mean that an older host accepts WindowText.
func (a *appWorkspace) configureAppText(p *appProxy) {
	v := &p.view
	v.Surface.ResetInput()
	v.OnText = nil
	if a.textInput {
		v.OnText = func(text string) {
			if a.textInput && a.windows[p.ID] == p && proto.ValidAppWindowText(text) {
				a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowText, Text: text})
			}
		}
	}
}

func (a *appWorkspace) title(title string) string {
	return title + "  ·  远程 — " + a.desktop.PeerName
}

func (a *appWorkspace) open(item proto.AppWindow) {
	if a.closed || a.view.Denied {
		return
	}
	if p := a.windows[item.ID]; p != nil {
		showAppWindow(p.window)
		return
	}
	if item.Minimized || len(a.windows) >= proto.MaxAppWindows || a.view.Loading {
		return
	}
	if a.view.Tiled {
		a.restoreLayout()
	}
	a.generation++
	p := &appProxy{native: a.native, WindowStream: proto.WindowStream{ID: item.ID, Stream: a.generation}}
	a.windows[item.ID] = p
	a.view.Opened = append(a.view.Opened, desktopui.AppWindowPreview{WindowStream: p.WindowStream, Title: item.Title, Status: "连接中…"})
	a.view.Notice = ""
	a.invalidatePicker()
	v := &p.view
	s := &v.Surface
	layout := bindVideoLayout(s)
	s.Status = "正在连接应用窗口…"
	s.PeerName = a.desktop.PeerName
	s.OnInput = func(in desktopui.SessionInput) bool {
		it, ok := liveInputFromUI(in, a.input.wheelDIPs)
		if !ok {
			return false
		}
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowInput, X: uint16(in.X), Y: uint16(in.Y), Event: a.input.mapKey(it.event)})
		return true
	}
	s.OnInputReset = func() { a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowBlur}) }
	a.configureAppText(p)
	v.Picker, v.Desktop = a.showPicker, a.showDesktop
	v.TogglePin = func() { v.Pinned = !v.Pinned; p.window.SetAlwaysOnTop(v.Pinned) }
	anchor := a.parent.Bounds()
	if a.picker != nil {
		anchor = a.picker.Bounds()
	}
	area := mygo.Screen.DisplayMatching(anchor).WorkArea
	center := image.Pt(area.X+area.Width/2, area.Y+area.Height/2)
	offset := (len(a.windows) - 1) * 24
	b := proxyBounds(area, center.Add(image.Pt(offset, offset)), image.Pt(item.Width, item.Height))
	p.window = mygo.NewWindow(mygo.WindowOptions{Title: a.title(item.Title), UseContentSize: true, Hidden: true,
		Width: b.Width, Height: b.Height, MinWidth: 260, MinHeight: 150,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, Transparent: true, Content: ui.View(v.View)})
	p.renderer = mygowindow.NewVideo(p.window.NativeHandle())
	layout.attach(p.renderer.SetLayout)
	video := &appVideo{submit: p.renderer.Submit}
	video.presented = func() {
		if video.notePresented() {
			p.window.Update(func() { a.firstAppFrame(p) })
		}
	}
	video.failed = func(error) {
		if video.active() {
			desktopui.Update(p.window, func() { a.failAppVideo(p) })
		}
	}
	p.video = video
	a.videos.Store(p.WindowStream, video)
	p.window.OnResize(p.renderer.Redraw)
	p.window.OnMinimize(func() { p.renderer.SetMinimized(true) })
	p.window.OnRestore(func() { p.renderer.SetMinimized(false) })
	p.window.SetContentBounds(b)
	s.Window = desktopui.WindowControls{Minimize: p.window.Minimize, ToggleMaximize: p.window.ToggleMaximize, IsMaximized: p.window.IsMaximized, Close: p.window.Close}
	p.window.OnMaximize(func() { desktopui.Invalidate(p.window) })
	p.window.OnUnmaximize(func() { desktopui.Invalidate(p.window) })
	if p.native {
		p.trackResize()
	}
	winapi.SetProxyTaskbarGroup(p.window.NativeHandle(), p.Stream)
	p.window.OnClose(func(*mygo.CloseEvent) { winapi.SetProxyTaskbarGroup(p.window.NativeHandle(), 0) })
	deactivate := func() {
		p.video.interrupt()
		s.Deactivate()
		desktopui.Invalidate(p.window)
	}
	p.window.OnBlur(deactivate)
	p.window.OnMinimize(deactivate)
	wake := func() { a.wakeAppNow(p) }
	p.window.OnRestore(wake)
	p.window.OnFocus(wake)
	p.window.OnClosed(func() {
		a.retireAppVideo(p)
		p.renderer.Close()
		if a.windows[p.ID] != p {
			return
		}
		s.ResetInput()
		delete(a.windows, p.ID)
		p.thumbnail = nil
		s.FrameWidth, s.FrameHeight = 0, 0
		a.view.Opened = slices.DeleteFunc(a.view.Opened, func(v desktopui.AppWindowPreview) bool { return v.WindowStream == p.WindowStream })
		if !a.closed && a.view.Tiled {
			a.restoreLayout()
		}
		if !s.Ended {
			a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowClose})
		}
		a.invalidatePicker()
		if !a.closed && len(a.windows) == 0 && a.desktopParked && !a.parent.IsDestroyed() {
			a.showDesktop()
		}
	})
	p.window.Show()
	a.pull(p)
}

// Focus and minimization are sampled only on the UI thread.
type appWindowActivity interface {
	IsFocused() bool
	IsMinimized() bool
}

// Applying the size, completing DXGI Present and focusing the proxy can
// happen in any order. All three paths must pass the same guard.
func (p *appProxy) canParkDesktop(w appWindowActivity) bool {
	s := &p.view.Surface
	return !p.presented && !s.Ended && !s.DisplayBusy && s.FrameWidth > 0 && s.FrameHeight > 0 &&
		p.video != nil && p.video.wasPresented() && w.IsFocused() && !w.IsMinimized()
}

func (a *appWorkspace) firstAppFrame(p *appProxy) {
	if a.closed || a.windows[p.ID] != p || !p.canParkDesktop(p.window) {
		return
	}
	p.presented = true
	if a.picker != nil {
		a.picker.Hide()
	}
	if a.parent.IsVisible() && !a.parent.IsMinimized() {
		a.desktopParked = true
		a.parent.Minimize()
	}
}

func (a *appWorkspace) failAppVideo(p *appProxy) {
	s := &p.view.Surface
	if a.closed || a.windows[p.ID] != p || s.Ended || !p.video.active() {
		return
	}
	a.retireAppVideo(p)
	s.ResetInput()
	s.Ended, s.Status = true, "无法呈现应用窗口，请检查显卡驱动后重试"
	s.FrameWidth, s.FrameHeight = 0, 0
	p.renderer.Clear()
	p.thumbnail = nil
	if preview := a.preview(p.WindowStream); preview != nil {
		preview.Frame, preview.Status = nil, "不可用"
		a.invalidatePicker()
	}
	a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowClose})
}

func appPollDelay(w appWindowActivity) time.Duration {
	if w.IsMinimized() {
		return time.Second
	}
	if w.IsFocused() {
		return 40 * time.Millisecond
	}
	return 140 * time.Millisecond
}

func (a *appWorkspace) applyAppFrame(video *appVideo, f proto.AppWindowFrame, size image.Point, thumb *image.RGBA) {
	p := a.windows[f.ID]
	if a.closed || p == nil || p.WindowStream != f.WindowStream || p.video != video || !video.active() {
		return
	}
	s := &p.view.Surface
	if s.Ended {
		return
	}
	p.cancelPoll()
	paintOnly := p.pixelsOnly(f, size)
	if f.InputBlocked && !p.view.InputBlocked {
		s.ResetInput()
	}
	p.view.InputBlocked = f.InputBlocked
	if f.Status == proto.WindowImage || f.Status == proto.WindowIdle {
		a.updateNative(p, f.Native)
	}
	// Give the active app priority. A resize keeps the previous frame visible
	// during WGC pool recreation, but its obsolete coordinates cannot be used.
	delay := appPollDelay(p.window)
	if f.Status != proto.WindowIdle && f.Status != proto.WindowImage {
		s.ResetInput()
		s.DisplayBusy = f.Status == proto.WindowResizing
		if !s.DisplayBusy {
			p.renderer.Clear()
			p.thumbnail = nil
			p.size.changed = false
			s.FrameWidth, s.FrameHeight = 0, 0
		}
	}
	switch f.Status {
	case proto.WindowImage:
		s.DisplayBusy = false
		w, h := size.X, size.Y
		if w != s.FrameWidth || h != s.FrameHeight {
			s.ResetInput()
		}
		s.FrameWidth, s.FrameHeight = w, h
		a.firstAppFrame(p)
		if thumb != nil && (p.thumbnail == nil || a.picker != nil && a.picker.IsVisible() && !a.picker.IsMinimized() && time.Since(p.previewed) >= time.Second) {
			p.thumbnail = ui.NewBitmap(thumb)
			p.previewed = time.Now()
		}
	case proto.WindowMinimized:
		s.Status = "远端窗口已最小化，还原后自动继续"
		delay = 600 * time.Millisecond
	case proto.WindowResizing:
		s.Status = "正在适应远端窗口…"
	case proto.WindowGone:
		// A closed source should disappear from Alt+Tab just as a local
		// application does. The proxy's close handler retires only this stream.
		a.view.Windows = slices.DeleteFunc(a.view.Windows, func(item proto.AppWindow) bool { return item.ID == p.ID })
		a.view.Notice = "远端窗口已关闭或隐藏，可刷新列表查看其他应用。"
		p.window.Close()
		return
	case proto.WindowUnavailable:
		s.Status = "无法采集该窗口，请关闭此窗口后重试"
		s.Ended = true
	case proto.WindowBusy:
		s.Status = "独立窗口数量已达上限"
		s.Ended = true
	}
	if f.Status != proto.WindowIdle {
		if preview := a.preview(p.WindowStream); preview != nil {
			previous := *preview
			preview.Frame, preview.Status = nil, "连接中…"
			if p.thumbnail != nil {
				preview.Frame = p.thumbnail
			}
			switch f.Status {
			case proto.WindowMinimized:
				preview.Status = "远端已最小化"
			case proto.WindowResizing:
				preview.Status = "调整中…"
			case proto.WindowBusy, proto.WindowUnavailable:
				preview.Status = "不可用"
			}
			if preview.Frame != previous.Frame || preview.Status != previous.Status {
				a.invalidatePicker()
			}
		}
	}
	if !paintOnly {
		desktopui.Invalidate(p.window)
	}
	if s.Ended {
		a.retireAppVideo(p)
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowClose})
		return
	}
	if p.window.IsMinimized() {
		delay = time.Second
	}
	a.scheduleAppPoll(p, delay, p.window.Update)
}

func (a *appWorkspace) scheduleAppPoll(p *appProxy, delay time.Duration, post func(func())) {
	var next *time.Timer
	next = time.AfterFunc(delay, func() {
		post(func() {
			// A callback already posted when the user restored this window
			// must not consume the timer belonging to a newer frame.
			if p.timer == next {
				a.pollAppNow(p)
			}
		})
	})
	p.timer = next
}

// WindowIdle can still carry a cursor, caret, native resize or input
// state change. Only an unchanged idle reply can skip painting altogether.
func (p *appProxy) pixelsOnly(f proto.AppWindowFrame, size image.Point) bool {
	s := &p.view.Surface
	if p.renderer == nil || !p.presented || !s.NativeVideo || s.FrameWidth <= 0 || s.FrameHeight <= 0 || s.Ended || s.DisplayBusy ||
		p.view.InputBlocked != f.InputBlocked || f.Native != nil {
		return false
	}
	return f.Status == proto.WindowIdle || f.Status == proto.WindowImage && size == image.Pt(s.FrameWidth, s.FrameHeight)
}

func (p *appProxy) cancelUITimer() bool {
	if p.timer == nil {
		return false
	}
	p.timer.Stop()
	p.timer = nil
	return true
}

func (p *appProxy) cancelPoll() bool {
	pending := p.video.cancel(false)
	return p.cancelUITimer() || pending
}

func (a *appWorkspace) retireAppVideo(p *appProxy) {
	p.video.cancel(true)
	p.cancelUITimer()
	a.videos.CompareAndDelete(p.WindowStream, p.video)
}

// A timer means the last reply has been handled and no pull is in flight.
// With no timer, cancelPoll still invalidates the old steady policy so the
// in-flight reply picks up the new focus or picker state on the UI thread.
func (a *appWorkspace) pollAppNow(p *appProxy) {
	if a.closed || a.windows[p.ID] != p || p.view.Surface.Ended || !p.cancelPoll() {
		return
	}
	a.pull(p)
}

// Restore and focus often arrive together, including during the initial
// Show. Only a pending timer can be expedited. A completed Present may
// still need to park the desktop even when a request is already in flight.
func (a *appWorkspace) wakeAppNow(p *appProxy) {
	a.pollAppNow(p)
	a.firstAppFrame(p)
}

func (a *appWorkspace) close() {
	if a == nil || a.closed {
		return
	}
	a.closed = true
	// Stop all decoder timers before closing even the first native window.
	for _, p := range a.windows {
		a.retireAppVideo(p)
	}
	if a.picker != nil {
		a.picker.Close()
	}
	for _, p := range a.windows {
		p.window.Close()
	}
	a.view.Windows, a.view.Opened, a.placements = nil, nil, nil
}

// Copy only the small selector thumbnail. The full RGBA image stays with
// the native presenter, and is never passed into the UI scene.
func appThumbnail(src *image.RGBA) *image.RGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	step := max(1, (w+191)/192, (h+107)/108)
	thumb := image.NewRGBA(image.Rect(0, 0, (w+step-1)/step, (h+step-1)/step))
	for y := range thumb.Rect.Dy() {
		for x := range thumb.Rect.Dx() {
			thumb.SetRGBA(x, y, src.RGBAAt(src.Rect.Min.X+x*step, src.Rect.Min.Y+y*step))
		}
	}
	return thumb
}
