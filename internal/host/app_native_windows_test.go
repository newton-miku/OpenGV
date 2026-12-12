package host

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"runtime"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// Only create and resize a test-owned, non-activating window. Match the
// captured frame (not a guessed non-client border) at both sizes.
func TestAppWindowNativeResizeAndIcon(t *testing.T) {
	if os.Getenv("OGV_TEST_APP_WINDOW") != "1" {
		t.Skip("requires interactive Windows with WGC")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u := windows.NewLazySystemDLL("user32.dll")
	dpi := u.NewProc("SetThreadDpiAwarenessContext")
	old, _, _ := dpi.Call(^uintptr(3))
	defer dpi.Call(old)
	class, _ := windows.UTF16PtrFromString("STATIC")
	const title = "OpenGV · 测试文档.txt"
	text, _ := windows.UTF16PtrFromString(title)
	hwnd, _, err := u.NewProc("CreateWindowExW").Call(0x08000000, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)), 0x10cf0000, 50, 50, 310, 186, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(text)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer u.NewProc("DestroyWindow").Call(hwnd)
	icon, _, _ := u.NewProc("LoadIconW").Call(0, 32512)
	u.NewProc("SendMessageW").Call(hwnd, 0x80, 1, icon)
	u.NewProc("UpdateWindow").Call(hwnd)
	target := winapi.ShareableWindow{WindowID: hwnd, ProcessID: windows.GetCurrentProcessId(), ThreadID: windows.GetCurrentThreadId()}
	d, ok := target.Details(true)
	if !ok || !d.Resizable || d.Title != title || d.DPI < 48 || len(d.Icon) != 32*32*4 {
		t.Fatalf("wrong metadata: ok=%v resize=%v title=%q dpi=%d icon=%d", ok, d.Resizable, d.Title, d.DPI, len(d.Icon))
	}
	if v, ok := target.Details(false); !ok || len(v.Icon) != 0 {
		t.Fatal("unrequested icon")
	}
	// Seed only the test-owned target, never the real desktop catalog.
	s, _ := newShutdownSession(false)
	s.apps = newAppWindowHub()
	s.apps.allowed = true
	s.apps.catalog = map[uint64]winapi.ShareableWindow{7: target}
	key := proto.WindowStream{ID: 7, Stream: 1}
	defer func() {
		if c := s.apps.open[key.ID]; c != nil {
			s.retireApp(c)
		}
	}()
	waitSize := func(prev image.Point, width, height uint16) image.Point {
		t.Helper()
		q := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowPullNative, Width: width, Height: height}
		end := time.Now().Add(3 * time.Second)
		for time.Now().Before(end) {
			time.Sleep(45 * time.Millisecond)
			req, err := proto.ParseAppWindowRequest(q.Marshal())
			if err != nil {
				t.Fatal(err)
			}
			frame, err := proto.ParseAppWindowFrame(s.pullAppRequest(req, time.Now()).Marshal())
			if err != nil || frame.Status == proto.WindowGone || frame.Status == proto.WindowUnavailable {
				t.Fatalf("capture failed, status=%v err=%v", frame.Status, err)
			}
			if q.Width != 0 {
				u.NewProc("RedrawWindow").Call(hwnd, 0, 0, 0x105)
				q.Width, q.Height = 0, 0
			}
			if frame.Status != proto.WindowImage {
				continue
			}
			cfg, e := jpeg.DecodeConfig(bytes.NewReader(frame.JPEG))
			if e != nil {
				t.Fatal(e)
			}
			size := image.Pt(cfg.Width, cfg.Height)
			if size == prev {
				continue
			}
			n := frame.Native
			if n == nil || n.Width != size.X || n.Height != size.Y || n.DPI != d.DPI || n.Title != title || !n.Resizable || (prev.X == 0) != (len(n.Icon) != 0) {
				t.Fatal("missing or repeated native metadata")
			}
			return size
		}
		t.Fatalf("capture remained at %v", prev)
		return image.Point{}
	}
	before := waitSize(image.Point{}, 0, 0)
	stale := target
	stale.ThreadID++
	if stale.ResizeVisible(before, 400, 240) || target.ResizeVisible(before.Add(image.Pt(1, 1)), 400, 240) || target.ResizeVisible(before, 1, 1) {
		t.Fatal("unsafe resize accepted")
	}
	if f := s.pullAppRequest(proto.AppWindowRequest{WindowStream: proto.WindowStream{ID: 7, Stream: 2}, Op: proto.WindowPullNative, Width: 400, Height: 240}, time.Now()); f.Status != proto.WindowGone {
		t.Fatal("retired generation resized current app")
	}
	after := waitSize(before, 420, 260)
	if want := image.Pt((420*d.DPI+48)/96, (260*d.DPI+48)/96); after != want {
		t.Fatalf("reflow got %v want %v", after, want)
	}
	t.Logf("%d DPI, %v -> %v, icon %d bytes", d.DPI, before, after, len(d.Icon))
	u.NewProc("ShowWindow").Call(hwnd, 0)
	if _, ok := target.Details(true); ok || target.ResizeVisible(after, 400, 240) {
		t.Fatal("hidden window reachable")
	}
}

