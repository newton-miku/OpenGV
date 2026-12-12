package host

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

func TestAppWindowScopeAndCatalog(t *testing.T) {
	s := &session{h: &Host{localAssistance: true}, limitedAssist: true, apps: newAppWindowHub()}
	if !s.allowAppWindows(true) || s.allowAppWindows(false) {
		t.Fatal("missing capability gate")
	}
	s.watchOnly = true
	if s.allowAppWindows(true) {
		t.Fatal("watcher")
	}
	s.watchOnly = false
	s.h.webInvite = true
	if s.allowAppWindows(true) {
		t.Fatal("web invite")
	}
	s.h.webInvite = false
	s.desktop = &desktopMediaLink{}
	if s.allowAppWindows(true) {
		t.Fatal("account channel")
	}
	w := winapi.ShareableWindow{WindowID: 114455, ProcessID: 12345, ThreadID: 52, Title: "  文档  ", Bounds: winapi.WindowBounds{Left: -300, Right: 100, Bottom: 525}}
	own := w
	own.ProcessID = uint32(os.Getpid())
	own.Title = "never send this"
	a := s.apps
	list := a.refresh([]winapi.ShareableWindow{w, own})
	b, _ := json.Marshal(list)
	decoded, err := proto.ParseAppWindowList(b)
	if err != nil || !decoded.Native || len(decoded.Windows) != 1 || decoded.Windows[0].Title != "文档" || decoded.Windows[0].Width != 400 || bytes.Contains(b, []byte("ProcessID")) {
		t.Fatalf("catalog: %v %s", err, b)
	}
	id := list.Windows[0].ID
	key := proto.WindowStream{ID: id, Stream: 1}
	a.open[id] = &appCapture{WindowStream: key, target: w}
	if a.refresh([]winapi.ShareableWindow{w}).Windows[0].ID != id {
		t.Fatal("lost active proxy")
	}
	w.ThreadID++
	if a.refresh([]winapi.ShareableWindow{w}).Windows[0].ID == id {
		t.Fatal("reused identity")
	}
	delete(a.open, id)
	if s.pullWindow(key, time.Now()).Status != proto.WindowGone {
		t.Fatal("stale source not rejected")
	}
}

func TestAppWindowConsentSuspendsInputAndIsOneShot(t *testing.T) {
	for _, allow := range []bool{true, false} {
		s, effects := newShutdownSession(false)
		s.inputOps.text = func(string) { effects.add("text") }
		_, s.c = watchTestPipe(t)
		s.h = &Host{localAssistance: true}
		s.h.SetEnabled(true)
		s.apps = newAppWindowHub()
		result := make(chan bool, 1)
		go func() { result <- s.approveAppWindows() }()
		deadline := time.Now().Add(time.Second)
		for s.h.PendingConsent() == nil && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		r := s.h.PendingConsent()
		if r == nil || !r.AppWindows() {
			t.Fatal("missing local permission request")
		}
		down := proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}
		s.applyInput(down)
		s.typeText("test")
		key := proto.WindowStream{ID: 42, Stream: 1}
		s.appInput(&appCapture{WindowStream: key, size: image.Pt(200, 100)},
			proto.AppWindowRequest{WindowStream: key, Op: proto.WindowInput, Event: down},
			func(image.Point, int32, int32, bool, bool) bool { effects.add("focus"); return true })
		if len(effects.snapshot()) != 0 {
			t.Fatal("remote could approve its own request")
		}
		if !r.Answer(allow) || <-result != allow || r.Answer(true) || s.h.PendingConsent() != nil {
			t.Fatal("wrong permission lifetime")
		}
		s.applyInput(down)
		s.stopInput()
		if !slices.Equal(effects.snapshot(), []string{"button 1 true", "button 1 false"}) {
			t.Fatal(effects.snapshot())
		}
	}
}

func TestAppWindowHeldInputOwnership(t *testing.T) {
	s, effects := newShutdownSession(false)
	key := proto.WindowStream{ID: 42, Stream: 1}
	c := &appCapture{WindowStream: key, size: image.Pt(1024, 600)}
	q := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowInput, Event: proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}, X: 123, Y: 65535}
	hit := true
	check := func(size image.Point, x, y int32, activate, keyboard bool) bool {
		if size != c.size || x != 123 || y != 65535 || !activate || keyboard {
			t.Fatal("wrong input geometry or intent")
		}
		return hit
	}
	s.appInput(c, q, check)
	s.releaseApp(proto.WindowStream{ID: 42, Stream: 2})
	if len(effects.snapshot()) != 1 {
		t.Fatal("stale blur released current source")
	}
	hit = false
	s.appInput(c, q, check)
	if !c.blocked || !slices.Equal(effects.snapshot(), []string{"button 1 true", "button 1 false"}) {
		t.Fatal(effects.snapshot())
	}
	hit = true
	s.stopInput()
	s.appInput(c, q, check)
	if len(effects.snapshot()) != 2 {
		t.Fatal("input after stop")
	}
}

