package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nativevideo"
	"opengv/internal/proto"
)

func TestAppWindowControllerCaptureDenial(t *testing.T) {
	for _, tc := range []struct {
		hint, blocked bool
		status        byte
		want          string
	}{
		{true, true, proto.WindowUnavailable, "Windows 已拒绝窗口采集"},
		{false, true, proto.WindowUnavailable, "无法采集此窗口"},
		{true, false, proto.WindowUnavailable, "无法采集此窗口"},
		{true, true, proto.WindowBusy, "数量已达上限"},
	} {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		a.receiveList(proto.AppWindowList{Native: true, CaptureDeniedV1: tc.hint})
		key := proto.WindowStream{ID: 1, Stream: 2}
		p := &appProxy{WindowStream: key, video: &appVideo{}, focus: make(chan struct{})}
		a.windows[key.ID] = p
		a.videos.Store(key, p.video)
		f := proto.AppWindowFrame{WindowStream: key, Status: tc.status, InputBlocked: tc.blocked}
		a.applyAppFrame(p.video, f, image.Point{}, nil)
		if !p.view.Surface.Ended || p.video.active() || p.focus != nil || !strings.Contains(p.view.Surface.Status, tc.want) || a.desktop.Ended {
			t.Fatalf("capture failure did not retire just its proxy: %q", p.view.Surface.Status)
		}
	}
}

func TestAppWindowControllerCapability(t *testing.T) {
	p := &livePresenter{apps: newAppWorkspace(nil, &desktopui.Session{}, nil), schedule: func(func()) {}}
	l := &liveLink{presenter: p}
	info := []byte(`{"appWindowsV1":true}`)
	l.applyPeerInfo(info)
	if p.model.appWindowsV1 {
		t.Fatal("pre-admission")
	}
	p.model.quality.authorized = true
	l.applyPeerInfo(info)
	if !p.model.appWindowsV1 {
		t.Fatal("LAN capability missing")
	}
	l.watchOnly = true
	l.applyPeerInfo(info)
	if p.model.appWindowsV1 {
		t.Fatal("watcher")
	}
	l.watchOnly = false
	l.applyPeerInfo([]byte(`{}`))
	if p.model.appWindowsV1 {
		t.Fatal("legacy peer")
	}
}

func TestAppWindowLANScopeDoesNotSyncClipboard(t *testing.T) {
	f := &clipboardFixture{text: "local"}
	withClipboard(t, f)
	p := &livePresenter{schedule: func(func()) {}}
	l := &liveLink{presenter: p}
	l.applyPeerInfo([]byte(`{"limitedAssist":true,"appWindowsV1":true}`))
	l.applyPeerInfo([]byte(`{}`)) // an encoder update cannot expand the session's scope
	if !p.model.limitedAssist || !l.blockClipboard.Load() {
		t.Fatal("lost LAN restrictions")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l.remoteClipboard("remote")
	if err := l.syncClipboard(ctx); err != nil || l.clipText != "" || len(f.writes()) != 0 {
		t.Fatal("restricted LAN session accessed the clipboard")
	}
}

func TestAppWindowControllerWire(t *testing.T) {
	client, host := net.Pipe()
	host.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	callbacks := make(chan func(), 4)
	a := newAppWorkspace(nil, &desktopui.Session{}, nil)
	p := &livePresenter{apps: a, schedule: func(f func()) { callbacks <- f }}
	l := &liveLink{presenter: p, ctrl: client}
	done := make(chan error, 2)
	go func() { done <- l.runAppWindows(ctx) }()
	go func() { done <- l.readControl() }()
	defer func() { cancel(); host.Close(); client.Close(); <-done; <-done }()
	roundtrip := func(op byte, typ uint32, body []byte) {
		t.Helper()
		if got, err := proto.ReadType(host); err != nil || got != proto.CtrlAppWindowRequest {
			t.Fatalf("request: %v %v", got, err)
		}
		b, err := proto.ReadBlob(host, proto.MaxAppWindowRequest)
		if err != nil {
			t.Fatal(err)
		}
		q, err := proto.ParseAppWindowRequest(b)
		if err != nil || q.Op != op {
			t.Fatal("bad request", err)
		}
		if err = proto.WriteMsg(host, typ, proto.Blob(body)); err != nil {
			t.Fatal(err)
		}
		select {
		case fn := <-callbacks:
			fn()
		case <-time.After(time.Second):
			t.Fatal("UI update timeout")
		}
	}
	a.refresh()
	b, _ := json.Marshal(proto.AppWindowList{Windows: []proto.AppWindow{{ID: 3, Title: "文档\n测试", Width: 500, Height: 360}}})
	roundtrip(proto.WindowList, proto.CtrlAppWindowList, b)
	if a.view.Loading || len(a.view.Windows) != 1 || a.view.Windows[0].Title != "文档 测试" {
		t.Fatal(a.view.Windows)
	}
	key := proto.WindowStream{ID: 3, Stream: 5}
	// The old decoder route still exists when its last reply is dispatched.
	a.videos.Store(key, &appVideo{})
	a.send(proto.AppWindowRequest{WindowStream: key, Op: proto.WindowPull})
	// Closing a proxy and reopening it can race its first response. No native
	// window is allocated in this test: stale frames must not reach one.
	newer := &appProxy{WindowStream: proto.WindowStream{ID: 3, Stream: 6}}
	a.windows[3] = newer
	roundtrip(proto.WindowPull, proto.CtrlAppWindowFrame, proto.AppWindowFrame{WindowStream: key, Status: proto.WindowGone}.Marshal())
	if newer.view.Surface.Ended || len(a.requests) != 0 {
		t.Fatal("stale response reached new proxy")
	}
}

func TestAppWindowDecoderBounds(t *testing.T) {
	for _, w := range []int{321, proto.MaxAppWindowEdge + 1} {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, 21)), nil); err != nil {
			t.Fatal(err)
		}
		img := decodeAppImage(b.Bytes())
		if (img == nil) != (w > proto.MaxAppWindowEdge) {
			t.Errorf("width %d", w)
		}
	}
	if decodeAppImage([]byte("malformed")) != nil {
		t.Fatal("invalid JPEG accepted")
	}
}

