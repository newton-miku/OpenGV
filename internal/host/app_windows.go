package host

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// Only the built-in LAN receiver has the local UI for the additional consent.
// The web adapter shares that receiver implementation, but not this scope.
func (s *session) allowAppWindows(client bool) bool {
	return client && !s.watchOnly && s.limitedAssist && s.h != nil && s.h.localAssistance && !s.h.webInvite && s.desktop == nil
}

type appWindowHub struct {
	requestMu sync.Mutex
	requests  []proto.AppWindowRequest
	ready     chan struct{}
	done      chan struct{}
	prompt    bool // protected by session.inputMu, including desktop input
	// Everything below belongs to the single WGC worker.
	asked, allowed bool
	catalog        map[uint64]winapi.ShareableWindow
	open           map[uint64]*appCapture
}

type appCapture struct {
	proto.WindowStream
	target                 winapi.ShareableWindow
	source                 *winapi.WindowCapture
	size                   image.Point
	lastPull, waitingSince time.Time
	reopened               bool
	blocked                bool
	detailsAt, resizedAt   time.Time
	nativeSize             image.Point
	details                winapi.WindowDetails
	hints                  proto.WindowHints
}

func newAppWindowHub() *appWindowHub {
	return &appWindowHub{
		requests: make([]proto.AppWindowRequest, 0, 128), ready: make(chan struct{}, 1),
		done: make(chan struct{}), open: make(map[uint64]*appCapture),
	}
}

func windowMotion(q proto.AppWindowRequest) bool {
	return q.Op == proto.WindowInput && q.Event.Type == proto.InMouseAbs
}

// Keep the control reader independent of slow window capture and consent.
// Only adjacent moves of the same stream can replace one another. Under
// pressure, sacrifice motion before a discrete request (buttons and wheel
// carry their own positions). Never silently drop a key-up or blur.
func (a *appWindowHub) enqueue(q proto.AppWindowRequest) bool {
	a.requestMu.Lock()
	defer a.requestMu.Unlock()
	n := len(a.requests)
	if n > 0 && windowMotion(q) {
		tail := &a.requests[n-1]
		if windowMotion(*tail) && tail.WindowStream == q.WindowStream {
			*tail = q
			return true
		}
	}
	if n == cap(a.requests) {
		i := slices.IndexFunc(a.requests, windowMotion)
		if i < 0 {
			return windowMotion(q)
		}
		a.requests = slices.Delete(a.requests, i, i+1)
	}
	a.requests = append(a.requests, q)
	if n == 0 {
		a.ready <- struct{}{}
	}
	return true
}

// The single window worker consumes one ready token before each dequeue.
// Pass it on while work remains, without holding requestMu over native calls.
func (a *appWindowHub) dequeue() proto.AppWindowRequest {
	a.requestMu.Lock()
	defer a.requestMu.Unlock()
	q := a.requests[0]
	a.requests = slices.Delete(a.requests, 0, 1)
	if len(a.requests) > 0 {
		a.ready <- struct{}{}
	}
	return q
}

// Don't read the socket here: the original desktop and its pings keep running
// during the prompt. The request is tied to this connection and expires once.
func (s *session) approveAppWindows() bool {
	// Suspend the ordinary desktop controls before publishing the prompt. The
	// requesting viewer must not be able to click its own approval button.
	s.inputMu.Lock()
	if !s.inputAllowedLocked() {
		s.inputMu.Unlock()
		return false
	}
	s.apps.prompt = true
	s.releaseAll()
	s.inputMu.Unlock()
	defer func() { s.inputMu.Lock(); s.apps.prompt = false; s.inputMu.Unlock() }()
	h := s.h
	r := &ConsentRequest{host: h, peer: s.c.RemoteAddr().String(), appWindows: true, decision: make(chan bool, 1), expires: time.Now().Add(controlConsentTimeout)}
	h.confirmMu.Lock()
	if h.confirmReq != nil || !h.enabled.Load() || h.closing.Load() {
		h.confirmMu.Unlock()
		return false
	}
	h.confirmReq = r
	h.confirmMu.Unlock()
	var allow bool
	select {
	case allow = <-r.decision:
	case <-s.apps.done:
	case <-s.inputLocalDone:
	case <-time.After(time.Until(r.expires)):
	}
	h.confirmMu.Lock()
	defer h.confirmMu.Unlock()
	h.confirmReq = nil
	return allow && !r.revoked && !s.stop.Load() && h.enabled.Load() && !h.closing.Load() && time.Now().Before(r.expires)
}

