// Package winapi 封装输入注入、剪贴板、显示模式、触控等 Windows 原生操作。
package winapi

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -lstdc++ -lwinpthread -luser32 -lgdi32 -lole32
#include <stdlib.h>
#include <stdint.h>
#include "window_catalog.h"
void ogv_win_init(void);
void ogv_set_rect(int l, int t, int r, int b);
void ogv_mouse_abs(int nx, int ny);
void ogv_mouse_rel(int dx, int dy);
void ogv_mouse_btn(int idx, int down);
void ogv_mouse_wheel(int delta);
void ogv_key(int vk, int scan, int down, int ext);
int  ogv_input_rejected(void);
void ogv_key_unicode(const uint16_t* units, int n);
int  ogv_touch_init(void);
int  ogv_touch(int nx, int ny, int flags, int id);
int  ogv_clip_get(char** out);
int  ogv_clip_get_local(char** out);
unsigned int ogv_clip_set(uintptr_t owner, const char* utf8);
unsigned int ogv_clip_seq(void);
int  ogv_clip_get_image(unsigned char** out, int* ow, int* oh);
int  ogv_clip_get_local_image(unsigned char** out, int* ow, int* oh);
unsigned int ogv_clip_set_image(const unsigned char* bgra, int w, int h);
int  ogv_display_mode(const wchar_t* dev, unsigned int w, unsigned int h, unsigned int hz);
int  ogv_display_current(const wchar_t* dev, unsigned int* w, unsigned int* h, unsigned int* hz);
unsigned int ogv_window_refresh_hz(uintptr_t window);
void ogv_display_resync(const wchar_t* dev);
void ogv_monitor_power(int on);
void ogv_clip_cursor(int on, int l, int t, int r, int b);
int  ogv_set_dpi_aware(void);
int  ogv_dpi_of_window(uintptr_t hwnd);
int  ogv_send_sas(void);
*/
import "C"

import (
	"errors"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// SetDpiAware 尽早声明 DPI 感知；返回 0 表示成功。
func SetDpiAware() int { return int(C.ogv_set_dpi_aware()) }

// DpiOf 返回窗口所在显示器的 DPI（96 = 100%）。
func DpiOf(hwnd uintptr) int { return int(C.ogv_dpi_of_window(C.uintptr_t(hwnd))) }

// SendSAS asks Windows for the secure attention sequence (Ctrl+Alt+Del). It
// reports false unless this process holds SeTcbPrivilege, so a caller running
// as the signed-in user must surface the failure instead of pretending.
func SendSAS() bool { return C.ogv_send_sas() != 0 }

// WindowBounds is the top-level window rectangle in physical virtual-desktop
// coordinates. It is local metadata; do not send a raw HWND to a peer.
type WindowBounds struct {
	Left, Top, Right, Bottom int32
}

// Width and Height return the outer-window dimensions in physical pixels.
func (r WindowBounds) Width() int32  { return r.Right - r.Left }
func (r WindowBounds) Height() int32 { return r.Bottom - r.Top }

// ShareableWindow is a best-effort snapshot of a visible top-level window.
// WindowID is an HWND valid only on this host and only while that window lives.
// ZOrder is top-to-bottom among the returned windows. Enumeration does not
// capture pixels, activate a window, or confer sharing permission.
type ShareableWindow struct {
	WindowID  uintptr
	ProcessID uint32
	ThreadID  uint32
	Title     string
	Bounds    WindowBounds
	Minimized bool
	ZOrder    int
}

// ShareableWindows lists titled, visible, non-shell top-level windows. The
// result is capped to bound work when a desktop contains many helper windows.
func ShareableWindows() []ShareableWindow {
	const maxWindows = 256
	var buf [maxWindows]C.OgvWindow
	n := int(C.ogv_enum_shareable_windows(&buf[0], C.int(len(buf))))
	if n < 0 {
		n = 0
	}
	if n > len(buf) {
		n = len(buf)
	}
	out := make([]ShareableWindow, 0, n)
	for i := 0; i < n; i++ {
		row := &buf[i]
		if row.hwnd == 0 {
			continue
		}
		title := syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&row.title[0])), len(row.title)))
		out = append(out, ShareableWindow{
			WindowID:  uintptr(row.hwnd),
			ProcessID: uint32(row.pid),
			ThreadID:  uint32(row.tid),
			Title:     title,
			Bounds: WindowBounds{
				Left: int32(row.left), Top: int32(row.top),
				Right: int32(row.right), Bottom: int32(row.bottom),
			},
			Minimized: uint32(row.flags)&1 != 0,
			ZOrder:    i,
		})
	}
	return out
}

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