func TestAppWindowTextNegotiation(t *testing.T) {
	a := newAppWorkspace(nil, &desktopui.Session{}, nil)
	p := &appProxy{WindowStream: proto.WindowStream{ID: 7, Stream: 3}}
	a.windows[p.ID] = p
	a.receiveList(proto.AppWindowList{Native: true})
	if p.view.OnText != nil {
		t.Fatal("native-only host implicitly accepted text")
	}
	a.receiveList(proto.AppWindowList{Native: true, TextInput: true})
	send := p.view.OnText
	if send == nil {
		t.Fatal("text was not enabled")
	}
	send("not armed")
	p.view.Surface.FrameWidth, p.view.Surface.FrameHeight = 800, 600
	p.focus = make(chan struct{})
	send("text\n")
	send("编辑🙂")
	if len(a.requests) != 1 {
		t.Fatal("expected one valid commit")
	}
	if q := <-a.requests; q.WindowStream != p.WindowStream || q.Op != proto.WindowText || q.Text != "编辑🙂" {
		t.Fatal("wrong commit destination")
	}
	a.receiveList(proto.AppWindowList{Denied: true})
	send("revoked")
	if p.view.OnText != nil || len(a.requests) != 0 {
		t.Fatal("denied catalog retained text access")
	}
	a.receiveList(proto.AppWindowList{TextInput: true})
	a.windows[p.ID] = &appProxy{WindowStream: proto.WindowStream{ID: 7, Stream: 4}}
	send("stale")
	if len(a.requests) != 0 {
		t.Fatal("commit reached a replacement proxy")
	}
}

type appDesktopStub struct {
	minimized, hidden, destroyed bool
	refuseMinimize, refuseShow   bool
	shows, flashes               int
}

func (w *appDesktopStub) IsDestroyed() bool { return w.destroyed }
func (w *appDesktopStub) IsVisible() bool   { return !w.hidden }
func (w *appDesktopStub) IsMinimized() bool { return w.minimized }
func (w *appDesktopStub) Minimize()         { w.minimized = !w.refuseMinimize }
func (w *appDesktopStub) ShowInactive() {
	w.shows++
	w.minimized = w.refuseShow
}
func (w *appDesktopStub) FlashFrame(on bool) {
	if on {
		w.flashes++
	}
}

func TestAppWindowDisconnectParkedDesktop(t *testing.T) {
	for _, tc := range []struct {
		name           string
		shows, flashes int
	}{
		{"foreground", 1, 0}, {"background", 0, 1}, {"restore failed", 1, 1},
		{"manual minimize", 0, 0}, {"restore then minimize", 0, 0}, {"already restored", 0, 0},
		{"minimize failed", 0, 0}, {"hidden", 0, 0}, {"destroyed", 0, 0}, {"local close", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p := appInputFixture()
			w := &appDesktopStub{minimized: tc.name == "manual minimize", refuseMinimize: tc.name == "minimize failed", refuseShow: tc.name == "restore failed"}
			a.parkDesktop(w)
			a.parkDesktop(w) // another proxy gets its first frame
			switch tc.name {
			case "restore then minimize":
				w.minimized = false
				a.releaseDesktopPark() // taskbar restore, not the proxy's desktop button
				w.Minimize()
			case "already restored":
				w.minimized = false // even before OnRestore, recheck actual state
			case "minimize failed":
				w.minimized = true // subsequently minimized by the user
			case "hidden":
				w.hidden = true
			case "destroyed":
				w.destroyed = true
			case "local close":
				a.close() // parent closed before a queued disconnect update
			}
			a.desktop.Ended = true
			a.closeAfterDisconnect(w, tc.name != "background")
			a.closeAfterDisconnect(w, true)
			if w.shows != tc.shows || w.flashes != tc.flashes {
				t.Fatalf("inactive shows=%d, taskbar alerts=%d", w.shows, w.flashes)
			}
			if !a.closed || a.desktopParked || p.video.active() || len(a.windows) != 0 {
				t.Fatal("disconnect retained a proxy or the automatic minimize claim")
			}
		})
	}
}