func (a *appWindowHub) refresh(rows []winapi.ShareableWindow) proto.AppWindowList {
	list := proto.AppWindowList{Native: true, TextInput: true}
	next := make(map[uint64]winapi.ShareableWindow)
	for _, w := range rows {
		w.Title = strings.TrimSpace(w.Title)
		if w.Title == "" || w.ProcessID == uint32(os.Getpid()) {
			continue
		}
		var id uint64
		// Retain only currently open identities across catalog generations.
		for key, c := range a.open {
			if t := c.target; t.WindowID == w.WindowID && t.ProcessID == w.ProcessID && t.ThreadID == w.ThreadID {
				id = key
				break
			}
		}
		for id == 0 {
			var buf [8]byte
			rand.Read(buf[:])
			candidate := binary.LittleEndian.Uint64(buf[:])
			if _, used := next[candidate]; !used && a.open[candidate] == nil {
				id = candidate
			}
		}
		next[id] = w
		list.Windows = append(list.Windows, proto.AppWindow{ID: id, Title: w.Title, Width: int(w.Bounds.Width()), Height: int(w.Bounds.Height()), Minimized: w.Minimized})
	}
	a.catalog = next
	return list
}

func (s *session) serveAppWindows() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a := s.apps
	defer func() {
		for _, c := range a.open {
			c.source.Close()
		}
	}()
	for !s.stop.Load() {
		var q proto.AppWindowRequest
		select {
		case <-a.done:
			return
		case <-s.inputLocalDone:
			return
		case <-a.ready:
			q = a.dequeue()
		}
		if s.stop.Load() || s.h.closing.Load() {
			return
		}
		if q.Op == proto.WindowList {
			if !a.asked {
				a.asked = true
				a.allowed = s.approveAppWindows()
			}
			list := proto.AppWindowList{Denied: !a.allowed}
			if a.allowed && !s.stop.Load() {
				list = a.refresh(winapi.ShareableWindows())
			}
			b, err := json.Marshal(list)
			if err != nil || len(b) > proto.MaxAppWindowList || s.send(proto.CtrlAppWindowList, proto.Blob(b)) != nil {
				return
			}
			continue
		}
		if !a.allowed {
			continue
		}
		c := a.open[q.ID]
		if q.Op == proto.WindowPull || q.Op == proto.WindowPullNative {
			frame := s.pullAppRequest(q, time.Now())
			if s.stop.Load() || s.send(proto.CtrlAppWindowFrame, proto.Blob(frame.Marshal())) != nil {
				return
			}
		} else if c != nil && c.WindowStream == q.WindowStream {
			switch q.Op {
			case proto.WindowClose:
				s.retireApp(c)
			case proto.WindowBlur:
				s.releaseApp(c.WindowStream)
			case proto.WindowInput, proto.WindowText:
				s.appInput(c, q, c.target.PrepareInput)
			}
		}
	}
}

func (s *session) retireApp(c *appCapture) {
	s.releaseApp(c.WindowStream)
	c.source.Close()
	delete(s.apps.open, c.ID)
}

// The extension is requested only after the host advertised it in an approved
// catalog. Size hints can target an existing stream only, never a catalog row.
func (s *session) pullAppRequest(q proto.AppWindowRequest, now time.Time) proto.AppWindowFrame {
	if q.Op != proto.WindowPullNative {
		return s.pullWindow(q.WindowStream, now)
	}
	c := s.apps.open[q.ID]
	if q.Width != 0 && c != nil && c.WindowStream == q.WindowStream && c.size.X > 0 && c.details.Resizable &&
		now.Sub(c.resizedAt) >= 100*time.Millisecond {
		c.resizedAt = now
		s.inputMu.Lock()
		if s.canInjectLocked() && c.target.ResizeVisible(c.size, int(q.Width), int(q.Height)) {
			if s.inputOwner == q.WindowStream {
				s.changeInputOwner(proto.WindowStream{})
			}
			c.size = image.Point{}
		}
		s.inputMu.Unlock()
	}
	f := s.pullWindow(q.WindowStream, now)
	c = s.apps.open[q.ID]
	if c == nil || c.WindowStream != q.WindowStream || c.size.X <= 0 || (f.Status != proto.WindowImage && f.Status != proto.WindowIdle) {
		return f
	}
	f.Native = c.nativeInfo(now, s.windowHints(c))
	return f
}

