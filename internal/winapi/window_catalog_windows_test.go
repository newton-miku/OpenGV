package winapi

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// This fixture is placed far outside the virtual desktop and never activated;
// the test reads window metadata only and does not capture or alter the display.
func TestShareableWindowsFindsVisibleTopLevelWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	user := windows.NewLazySystemDLL("user32.dll")
	create := user.NewProc("CreateWindowExW")
	destroy := user.NewProc("DestroyWindow")
	if err := create.Find(); err != nil {
		t.Fatal(err)
	}
	if err := destroy.Find(); err != nil {
		t.Fatal(err)
	}

	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	visibleTitle := fmt.Sprintf("OpenGV catalogue fixture %d %d", os.Getpid(), time.Now().UnixNano())
	visibleText, err := windows.UTF16PtrFromString(visibleTitle)
	if err != nil {
		t.Fatal(err)
	}
	const (
		wsPopup        = uintptr(0x80000000)
		wsVisible      = uintptr(0x10000000)
		wsExNoActivate = uintptr(0x08000000)
	)
	const offscreen = uintptr(0xFFFF8300) // signed 32-bit -32000
	visible, _, callErr := create.Call(wsExNoActivate, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(visibleText)), wsPopup|wsVisible, offscreen, offscreen, 420, 260, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(visibleText)
	if visible == 0 {
		t.Fatalf("create off-screen metadata fixture: %v", callErr)
	}
	defer func() {
		if ok, _, err := destroy.Call(visible); ok == 0 {
			t.Errorf("destroy visible fixture: %v", err)
		}
	}()

	hiddenTitle, err := windows.UTF16PtrFromString(visibleTitle + " hidden")
	if err != nil {
		t.Fatal(err)
	}
	hidden, _, hiddenErr := create.Call(wsExNoActivate, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(hiddenTitle)), wsPopup, 0, 0, 420, 260, 0, 0, 0, 0)
	runtime.KeepAlive(hiddenTitle)
	if hidden == 0 {
		t.Fatalf("create hidden metadata fixture: %v", hiddenErr)
	}
	defer func() {
		if ok, _, err := destroy.Call(hidden); ok == 0 {
			t.Errorf("destroy hidden fixture: %v", err)
		}
	}()

	var found bool
	for _, w := range ShareableWindows() {
		if w.Title == visibleTitle {
			found = true
			if w.WindowID != visible || w.ProcessID != uint32(os.Getpid()) {
				t.Fatalf("wrong window identity: %+v", w)
			}
			if w.Bounds.Width() != 420 || w.Bounds.Height() != 260 {
				t.Fatalf("wrong physical bounds: %+v", w.Bounds)
			}
		}
		if w.Title == visibleTitle+" hidden" {
			t.Fatalf("hidden window leaked into shareable list: %+v", w)
		}
	}
	if !found {
		t.Fatal("visible titled top-level window was not enumerated")
	}
}

func TestShareableWindowsSnapshotIsBounded(t *testing.T) {
	if windows := ShareableWindows(); len(windows) > 256 {
		t.Fatalf("window list exceeded safety cap: %d", len(windows))
	}
}

// Opt-in: only the test's own small white STATIC window, covered by a second
// black one. No desktop capture, input, network connection or file output.
func TestWindowCaptureOwnSurface(t *testing.T) {
	if os.Getenv("OGV_TEST_APP_WINDOW") != "1" {
		t.Skip("requires interactive Windows with WGC")
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread) // DestroyWindow must run on this same thread.
	if !WindowCaptureSupported() {
		t.Fatal("Windows Graphics Capture unavailable")
	}
	u := windows.NewLazySystemDLL("user32.dll")
	dpi := u.NewProc("SetThreadDpiAwarenessContext")
	old, _, _ := dpi.Call(^uintptr(3))
	defer dpi.Call(old)
	class, _ := windows.UTF16PtrFromString("STATIC")
	makeWindow := func(style uintptr) uintptr {
		label, _ := windows.UTF16PtrFromString("OpenGV window capture test")
		handle, _, err := u.NewProc("CreateWindowExW").Call(0x08000000, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(label)), 0x90000000|style, 8, 8, 240, 140, 0, 0, 0, 0)
		runtime.KeepAlive(class)
		runtime.KeepAlive(label)
		if handle == 0 {
			t.Fatal(err)
		}
		u.NewProc("UpdateWindow").Call(handle)
		t.Cleanup(func() {
			if ok, _, err := u.NewProc("DestroyWindow").Call(handle); ok == 0 {
				t.Errorf("destroy fixture: %v", err)
			}
		})
		return handle
	}
	white := makeWindow(6) // SS_WHITERECT
	var pid uint32
	tid, err := windows.GetWindowThreadProcessId(windows.HWND(white), &pid)
	if err != nil || tid == 0 || pid != uint32(os.Getpid()) {
		t.Fatal("missing own test window", err)
	}
	target := ShareableWindow{WindowID: white, ProcessID: pid, ThreadID: tid}
	invalid := target
	invalid.ThreadID++
	if ok, _ := invalid.State(); ok {
		t.Fatal("accepted a stale identity")
	}
	capture, openErr := TryWindowCapture(target)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer capture.Close()
	makeWindow(4) // SS_BLACKRECT
	waitFor := func(w, h int) {
		until := time.Now().Add(3 * time.Second)
		for time.Now().Before(until) {
			pic, size, ok := capture.Next(192)
			if !ok {
				t.Fatal("WGC read failed")
			}
			if pic != nil {
				t.Logf("fixture %v frame %v", size, pic.Rect)
			}
			if pic != nil && size.X == w && size.Y == h {
				if pic.Rect.Dx() != 192 || pic.RGBAAt(96, 40).R < 235 {
					t.Fatal("unexpected size or occluding window leaked")
				}
				return
			}
			time.Sleep(16 * time.Millisecond)
		}
		_, ss, _ := capture.Next(192)
		t.Fatalf("no %dx%d window frame (last size = %v)", w, h, ss)
	}
	waitFor(240, 140)
	u.NewProc("SetWindowPos").Call(white, 0, 8, 8, 200, 110, 0x14)
	u.NewProc("RedrawWindow").Call(white, 0, 0, 0x105)
	waitFor(200, 110)
	u.NewProc("ShowWindow").Call(white, 0)
	if ok, _ := target.State(); ok {
		t.Fatal("hidden window retained")
	}
}