// InputRejected 返回进程内 SendInput 未完整写入的累计批次数（32 位回绕）。
// 该计数不能说明失败原因，也不能确认目标应用是否处理了输入。
func InputRejected() int { return int(C.ogv_input_rejected()) }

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

// ClipReadText distinguishes a temporary Win32 failure from a valid
// clipboard without transferable text.
func ClipReadText() (string, error) {
	var p *C.char
	n := C.ogv_clip_get(&p)
	return clipTextResult(p, n)
}

// ClipReadLocalText is for outbound sync only. Any OpenGV session's
// remote write is an empty sample, not a busy clipboard or a local copy.
func ClipReadLocalText() (string, error) {
	// The host must still consume an oversized sample as empty, not retry it.
	text, _, err := ClipReadLocalTextStatus()
	return text, err
}

// ClipReadLocalTextStatus also tells the viewer when unmarked local text
// exceeded the native limit. No text is returned in that case.
func ClipReadLocalTextStatus() (text string, overLimit bool, err error) {
	var p *C.char
	n := C.ogv_clip_get_local(&p)
	if n == -2 {
		return "", true, nil
	}
	text, err = clipTextResult(p, n)
	return text, false, err
}

func clipTextResult(p *C.char, n C.int) (string, error) {
	if n < 0 {
		return "", errors.New("剪贴板暂不可用")
	}
	if p == nil {
		return "", nil
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoStringN(p, n), nil
}

func ClipText() string {
	s, _ := ClipReadText()
	return s
}

// ClipWriteText returns only the sequence captured while we still own the
// open clipboard. A failure must never acknowledge an unrelated local copy.
func ClipWriteText(owner uintptr, s string) (uint32, error) {
	if len(s) == 0 || len(s) > 1<<20 || strings.IndexByte(s, 0) >= 0 {
		return 0, errors.New("剪贴板文本格式无效")
	}
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	seq := uint32(C.ogv_clip_set(C.uintptr_t(owner), cs))
	if seq == 0 {
		return 0, errors.New("未能写入剪贴板或获取写入序号")
	}
	return seq, nil
}

func ClipSetText(s string) uint32 {
	seq, _ := ClipWriteText(0, s)
	return seq
}

func ClipSeq() uint32 { return uint32(C.ogv_clip_seq()) }

// ClipGetImage 读取剪贴板位图，返回自顶向下 BGRA 像素。
func ClipGetImage() (pix []byte, w, h int, ok bool) {
	pix, w, h, err := ClipReadImage()
	return pix, w, h, err == nil && len(pix) != 0
}

// ClipReadImage distinguishes a busy clipboard (retry this sequence)
// from a stable but unsupported bitmap (no pixels, no retry).
func ClipReadImage() (pix []byte, w, h int, err error) {
	return readImage(false)
}

// ClipReadLocalImage, like ClipReadLocalText, never forwards another
// session's remote write. Inspect the marker while the clipboard is open.
func ClipReadLocalImage() (pix []byte, w, h int, err error) {
	return readImage(true)
}

func readImage(localOnly bool) (pix []byte, w, h int, err error) {
	var p *C.uchar
	var cw, ch C.int
	var result C.int
	if localOnly {
		result = C.ogv_clip_get_local_image(&p, &cw, &ch)
	} else {
		result = C.ogv_clip_get_image(&p, &cw, &ch)
	}
	if result < 0 {
		return nil, 0, 0, errors.New("剪贴板暂不可用")
	}
	if p == nil {
		return nil, 0, 0, nil
	}
	defer C.free(unsafe.Pointer(p))
	n := int(cw) * int(ch) * 4
	if n <= 0 || n > 512<<20 {
		return nil, 0, 0, nil
	}
	return C.GoBytes(unsafe.Pointer(p), C.int(n)), int(cw), int(ch), nil
}

// ClipSetImage 写入 BGRA 位图，返回关闭剪贴板前取得的写入序号，失败返回 0。
func ClipSetImage(pix []byte, w, h int) uint32 {
	if w <= 0 || h <= 0 || w > 40_000_000/h || len(pix) < w*h*4 {
		return 0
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