// Sample the system caret and pointer only for the live, clicked foreground
// app. Other captures and background previews never see desktop cursor data.
func (s *session) windowHints(c *appCapture) (h proto.WindowHints) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.canInjectLocked() && !s.mouseRelative && s.inputOwner == c.WindowStream && s.apps.allowed && !c.blocked {
		h.Cursor, h.CaretX, h.CaretY, h.CaretH = c.target.InputHints(c.size)
	}
	return h
}

// Cursor-only changes can accompany idle replies without requesting icons,
// reading the title on every frame or constructing a new JPEG.
func (c *appCapture) nativeInfo(now time.Time, hints proto.WindowHints) *proto.NativeWindowInfo {
	d := c.details
	if c.size != c.nativeSize || now.Sub(c.detailsAt) >= time.Second {
		var ok bool
		d, ok = c.target.Details(c.detailsAt.IsZero())
		if !ok {
			return nil
		}
		c.detailsAt = now
	}
	changed := c.nativeSize != c.size || d.DPI != c.details.DPI || d.Title != c.details.Title || d.Resizable != c.details.Resizable
	if !changed && c.hints == hints {
		return nil
	}
	n := &proto.NativeWindowInfo{Width: c.size.X, Height: c.size.Y, DPI: d.DPI, Resizable: d.Resizable, WindowHints: hints}
	if changed {
		n.Title, n.Icon = d.Title, d.Icon
		c.nativeSize = c.size
		d.Icon = nil
		c.details = d
	}
	c.hints = hints
	return n
}

// One outstanding pull per proxy. Idle applications cost no JPEG traffic, and
// a slow viewer naturally reduces capture rate instead of building a queue.
func (s *session) pullWindow(key proto.WindowStream, now time.Time) proto.AppWindowFrame {
	a := s.apps
	f := proto.AppWindowFrame{WindowStream: key, Status: proto.WindowGone}
	c := a.open[key.ID]
	if c == nil {
		target, ok := a.catalog[key.ID]
		if !ok {
			return f
		}
		if len(a.open) >= proto.MaxAppWindows {
			f.Status = proto.WindowBusy
			return f
		}
		c = &appCapture{WindowStream: key, target: target}
		a.open[key.ID] = c
	} else if c.WindowStream != key {
		return f
	}
	f.InputBlocked = c.blocked
	if now.Sub(c.lastPull) < 32*time.Millisecond {
		f.Status = proto.WindowIdle
		return f
	}
	c.lastPull = now
	if status := s.appVisibility(c); status != 0 {
		f.Status = status
		return f
	}
	f.Status = proto.WindowUnavailable
	if c.source == nil {
		c.source = winapi.OpenWindowCapture(c.target)
		if c.source == nil {
			s.retireApp(c)
			return f
		}
		if c.waitingSince.IsZero() {
			c.waitingSince = now
		}
	}
	pic, size, ok := c.source.Next(proto.MaxAppWindowEdge)
	if !ok {
		if status := s.appVisibility(c); status != 0 {
			f.Status = status
		} else {
			s.retireApp(c)
		}
		return f
	}
	if pic == nil {
		f.Status = proto.WindowIdle
		if c.size != size {
			s.releaseApp(key)
			c.size = image.Point{}
			f.Status = proto.WindowResizing
			if c.waitingSince.IsZero() {
				c.waitingSince = now
			}
			elapsed := now.Sub(c.waitingSince)
			if elapsed > 5*time.Second {
				f.Status = proto.WindowUnavailable
				s.retireApp(c)
			} else if elapsed > 700*time.Millisecond && !c.reopened {
				// A static window may have painted its last frame into the old,
				// now undersized pool. Reopen this HWND once to prime a full
				// frame, without requiring another user interaction or extending
				// the deadline. Never fall back to capturing the desktop.
				c.source.Close()
				c.source = nil
				c.reopened = true
			}
		}
		return f
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 82}) != nil || buf.Len() > proto.MaxAppWindowJPEG {
		buf.Reset()
		if jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 48}) != nil || buf.Len() > proto.MaxAppWindowJPEG {
			s.retireApp(c)
			return f
		}
	}
	if status := s.appVisibility(c); status != 0 {
		f.Status = status
		return f
	}
	c.size = size
	c.waitingSince, c.reopened = time.Time{}, false
	f.Status, f.JPEG = proto.WindowImage, buf.Bytes()
	return f
}

