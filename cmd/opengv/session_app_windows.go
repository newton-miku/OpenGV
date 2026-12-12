package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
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
	// The viewer window, picker and proxies below are exclusively UI-thread owned.
	parent, picker *mygo.Window
	desktop        *desktopui.Session
	input          *liveInputQueue
	view           desktopui.AppWindowPicker
	windows        map[uint64]*appProxy
	generation     uint32
	closed         bool
}

type appProxy struct {
	proto.WindowStream
	window *mygo.Window
	view   desktopui.AppWindowView
	bitmap *ui.Bitmap
	timer  *time.Timer
}

func newAppWorkspace(parent *mygo.Window, s *desktopui.Session, input *liveInputQueue) *appWorkspace {
	a := &appWorkspace{parent: parent, desktop: s, input: input, windows: make(map[uint64]*appProxy),
		requests: make(chan proto.AppWindowRequest, 128), replies: make(chan appReply, proto.MaxAppWindows+1), overflow: make(chan struct{}, 1)}
	a.view = desktopui.AppWindowPicker{Opened: make(map[uint64]bool), Refresh: a.refresh, Open: a.open, Desktop: a.showDesktop}
	return a
}

// One ordered worker for the optional window channel. Validate both the reply
// generation and image dimensions before decoding. The UI requests another
// frame only after presentation, never on an unbounded push from a peer.
func (l *liveLink) runAppWindows(ctx context.Context) error {
	a := l.presenter.apps
	pending := map[proto.WindowStream]bool{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.overflow:
			return errors.New("窗口输入积压，会话已断开")
		case req := <-a.requests:
			if req.Op == proto.WindowPull || req.Op == proto.WindowList {
				if pending[req.WindowStream] {
					continue
				}
				pending[req.WindowStream] = true
			}
			if err := l.send(proto.CtrlAppWindowRequest, proto.Blob(req.Marshal())); err != nil {
				return err
			}
		case reply := <-a.replies:
			if reply.typ == proto.CtrlAppWindowList {
				key := proto.WindowStream{}
				if !pending[key] {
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
				l.presenter.schedule(func() { a.receiveList(list) })
				continue
			}
			f, err := proto.ParseAppWindowFrame(reply.body)
			if err != nil {
				return err
			}
			if !pending[f.WindowStream] {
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
			l.presenter.schedule(func() { a.present(f, pic) })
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
	if w.IsMinimized() {
		w.Restore()
	}
	w.Focus()
}

func (a *appWorkspace) showDesktop() {
	if !a.closed {
		showAppWindow(a.parent)
	}
}

func (a *appWorkspace) invalidatePicker() {
	if a.picker != nil {
		a.picker.Invalidate()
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

func (a *appWorkspace) showPicker() {
	if a.closed || a.desktop.Ended {
		return
	}
	a.desktop.ResetInput()
	if a.picker != nil {
		showAppWindow(a.picker)
		return
	}
	a.view.Peer = a.desktop.PeerName
	a.picker = mygo.NewWindow(mygo.WindowOptions{Title: "OpenGV · 独立窗口", Width: 510, Height: 535, MinWidth: 420, MinHeight: 360, UseContentSize: true, Content: ui.View(a.view.View)})
	a.picker.OnClosed(func() { a.picker = nil })
	a.refresh()
}

func (a *appWorkspace) receiveList(list proto.AppWindowList) {
	if a.closed {
		return
	}
	a.view.Loading, a.view.Denied = false, list.Denied
	a.view.Windows = list.Windows
	for _, item := range list.Windows {
		if p := a.windows[item.ID]; p != nil {
			p.window.SetTitle(a.title(item))
		}
	}
	a.invalidatePicker()
}

func (a *appWorkspace) title(item proto.AppWindow) string {
	return "OpenGV · " + item.Title + " — " + a.desktop.PeerName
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
	if a.desktop.MouseModeRelative {
		a.view.Notice = "请先在完整桌面切换为绝对鼠标模式。"
		return
	}
	a.generation++
	p := &appProxy{WindowStream: proto.WindowStream{ID: item.ID, Stream: a.generation}}
	a.windows[item.ID], a.view.Opened[item.ID] = p, true
	a.view.Notice = ""
	a.invalidatePicker()
	v := &p.view
	s := &v.Surface
	s.Status = "正在连接应用窗口…"
	s.DisplayNotice = "远程窗口 · " + a.desktop.PeerName
	s.OnInput = func(in desktopui.SessionInput) bool {
		it, ok := liveInputFromUI(in, a.input.wheelDIPs)
		if !ok {
			return false
		}
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowInput, X: uint16(in.X), Y: uint16(in.Y), Event: a.input.mapKey(it.event)})
		return true
	}
	s.OnInputReset = func() { a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowBlur}) }
	v.Picker, v.Desktop = a.showPicker, a.showDesktop
	v.TogglePin = func() { v.Pinned = !v.Pinned; p.window.SetAlwaysOnTop(v.Pinned) }
	scale := min(1.0, 1120/float64(item.Width), 720/float64(item.Height))
	p.window = mygo.NewWindow(mygo.WindowOptions{Title: a.title(item), UseContentSize: true, Hidden: true,
		Width: max(410, int(float64(item.Width)*scale)), Height: max(230, 40+int(float64(item.Height)*scale)),
		MinWidth: 400, MinHeight: 210, Content: ui.View(v.View)})
	winapi.SetProxyTaskbarGroup(p.window.NativeHandle(), p.Stream)
	p.window.OnClose(func(*mygo.CloseEvent) { winapi.SetProxyTaskbarGroup(p.window.NativeHandle(), 0) })
	p.window.OnBlur(s.ResetInput)
	p.window.OnClosed(func() {
		if p.timer != nil {
			p.timer.Stop()
		}
		s.ResetInput()
		delete(a.windows, p.ID)
		delete(a.view.Opened, p.ID)
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowClose})
		a.invalidatePicker()
	})
	p.window.Show()
	a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPull})
}