// Only this opt-in fixture creates a focused edit control. Neither the global
// cursor nor SendInput is used: the final sink posts UTF-16 directly to this
// process's temporary child. The host's target/focus checks are the real ones.
func TestAppWindowNativeCaretAndText(t *testing.T) {
	if os.Getenv("OGV_TEST_APP_WINDOW_FOCUS") != "1" {
		t.Skip("requires a foreground test window")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u := windows.NewLazySystemDLL("user32.dll")
	dpi := u.NewProc("SetThreadDpiAwarenessContext")
	old, _, _ := dpi.Call(^uintptr(3))
	defer dpi.Call(old)
	create := func(class string, parent, style, x, y, w, h uintptr) uintptr {
		name, _ := windows.UTF16PtrFromString(class)
		hwnd, _, err := u.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), 0, style, x, y, w, h, parent, 0, 0, 0)
		runtime.KeepAlive(name)
		if hwnd == 0 {
			t.Fatal(err)
		}
		return hwnd
	}
	wnd := create("STATIC", 0, 0x10cf0000, 100, 90, 480, 210)
	defer u.NewProc("DestroyWindow").Call(wnd)
	edit := create("EDIT", wnd, 0x50000004, 24, 31, 420, 144)
	u.NewProc("ShowWindow").Call(wnd, 5)
	u.NewProc("UpdateWindow").Call(wnd)
	fg, _, _ := u.NewProc("SetForegroundWindow").Call(wnd)
	u.NewProc("SetFocus").Call(edit)
	if foreground, _, _ := u.NewProc("GetForegroundWindow").Call(); foreground != wnd {
		visible, _, _ := u.NewProc("IsWindowVisible").Call(wnd)
		enabled, _, _ := u.NewProc("IsWindowEnabled").Call(wnd)
		focused, _, _ := u.NewProc("GetFocus").Call()
		t.Fatalf("Windows did not foreground the test application; no input attempted (visible=%d enabled=%d accepted=%d focus=%t)", visible, enabled, fg, focused == edit)
	}
	target := winapi.ShareableWindow{WindowID: wnd, ProcessID: windows.GetCurrentProcessId(), ThreadID: windows.GetCurrentThreadId()}
	key := proto.WindowStream{ID: 1, Stream: 4}
	c := &appCapture{WindowStream: key, target: target, size: image.Pt(480, 210)}
	s, _ := newShutdownSession(false)
	s.apps = newAppWindowHub()
	s.apps.allowed = true
	s.apps.open[c.ID] = c
	if s.windowHints(c) != (proto.WindowHints{}) {
		t.Fatal("unowned caret exposed")
	}
	s.inputOwner = key
	before := s.windowHints(c)
	if before.CaretX < 24 || before.CaretY < 31 || before.CaretH == 0 {
		t.Fatalf("missing editor caret: %+v", before)
	}
	send := u.NewProc("SendMessageW")
	commits := 0
	s.inputOps.text = func(text string) {
		commits++
		for _, unit := range utf16.Encode([]rune(text)) {
			send.Call(edit, 0x102, uintptr(unit), 1)
		}
	}
	q := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowText, Text: "OpenGV 中文🙂"}
	s.appInput(c, q, target.PrepareInput)
	var buf [80]uint16
	u.NewProc("GetWindowTextW").Call(edit, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	after := s.windowHints(c)
	if commits != 1 || windows.UTF16ToString(buf[:]) != q.Text || after.CaretX <= before.CaretX {
		t.Fatalf("expected one commit and caret advance: %d, %+v -> %+v", commits, before, after)
	}
	t.Logf("own EDIT: caret (%d,%d) -> (%d,%d), height %d", before.CaretX, before.CaretY, after.CaretX, after.CaretY, after.CaretH)
	c.size.X++
	s.appInput(c, q, target.PrepareInput)
	if !c.blocked || commits != 1 || s.inputOwner == key || s.windowHints(c) != (proto.WindowHints{}) {
		t.Fatal("stale dimensions allowed text")
	}
	c.size.X--
	c.blocked = false
	s.inputOwner = key
	u.NewProc("ShowWindow").Call(wnd, 0)
	s.appInput(c, q, target.PrepareInput)
	if commits != 1 || !c.blocked {
		t.Fatal("hidden window accepted text")
	}
}
