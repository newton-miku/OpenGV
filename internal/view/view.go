// Package view 提供 Win32 窗口、消息泵与 Raw Input 鼠标捕获（FPS 模式）。
package view

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -static-libgcc -static-libstdc++ -lstdc++ -luser32 -lgdi32
#include <stdlib.h>
typedef struct { int kind; int a, b, c, d; } OgvEvent;
void* ogv_view_create(const char* title, int w, int h);
int   ogv_view_pump(void* hwnd, OgvEvent* out, int max, int waitMs);
void  ogv_view_title(void* hwnd, const char* utf8);
void* ogv_view_video(void* hwnd);
void  ogv_view_show_page(int page);
int   ogv_view_input_text(char* buf, int n);
void  ogv_view_set_input(const char* utf8);
int   ogv_view_password_text(char* buf, int n);
void  ogv_view_set_password(const char* utf8);
void  ogv_view_set_info(const char* utf8);
void  ogv_view_set_peer(const char* name, const char* mon);
void  ogv_view_set_ball(const char* utf8);
void  ogv_view_set_cc_info(const char* utf8);
void  ogv_view_set_devices(const char* utf8);
void  ogv_view_set_fs(int side, const char* dir, const char* lines);
void  ogv_view_set_settings(int quality, int fps, int privacy, int autoConnect, const char* password);
void  ogv_view_fs_select(int side, int idx);
void  ogv_view_fs_msg(const char* utf8);
int   ogv_view_fs_input(char* buf, int n);
void  ogv_view_set_local(const char* utf8);
void  ogv_view_set_status(const char* l, const char* r);
void  ogv_view_set_state(int quality, int privacy, int capture);
void  ogv_view_set_fullscreen(int on);
void  ogv_view_capture(void* hwnd, int on);
int   ogv_view_captured(void* hwnd);
void  ogv_view_set_aspect(int w, int h);
void  ogv_view_video_rect(int sw, int sh, int* x, int* y, int* w, int* h);
void  ogv_view_size(void* hwnd, int* w, int* h);
void  ogv_view_destroy(void* hwnd);
void* ogv_hostui_create(const char* title, int w, int h);
void  ogv_hostui_set_code(const char* code);
void  ogv_hostui_set_local(const char* name, const char* addr);
void  ogv_hostui_set_status(const char* status, const char* peer, int connected);
int   ogv_hostui_enabled(void);
int   ogv_hostui_pump(void* hwnd, int waitMs);
void  ogv_hostui_destroy(void* hwnd);
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// 事件类型
const (
	EvClose     = 1
	EvFocusLost = 2
	EvMouseMove = 3 // A=x B=y（客户区像素）
	EvButton    = 4 // A=0 左 1 右 2 中 3/4 侧键, B=按下
	EvWheel     = 5 // A=120 的倍数
	EvMouseRaw  = 6 // A=dx B=dy（相对位移）
	EvRawButton = 7 // A=按钮, B=按下（捕获模式下来自 Raw Input）
	EvKey       = 8 // A=vk B=scan C=down D=extended
	EvUI        = 9 // A=控件 id（见 UiConnect 等）

	UiDevFirst   = 3000 // 设备列表项（其后连续递增）
	UiFsLocal    = 3400 // 本地文件行（+行号）
	UiFsRemote   = 3480 // 远程文件行（+行号）
	UiFsUpLocal  = 3600
	UiFsMkdir    = 3604
	UiFsRename   = 3605
	UiFsDel      = 3606
	UiFsUpRemote = 3601
	UiFsUpload   = 3602
	UiFsDownload = 3603

	UiSetQuality  = 3700 // +0..3
	UiSetFps      = 3710 // +0..1
	UiSetPrivacy  = 3720
	UiSetAuto     = 3721
	UiConnect     = 2000 // 首页「连接」按钮
	UiRecentFirst = 2200 // 最近连接卡片 0
	UiRecentCount = 9
)

type Event struct {
	Kind    int
	A, B, C int
	D       int
}

type View struct {
	h unsafe.Pointer
}

func Create(title string, w, h int) (*View, error) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	hw := C.ogv_view_create(ct, C.int(w), C.int(h))
	if hw == nil {
		return nil, fmt.Errorf("view: CreateWindow failed")
	}
	return &View{h: hw}, nil
}

func (v *View) HWND() uintptr { return uintptr(v.h) }

// Video 返回承载视频的子窗口句柄（D3D 交换链绑定到它）。
func (v *View) Video() uintptr { return uintptr(C.ogv_view_video(v.h)) }

// SetInfo 设置顶部工具条中部的设备信息文本。
func (v *View) SetPeer(name, mon string) {
	cn := C.CString(name)
	cm := C.CString(mon)
	C.ogv_view_set_peer(cn, cm)
	C.free(unsafe.Pointer(cn))
	C.free(unsafe.Pointer(cm))
}

func (v *View) SetBall(lines string) {
	cs := C.CString(lines)
	C.ogv_view_set_ball(cs)
	C.free(unsafe.Pointer(cs))
}

// SetCCInfo 填控制中心「连接信息」区：6 行 "label|value"。
func (v *View) SetCCInfo(lines string) {
	cs := C.CString(lines)
	C.ogv_view_set_cc_info(cs)
	C.free(unsafe.Pointer(cs))
}

