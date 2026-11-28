package winapi

import (
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
	"unsafe"
)

func TestRefreshMissingWindowHasNoGuess(t *testing.T) {
	if hz := WindowRefreshHz(0); hz != 0 {
		t.Fatalf("null HWND reported %d Hz", hz)
	}
	if hz := WindowRefreshHz(^uintptr(0)); hz != 0 {
		t.Fatalf("invalid HWND reported %d Hz", hz)
	}
}

// Optional: a private, never-shown STATIC window tests monitor lookup without
// a desktop screenshot, real remote session, focus change or display configuration write.
func TestWindowRefreshPrivateUnshownWindow(t *testing.T) {
	if os.Getenv("OGV_TEST_WINDOW_REFRESH") != "1" {
		t.Skip("set OGV_TEST_WINDOW_REFRESH=1 to read a private window mode")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	create, destroy := user.NewProc("CreateWindowExW"), user.NewProc("DestroyWindow")
	class, e := windows.UTF16PtrFromString("STATIC")
	if e != nil {
		t.Fatal(e)
	}
	if e = create.Find(); e != nil {
		t.Fatal(e)
	}
	if e = destroy.Find(); e != nil {
		t.Fatal(e)
	}
	const noActivate = 0x08000000
	const popup = 0x80000000
	hwnd, _, winErr := create.Call(noActivate, uintptr(unsafe.Pointer(class)), 0, popup, 32, 32, 48, 48, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	if hwnd == 0 {
		t.Fatalf("create private test window: %v", winErr)
	}
	defer func() {
		if ok, _, err := destroy.Call(hwnd); ok == 0 {
			t.Errorf("destroy private test window: %v", err)
		}
	}()
	hz := WindowRefreshHz(hwnd)
	if hz == 0 {
		t.Skip("no usable mode at private test window; fallback to unknown")
	}
	if hz < 24 || hz > 1000 {
		t.Fatalf("invalid current mode: %d", hz)
	}
	t.Logf("PRIVATE_WINDOW_CURRENT_MODE=%dHz (not presentation FPS)", hz)
}
