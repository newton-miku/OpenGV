package view

/*
#include <stdlib.h>
typedef struct { int kind; int a, b, c, d; } OgvEvent;
void* ogv_hostui_create(const char* title, int w, int h);
void  ogv_hostui_set_code(const char* code);
void  ogv_hostui_set_local(const char* name, const char* addr);
void  ogv_hostui_set_status(const char* status, const char* peer, int connected);
void  ogv_hostui_set_request(const char* name);
void  ogv_hostui_clear_request(void);
int   ogv_hostui_take_remember(void);
void  ogv_hostui_show(int visible);
int   ogv_hostui_enabled(void);
int   ogv_hostui_pump(void* hwnd, int waitMs);
void  ogv_hostui_destroy(void* hwnd);
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// 被控端窗口事件
const (
	HostEvNone   = 0
	HostEvToggle = 1 // 允许远程控制开关切换
	HostEvQuit   = 2 // 用户要求退出
	HostEvAllow  = 3 // 用户允许本次远程控制请求
	HostEvDeny   = 4 // 用户拒绝本次远程控制请求
	HostEvClosed = -1
)

// HostUI 是被控端（服务端）窗口：显示连接码、本机信息与会话状态。
type HostUI struct{ h unsafe.Pointer }

func CreateHostUI(title string, w, h int) (*HostUI, error) {
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	p := C.ogv_hostui_create(ct, C.int(w), C.int(h))
	if p == nil {
		return nil, fmt.Errorf("CreateWindowExW failed for host UI")
	}
	return &HostUI{h: p}, nil
}

func (u *HostUI) SetCode(code string) {
	if u == nil || u.h == nil {
		return
	}
	c := C.CString(code)
	defer C.free(unsafe.Pointer(c))
	C.ogv_hostui_set_code(c)
}

func (u *HostUI) SetLocal(name, addr string) {
	if u == nil || u.h == nil {
		return
	}
	n := C.CString(name)
	a := C.CString(addr)
	defer C.free(unsafe.Pointer(n))
	defer C.free(unsafe.Pointer(a))
	C.ogv_hostui_set_local(n, a)
}

func (u *HostUI) SetStatus(status, peer string, connected bool) {
	if u == nil || u.h == nil {
		return
	}
	s := C.CString(status)
	p := C.CString(peer)
	defer C.free(unsafe.Pointer(s))
	defer C.free(unsafe.Pointer(p))
	cv := C.int(0)
	if connected {
		cv = 1
	}
	C.ogv_hostui_set_status(s, p, cv)
}

// Pump 处理消息，返回 HostEvNone / HostEvToggle / HostEvQuit / HostEvClosed。
func (u *HostUI) Pump(waitMs int) int {
	if u == nil || u.h == nil {
		return HostEvClosed
	}
	return int(C.ogv_hostui_pump(u.h, C.int(waitMs)))
}

// SetRequest 在窗口上显示「远程控制请求」卡片（设备名）。
func (u *HostUI) SetRequest(name string) {
	if u == nil || u.h == nil {
		return
	}
	c := C.CString(name)
	defer C.free(unsafe.Pointer(c))
	C.ogv_hostui_set_request(c)
}

// ClearRequest 收起请求卡片。
func (u *HostUI) ClearRequest() {
	if u == nil || u.h == nil {
		return
	}
	C.ogv_hostui_clear_request()
}

// TakeRemember 读取并清空「记住此设备」勾选状态。
func (u *HostUI) TakeRemember() bool {
	if u == nil || u.h == nil {
		return false
	}
	return C.ogv_hostui_take_remember() != 0
}

func (u *HostUI) Close() {
	if u == nil || u.h == nil {
		return
	}
	C.ogv_hostui_destroy(u.h)
	u.h = nil
}

// Show 控制被控端窗口显隐（嵌入主程序时初始隐藏，授权请求到达时再弹出）。
func (u *HostUI) Show(visible bool) {
	if u == nil || u.h == nil {
		return
	}
	v := C.int(0)
	if visible {
		v = 1
	}
	C.ogv_hostui_show(v)
}

// Enabled 返回窗口上"允许远程控制"开关的状态。
func HostEnabled() bool { return C.ogv_hostui_enabled() != 0 }