func TestAppWindowWakeCoalescesPolls(t *testing.T) {
	a := newAppWorkspace(nil, &desktopui.Session{}, nil)
	p := &appProxy{WindowStream: proto.WindowStream{ID: 7, Stream: 1}, native: true, video: &appVideo{}}
	a.windows[p.ID] = p
	a.wakeAppNow(p) // opening: no reply yet
	if len(a.requests) != 0 {
		t.Fatal("focus duplicated the initial pull")
	}
	p.timer = time.NewTimer(time.Hour)
	a.wakeAppNow(p)     // restore
	a.wakeAppNow(p)     // focus
	a.refreshAppPolls() // picker restore while the request is in flight
	if p.timer != nil || len(a.requests) != 1 {
		t.Fatal("focus and restore did not coalesce")
	}
	if q := <-a.requests; q.WindowStream != p.WindowStream || q.Op != proto.WindowPullNative {
		t.Fatal("wrong stream after wake")
	}
	p.timer = time.NewTimer(time.Hour)
	defer p.cancelPoll()
	p.view.Surface.Ended = true
	a.wakeAppNow(p)
	p.view.Surface.Ended = false
	delete(a.windows, p.ID)
	a.wakeAppNow(p)
	a.windows[p.ID] = p
	a.closed = true
	a.wakeAppNow(p)
	if len(a.requests) != 0 {
		t.Fatal("stale wake restarted polling")
	}
}

func TestAppWindowPixelsOnly(t *testing.T) {
	pic := image.Pt(120, 90)
	proxy := appProxy{presented: true, renderer: &nativevideo.Renderer{}}
	s := &proxy.view.Surface
	s.NativeVideo, s.FrameWidth, s.FrameHeight = true, 120, 90
	frame := proto.AppWindowFrame{Status: proto.WindowImage}
	if !proxy.pixelsOnly(frame, pic) || !proxy.pixelsOnly(proto.AppWindowFrame{Status: proto.WindowIdle}, image.Point{}) {
		t.Fatal("unnecessary layout for idle or same-sized bitmap")
	}
	for _, status := range []byte{proto.WindowResizing, proto.WindowUnavailable, proto.WindowGone, proto.WindowMinimized, proto.WindowBusy} {
		if proxy.pixelsOnly(proto.AppWindowFrame{Status: status}, image.Point{}) {
			t.Fatal("hidden status", status)
		}
	}
	for _, status := range []byte{proto.WindowIdle, proto.WindowImage} {
		if proxy.pixelsOnly(proto.AppWindowFrame{Status: status, InputBlocked: true}, pic) ||
			proxy.pixelsOnly(proto.AppWindowFrame{Status: status, Native: &proto.NativeWindowInfo{}}, pic) {
			t.Fatal("input or caret change missed", status)
		}
	}
	if proxy.pixelsOnly(frame, image.Pt(120, 88)) || proxy.pixelsOnly(frame, image.Point{}) {
		t.Fatal("invalid image dimensions")
	}
	for _, change := range []func(*appProxy){
		func(p *appProxy) { p.view.Surface.DisplayBusy = true },
		func(p *appProxy) { p.view.Surface.Ended = true },
		func(p *appProxy) { p.view.Surface.NativeVideo = false },
		func(p *appProxy) { p.view.Surface.FrameWidth = 0 },
		func(p *appProxy) { p.presented = false },
		func(p *appProxy) { p.renderer = nil },
	} {
		current := proxy
		change(&current)
		if current.pixelsOnly(frame, pic) {
			t.Fatal("lost UI invalidation")
		}
	}
}

func TestAppWindowDispatch(t *testing.T) {
	callbacks, builds, posted := 0, 0, 0
	p := &livePresenter{schedule: func(f func()) { builds++; f() }}
	do := func() { p.mu.Lock(); callbacks++; p.mu.Unlock() }
	p.dispatchApp(do)
	p.postApp = func(f func()) { posted++; f() }
	for range 60 {
		p.dispatchApp(do)
	}
	if callbacks != 61 || posted != 60 || builds != 1 {
		t.Fatalf("callbacks %d, app posts %d, parent invalidations %d", callbacks, posted, builds)
	}
}
