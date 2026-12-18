package main

import (
	"image/color"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"opengv/internal/winapi"
)

// Read only the authenticated loopback child's synthetic two-tone frame.
// DXGI Present alone cannot tell us whether an opaque UI layer covers it.
func verifyComposedFixture(t *testing.T, pid int, hwnd uintptr) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var owner uint32
	tid, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &owner)
	if err != nil || tid == 0 || pid <= 0 || owner != uint32(pid) {
		t.Fatal("unverified loopback window")
	}
	w := winapi.ShareableWindow{WindowID: hwnd, ProcessID: owner, ThreadID: tid}
	if !winapi.WindowCaptureSupported() {
		t.Fatal("test requires Windows Graphics Capture")
	}
	// The DWM may still cloak a newly shown window until the first UI paint.
	var capture *winapi.WindowCapture
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if capture = winapi.OpenWindowCapture(w); capture != nil {
			break
		}
	}
	if capture == nil {
		visible, hidden := w.State()
		t.Fatalf("cannot open synthetic window with WGC (available=%t, minimized=%t)", visible, hidden)
	}
	defer capture.Close()
	var left, right, bar, edge color.RGBA
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(16 * time.Millisecond) {
		pic, _, ok := capture.Next(960)
		if !ok {
			t.Fatal("synthetic window capture terminated")
		}
		if pic == nil {
			continue
		}
		width, height := pic.Rect.Dx(), pic.Rect.Dy()
		left, right = pic.RGBAAt(width/3, height/2), pic.RGBAAt(2*width/3, height/2)
		edge = pic.RGBAAt(width/25, height/2)
		// The title background must be visible on top of the letterbox.
		// Sample a row near the top but below the border, away from the HUD.
		bar = pic.RGBAAt(width*3/4, height/40)
		gray := func(px color.RGBA, lo, hi byte) bool {
			return min(px.R, px.G, px.B) >= lo && max(px.R, px.G, px.B) <= hi
		}
		if gray(left, 35, 80) && gray(right, 175, 226) && gray(bar, 165, 255) && gray(edge, 0, 24) {
			t.Logf("composed window %dx%d title=%v video=%v/%v border=%v", width, height, bar, left, right, edge)
			return
		}
	}
	t.Fatalf("missing title or two-tone video after DWM composition: title=%v video=%v/%v border=%v", bar, left, right, edge)
}