// A private white test window is the only capture target. No real catalog,
// desktop pixels, network, user input or filesystem output are involved.
func TestAppWindowPrivateStream(t *testing.T) {
	if os.Getenv("OGV_TEST_APP_WINDOW") != "1" {
		t.Skip("requires interactive Windows with WGC")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("OpenGV private window pipeline")
	h, _, err := u.NewProc("CreateWindowExW").Call(0x08000000, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0x90000006, 8, 8, 210, 132, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if h == 0 {
		t.Fatal(err)
	}
	defer u.NewProc("DestroyWindow").Call(h)
	u.NewProc("UpdateWindow").Call(h)
	var target winapi.ShareableWindow
	for _, w := range winapi.ShareableWindows() {
		if w.WindowID == h {
			target = w
			break
		}
	}
	if target.WindowID == 0 {
		t.Fatal("missing own test window")
	}
	viewer, server := watchTestPipe(t)
	viewer.SetDeadline(time.Now().Add(8 * time.Second))
	s, _ := newShutdownSession(false)
	s.h = &Host{localAssistance: true}
	s.c = server
	s.limitedAssist = true
	s.apps = newAppWindowHub()
	s.apps.asked, s.apps.allowed = true, true
	s.apps.catalog = map[uint64]winapi.ShareableWindow{7: target}
	complete := make(chan struct{})
	ctrl := make(chan struct{})
	go func() { defer close(complete); s.serveAppWindows() }()
	go func() { defer close(ctrl); s.controlLoop() }()
	defer func() { viewer.Close(); <-ctrl; close(s.apps.done); <-complete }()
	pull := func() proto.AppWindowFrame {
		q := proto.AppWindowRequest{WindowStream: proto.WindowStream{ID: 7, Stream: 9}, Op: proto.WindowPullNative}
		if e := proto.WriteMsg(viewer, proto.CtrlAppWindowRequest, proto.Blob(q.Marshal())); e != nil {
			t.Fatal(e)
		}
		readWatchTestType(t, viewer, proto.CtrlAppWindowFrame)
		b, e := proto.ReadBlob(viewer, proto.MaxAppWindowFrame)
		if e != nil {
			t.Fatal(e)
		}
		f, e := proto.ParseAppWindowFrame(b)
		if e != nil || f.WindowStream != q.WindowStream {
			t.Fatal("bad reply", e)
		}
		return f
	}
	waitImage := func() {
		t.Helper()
		for {
			f := pull()
			if f.Status == proto.WindowResizing || f.Status == proto.WindowIdle {
				time.Sleep(90 * time.Millisecond)
				continue
			}
			pic, e := jpeg.Decode(bytes.NewReader(f.JPEG))
			if e != nil || f.Status != proto.WindowImage {
				t.Fatalf("frame status=%d err=%v", f.Status, e)
			}
			if f.Native == nil || f.Native.Width != pic.Bounds().Dx() || f.Native.Height != pic.Bounds().Dy() || f.Native.DPI < 48 || f.Native.Resizable {
				t.Fatalf("capture metadata mismatch: %+v", f.Native)
			}
			r, _, _, _ := pic.At(80, 50).RGBA()
			if r < 60000 {
				t.Fatal("wrong image")
			}
			break
		}
	}
	waitImage()
	show := u.NewProc("ShowWindow")
	show.Call(h, 7) // SW_SHOWMINNOACTIVE
	time.Sleep(90 * time.Millisecond)
	if f := pull(); f.Status != proto.WindowMinimized || len(f.JPEG) != 0 {
		t.Fatalf("minimized source retained pixels or was retired: status=%d", f.Status)
	}
	show.Call(h, 4) // SW_SHOWNOACTIVATE
	u.NewProc("RedrawWindow").Call(h, 0, 0, 0x105)
	waitImage() // same stream, new capture; no catalog refresh required
	show.Call(h, 0)
	time.Sleep(90 * time.Millisecond)
	if f := pull(); f.Status != proto.WindowGone || len(f.JPEG) != 0 {
		t.Fatal("hidden source not retired")
	}
}