// Recheck after GPU readback/encoding as well: minimizing during a pull is
// a reversible pause, not an error, and no last frame should be sent.
func (s *session) appVisibility(c *appCapture) byte {
	ok, mini := c.target.State()
	if !ok {
		s.retireApp(c)
		delete(s.apps.catalog, c.ID)
		return proto.WindowGone
	}
	if mini {
		s.releaseApp(c.WindowStream)
		c.source.Close()
		c.source = nil
		c.size = image.Point{}
		c.blocked = false
		c.nativeSize = image.Point{}
		c.waitingSince, c.reopened = time.Time{}, false
		return proto.WindowMinimized
	}
	return 0
}

func (s *session) releaseApp(key proto.WindowStream) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.inputOwner == key {
		s.changeInputOwner(proto.WindowStream{})
	}
}

// inputMu serializes the desktop and all proxies. Release held input on a
// source transition, even if a delayed blur or key-up arrives afterwards.
func (s *session) changeInputOwner(key proto.WindowStream) {
	if s.inputOwner == key {
		return
	}
	s.releaseAll()
	s.inputOwner = key
}

func (s *session) appInput(c *appCapture, q proto.AppWindowRequest, prepare func(image.Point, int32, int32, bool, bool) bool) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if !s.canInjectLocked() || c.size.X <= 0 || c.size.Y <= 0 || s.mouseRelative || c.WindowStream != q.WindowStream {
		return
	}
	e := q.Event
	text := q.Op == proto.WindowText
	if text {
		if s.apps == nil || !s.apps.allowed || s.apps.open[q.ID] != c || !proto.ValidAppWindowText(q.Text) {
			return
		}
	} else if q.Op != proto.WindowInput || !validDesktopInput(e) {
		return
	}
	// Only a deliberate left press can acquire ownership. A queued commit or
	// shortcut must not bring a window to the front or move the pointer.
	click := !text && e.Type == proto.InMouseBtn && e.P1 == 1 && e.P2 == 1
	if !click && s.inputOwner != c.WindowStream {
		return
	}
	if !prepare(c.size, int32(q.X), int32(q.Y), click, text || e.Type == proto.InKey) {
		if s.inputOwner == c.WindowStream {
			s.changeInputOwner(proto.WindowStream{})
		}
		c.blocked = true
		return
	}
	// Native focus/geometry checks can outlive a disconnect. The stop
	// watcher cannot take inputMu until we return.
	if s.inputOwner != c.WindowStream {
		if !s.canInjectLocked() {
			return
		}
		c.hints = proto.WindowHints{} // resend even if a previous owner had the same caret
		s.changeInputOwner(c.WindowStream)
	}
	if !s.canInjectLocked() {
		return
	}
	c.blocked = false
	rejected := s.inputRejected
	if text {
		s.injectTextLocked(q.Text)
	} else if e.Type != proto.InMouseAbs { // already positioned by PrepareInput
		s.inject(e)
	}
	// A failed press cannot authorize subsequent text. Never retry a partial
	// Unicode write: a prefix may already have reached the application.
	if s.inputRejected != rejected {
		s.changeInputOwner(proto.WindowStream{})
		c.blocked = true
	}
}
