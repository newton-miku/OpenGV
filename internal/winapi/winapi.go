// Package winapi 封装输入注入、剪贴板、显示模式、触控等 Windows 原生操作。
package winapi

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -lstdc++ -lwinpthread -luser32 -lgdi32 -lole32
#include <stdlib.h>
#include <stdint.h>
void ogv_win_init(void);
void ogv_set_rect(int l, int t, int r, int b);
void ogv_mouse_abs(int nx, int ny);
void ogv_mouse_rel(int dx, int dy);
void ogv_mouse_btn(int idx, int down);
void ogv_mouse_wheel(int delta);
void ogv_key(int vk, int scan, int down, int ext);
void ogv_key_unicode(const uint16_t* units, int n);
int  ogv_touch_init(void);
int  ogv_touch(int nx, int ny, int flags, int id);
int  ogv_clip_get(char** out);
unsigned int ogv_clip_set(const char* utf8);
unsigned int ogv_clip_seq(void);
int  ogv_clip_get_image(unsigned char** out, int* ow, int* oh);
unsigned int ogv_clip_set_image(const unsigned char* bgra, int w, int h);
int  ogv_display_mode(const wchar_t* dev, unsigned int w, unsigned int h, unsigned int hz);
int  ogv_display_current(const wchar_t* dev, unsigned int* w, unsigned int* h, unsigned int* hz);
unsigned int ogv_window_refresh_hz(uintptr_t window);
void ogv_display_resync(const wchar_t* dev);
void ogv_monitor_power(int on);
void ogv_clip_cursor(int on, int l, int t, int r, int b);
int  ogv_set_dpi_aware(void);
int  ogv_dpi_of_window(uintptr_t hwnd);
void* ogv_global_lock(uintptr_t handle);
int  ogv_send_sas(void);
void ogv_center_cursor(uintptr_t hwnd);
*/
import "C"

import (
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// SetDpiAware 尽早声明 DPI 感知；返回 0 表示成功。
func SetDpiAware() int { return int(C.ogv_set_dpi_aware()) }

// DpiOf 返回窗口所在显示器的 DPI（96 = 100%）。
func DpiOf(hwnd uintptr) int { return int(C.ogv_dpi_of_window(C.uintptr_t(hwnd))) }

// GlobalLockPtr locks a global memory handle and returns its address. Win32
// hands the address back as an integer, so the conversion happens in C.
func GlobalLockPtr(handle uintptr) unsafe.Pointer { return C.ogv_global_lock(C.uintptr_t(handle)) }

// SendSAS asks Windows for the secure attention sequence (Ctrl+Alt+Del). It
// reports false unless this process holds SeTcbPrivilege, so a caller running
// as the signed-in user must surface the failure instead of pretending.
func SendSAS() bool { return C.ogv_send_sas() != 0 }

// CenterCursor moves the local pointer to the centre of a window's client
// area, so relative mouse mode can keep turning without hitting an edge.
func CenterCursor(hwnd uintptr) { C.ogv_center_cursor(C.uintptr_t(hwnd)) }

func Init() { C.ogv_win_init() }

// SetRect 指定被推流的显示器在虚拟桌面中的矩形，绝对坐标会映射到这里。
func SetRect(l, t, r, b int) { C.ogv_set_rect(C.int(l), C.int(t), C.int(r), C.int(b)) }

func MouseAbs(nx, ny int) { C.ogv_mouse_abs(C.int(nx), C.int(ny)) }
func MouseRel(dx, dy int) { C.ogv_mouse_rel(C.int(dx), C.int(dy)) }
func MouseButton(idx int, down bool) {
	d := 0
	if down {
		d = 1
	}
	C.ogv_mouse_btn(C.int(idx), C.int(d))
}
func MouseWheel(delta int) { C.ogv_mouse_wheel(C.int(delta)) }
func Key(vk, scan int, down, ext bool) {
	d, e := 0, 0
	if down {
		d = 1
	}
	if ext {
		e = 1
	}
	C.ogv_key(C.int(vk), C.int(scan), C.int(d), C.int(e))
}

// KeyText 把整段文本作为 Unicode 输入注入。每个 UTF-16 码元单独一对按键，
// 因此中文原样到达，emoji 的 surrogate pair 也保持相邻。调用方必须保证 text
// 是合法 UTF-8（proto.ValidTextInput 已做过同样的检查）。
func KeyText(text string) {
	units := utf16.Encode([]rune(text))
	if len(units) == 0 {
		return
	}
	C.ogv_key_unicode((*C.uint16_t)(unsafe.Pointer(&units[0])), C.int(len(units)))
}

func TouchInit() bool { return C.ogv_touch_init() != 0 }
func Touch(nx, ny, flags, id int) bool {
	return C.ogv_touch(C.int(nx), C.int(ny), C.int(flags), C.int(id)) != 0
}

func ClipText() string {
	var p *C.char
	n := C.ogv_clip_get(&p)
	if p == nil {
		return ""
	}
	s := C.GoStringN(p, n)
	C.free(unsafe.Pointer(p))
	return s
}

func ClipSetText(s string) uint32 {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	return uint32(C.ogv_clip_set(cs))
}

func ClipSeq() uint32 { return uint32(C.ogv_clip_seq()) }

// ClipGetImage 读取剪贴板位图，返回自顶向下 BGRA 像素。
func ClipGetImage() (pix []byte, w, h int, ok bool) {
	var p *C.uchar
	var cw, ch C.int
	if C.ogv_clip_get_image(&p, &cw, &ch) == 0 || p == nil {
		return nil, 0, 0, false
	}
	defer C.free(unsafe.Pointer(p))
	n := int(cw) * int(ch) * 4
	if n <= 0 || n > 512<<20 {
		return nil, 0, 0, false
	}
	return C.GoBytes(unsafe.Pointer(p), C.int(n)), int(cw), int(ch), true
}

// ClipSetImage 把 BGRA 像素写入剪贴板位图。
func ClipSetImage(pix []byte, w, h int) uint32 {
	if w <= 0 || h <= 0 || len(pix) < w*h*4 {
		return ClipSeq()
	}
	return uint32(C.ogv_clip_set_image((*C.uchar)(unsafe.Pointer(&pix[0])), C.int(w), C.int(h)))
}

func wstr(s string) *C.wchar_t {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return (*C.wchar_t)(unsafe.Pointer(p))
}

func DisplayMode(dev string, w, h, hz int) int {
	return int(C.ogv_display_mode(wstr(dev), C.uint(w), C.uint(h), C.uint(hz)))
}

func DisplayCurrent(dev string) (w, h, hz int, ok bool) {
	var cw, ch, chz C.uint
	if C.ogv_display_current(wstr(dev), &cw, &ch, &chz) == 0 {
		return 0, 0, 0, false
	}
	return int(cw), int(ch), int(chz), true
}

// WindowRefreshHz reads the current mode at the viewer window, not its GPU model
// or compositor frame count. Zero means unavailable, including foreign, minimized or off-screen windows.
func WindowRefreshHz(hwnd uintptr) uint32 {
	if hwnd == 0 {
		return 0
	}
	return uint32(C.ogv_window_refresh_hz(C.uintptr_t(hwnd)))
}

func DisplayResync(dev string) { C.ogv_display_resync(wstr(dev)) }
func MonitorPower(on bool) {
	v := 0
	if on {
		v = 1
	}
	C.ogv_monitor_power(C.int(v))
}
func ClipCursor(on bool, l, t, r, b int) {
	o := 0
	if on {
		o = 1
	}
	C.ogv_clip_cursor(C.int(o), C.int(l), C.int(t), C.int(r), C.int(b))
}