func (v *View) SetInfo(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_set_info(cs)
}

// SetSettings 同步设置页显示的当前配置（画质档、帧率、隐私屏、自启、口令）。
func (v *View) SetSettings(quality, fps int, privacy, autoConnect bool, password string) {
	cp := C.CString(password)
	defer C.free(unsafe.Pointer(cp))
	var pv, av C.int
	if privacy {
		pv = 1
	}
	if autoConnect {
		av = 1
	}
	C.ogv_view_set_settings(C.int(quality), C.int(fps), pv, av, cp)
}

// SetFiles 设置文件传输页某一栏的目录与条目（side 0=本地 1=远程，每行 D|名字|大小 或 F|名字|大小）。
func (v *View) SetFiles(side int, dir, lines string) {
	cd := C.CString(dir)
	cl := C.CString(lines)
	defer C.free(unsafe.Pointer(cd))
	defer C.free(unsafe.Pointer(cl))
	C.ogv_view_set_fs(C.int(side), cd, cl)
}

// FsInput 读取文件页名称输入框内容。
func (v *View) FsInput() string {
	buf := make([]byte, 512)
	n := C.ogv_view_fs_input((*C.char)(unsafe.Pointer(&buf[0])), 512)
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}

// FsSelect 高亮文件面板中的选中行（-1 清除）。
func (v *View) FsSelect(side, idx int) { C.ogv_view_fs_select(C.int(side), C.int(idx)) }

// FsMsg 在文件传输页显示一行提示（传输结果、错误等）。
func (v *View) FsMsg(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_fs_msg(cs)
}

// SetDevices 设置「我的设备」页的列表，每行 名称|地址|分辨率。
func (v *View) SetDevices(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_set_devices(cs)
}

// SetLocalInfo 设置「我的设备」页顶部的本机信息。
func (v *View) SetLocalInfo(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_set_local(cs)
}

// SetStatus 设置底部状态条左右文字。
func (v *View) SetStatus(l, r string) {
	cl := C.CString(l)
	cr := C.CString(r)
	defer C.free(unsafe.Pointer(cl))
	defer C.free(unsafe.Pointer(cr))
	C.ogv_view_set_status(cl, cr)
}

// SetState 更新工具条高亮：画质档 0-3、隐私屏、FPS 捕获。
func (v *View) SetState(quality, privacy, capture int) {
	C.ogv_view_set_state(C.int(quality), C.int(privacy), C.int(capture))
}

// ShowPage 切换 0=首页 / 1=会话。
func (v *View) ShowPage(page int) { C.ogv_view_show_page(C.int(page)) }

// InputText 读取首页地址输入框内容。
func (v *View) InputText() string {
	buf := make([]byte, 256)
	n := C.ogv_view_input_text((*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	return string(buf[:n])
}

// SetInput 设置首页地址输入框内容。
func (v *View) SetInput(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_set_input(cs)
}

// PasswordText 读取首页访问密码框内容。
func (v *View) PasswordText() string {
	buf := make([]byte, 128)
	n := C.ogv_view_password_text((*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	return string(buf[:n])
}

// SetPassword 设置首页访问密码框内容。
func (v *View) SetPassword(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_set_password(cs)
}

// SetFullscreen 切换无边框全屏。
func (v *View) SetFullscreen(on bool) {
	b := C.int(0)
	if on {
		b = 1
	}
	C.ogv_view_set_fullscreen(b)
}

// Pump 处理消息并取事件；返回 -1 表示窗口已销毁。
func (v *View) Pump(buf []Event, waitMs int) int {
	if len(buf) == 0 {
		return 0
	}
	var evs [64]C.OgvEvent
	n := int(C.ogv_view_pump(v.h, &evs[0], C.int(len(evs)), C.int(waitMs)))
	if n <= 0 {
		return n
	}
	if n > len(buf) {
		n = len(buf)
	}
	for i := 0; i < n; i++ {
		buf[i] = Event{Kind: int(evs[i].kind), A: int(evs[i].a), B: int(evs[i].b), C: int(evs[i].c), D: int(evs[i].d)}
	}
	return n
}

func (v *View) Title(s string) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	C.ogv_view_title(v.h, cs)
}

func (v *View) SetCapture(on bool) {
	flag := C.int(0)
	if on {
		flag = 1
	}
	C.ogv_view_capture(v.h, flag)
}

func (v *View) Captured() bool { return C.ogv_view_captured(v.h) != 0 }

func (v *View) Size() (int, int) {
	var w, h C.int
	C.ogv_view_size(v.h, &w, &h)
	return int(w), int(h)
}

// SetAspect 设置窗口锁定比例（首页 920:680，会话为远端分辨率）并立即调整窗口。
func (v *View) SetAspect(w, h int) {
	C.ogv_view_set_aspect(C.int(w), C.int(h))
}

// VideoRect 返回 sw:sh 画面在视频子窗口内等比居中的矩形，用于输入坐标归一化。
func (v *View) VideoRect(sw, sh int) (int, int, int, int) {
	var x, y, w, h C.int
	C.ogv_view_video_rect(C.int(sw), C.int(sh), &x, &y, &w, &h)
	return int(x), int(y), int(w), int(h)
}

func (v *View) Destroy() {
	if v.h != nil {
		C.ogv_view_destroy(v.h)
		v.h = nil
	}
}