func (a *appWorkspace) present(f proto.AppWindowFrame, pic *image.RGBA) {
	p := a.windows[f.ID]
	if a.closed || p == nil || p.WindowStream != f.WindowStream {
		return
	}
	s := &p.view.Surface
	s.DisplayNotice = "远程窗口 · " + a.desktop.PeerName
	if f.InputBlocked {
		s.DisplayNotice = "请在远端将应用置前，再单击画面"
	}
	delay := 80 * time.Millisecond
	if f.Status != proto.WindowIdle && f.Status != proto.WindowImage {
		s.ResetInput()
		s.Frame = nil
		p.bitmap = nil
		s.FrameWidth, s.FrameHeight = 0, 0
	}
	switch f.Status {
	case proto.WindowImage:
		w, h := pic.Rect.Dx(), pic.Rect.Dy()
		if w != s.FrameWidth || h != s.FrameHeight {
			s.ResetInput()
		}
		if p.bitmap == nil {
			p.bitmap = ui.NewBitmap(pic)
		} else {
			p.bitmap.Update(pic)
		}
		s.Frame, s.FrameWidth, s.FrameHeight = p.bitmap, w, h
	case proto.WindowMinimized:
		s.Status = "远端窗口已最小化，还原后自动继续"
		delay = 600 * time.Millisecond
	case proto.WindowResizing:
		s.Status = "正在适应远端窗口…"
	case proto.WindowGone:
		s.Status = "远端窗口已关闭或不可见，请刷新窗口列表"
		s.Ended = true
	case proto.WindowUnavailable:
		s.Status = "无法采集该窗口，请关闭此窗口后重试"
		s.Ended = true
	case proto.WindowBusy:
		s.Status = "独立窗口数量已达上限"
		s.Ended = true
	}
	p.window.Invalidate()
	if s.Ended {
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowClose})
		return
	}
	if p.window.IsMinimized() {
		delay = time.Second
	}
	p.timer = time.AfterFunc(delay, func() {
		p.window.Update(func() {
			if !a.closed && a.windows[p.ID] == p {
				a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPull})
			}
		})
	})
}

func (a *appWorkspace) close() {
	if a == nil || a.closed {
		return
	}
	a.closed = true
	if a.picker != nil {
		a.picker.Close()
	}
	for _, p := range a.windows {
		p.window.Close()
	}
	a.view.Windows = nil
}
