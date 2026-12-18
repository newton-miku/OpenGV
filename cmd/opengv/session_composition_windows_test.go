package main

import (
	"fmt"
	"image/color"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"opengv/internal/winapi"
)

// Sample only the requested points of the synthetic fixture while they are
// unobstructed. This also works on systems where WGC is unavailable. Never
// return, store or log any desktop image or unexpected pixel values.
func checkSyntheticPixels(hwnd uintptr, pid int, check func(func(float64, float64) color.RGBA) bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	getRect, toScreen := user.NewProc("GetClientRect"), user.NewProc("ClientToScreen")
	windowAt, ancestor := user.NewProc("WindowFromPoint"), user.NewProc("GetAncestor")
	getDC, releaseDC := user.NewProc("GetDC"), user.NewProc("ReleaseDC")
	pixel := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetPixel")
	flush := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmFlush")
	visible := false
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		flush.Call()
		var rect [4]int32
		if pid <= 0 || sessionWindowPID(hwnd) != pid {
			return fmt.Errorf("unverified fixture window")
		}
		if ok, _, _ := getRect.Call(hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 || rect[2] < 100 || rect[3] < 100 {
			continue
		}
		dc, _, _ := getDC.Call(0)
		if dc == 0 {
			continue
		}
		valid := true
		match := check(func(x, y float64) color.RGBA {
			pt := [2]int32{int32(float64(rect[2]) * x), int32(float64(rect[3]) * y)}
			if ok, _, _ := toScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt))); ok == 0 {
				valid = false
				return color.RGBA{}
			}
			owner, _, _ := windowAt.Call(uintptr(uint32(pt[0])) | uintptr(uint32(pt[1]))<<32)
			if root, _, _ := ancestor.Call(owner, 2); root != hwnd || sessionWindowPID(hwnd) != pid {
				valid = false
				return color.RGBA{}
			}
			c, _, _ := pixel.Call(dc, uintptr(pt[0]), uintptr(pt[1]))
			if uint32(c) == 0xffffffff {
				valid = false
			}
			return color.RGBA{R: byte(c), G: byte(c >> 8), B: byte(c >> 16), A: 255}
		})
		releaseDC.Call(0, dc)
		visible = visible || valid
		if valid && match {
			return nil
		}
	}
	return fmt.Errorf("DWM did not display expected synthetic frame (points unobstructed=%t)", visible)
}

func checkTwoToneFixture(left, right, bar, edge color.RGBA) bool {
	gray := func(px color.RGBA, lo, hi byte) bool {
		return min(px.R, px.G, px.B) >= lo && max(px.R, px.G, px.B) <= hi
	}
	return gray(left, 35, 80) && gray(right, 175, 226) && gray(bar, 165, 255) && gray(edge, 0, 24)
}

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
	// The DWM may still cloak a newly shown window until the first UI paint.
	var capture *winapi.WindowCapture
	for until := time.Now().Add(time.Second); winapi.WindowCaptureSupported() && time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if capture = winapi.OpenWindowCapture(w); capture != nil {
			break
		}
	}
	if capture == nil {
		// Keep only the verified loopback fixture above other windows while
		// sampling. Do not activate it or move the user's pointer.
		if sessionWindowPID(hwnd) != pid {
			t.Fatal("fixture closed before pixel verification")
		}
		const keepBoundsAndFocus = 0x1 | 0x2 | 0x10
		position := sessionUser32.NewProc("SetWindowPos")
		position.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, keepBoundsAndFocus)
		defer func() {
			if sessionWindowPID(hwnd) == pid {
				position.Call(hwnd, ^uintptr(1), 0, 0, 0, 0, keepBoundsAndFocus)
			}
		}()
		err := checkSyntheticPixels(hwnd, pid, func(sample func(float64, float64) color.RGBA) bool {
			return checkTwoToneFixture(sample(1.0/3, .5), sample(2.0/3, .5), sample(.75, .025), sample(.04, .5))
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Log("composed title, video and border matched on screen (WGC unavailable)")
		return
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
		if checkTwoToneFixture(left, right, bar, edge) {
			t.Logf("composed window %dx%d title=%v video=%v/%v border=%v", width, height, bar, left, right, edge)
			return
		}
	}
	t.Fatalf("missing title or two-tone video after DWM composition: title=%v video=%v/%v border=%v", bar, left, right, edge)
}
