package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	errSessionForeground   = errors.New("Windows 未将会话窗口置于前台")
	sessionUser32          = syscall.NewLazyDLL("user32.dll")
	sessionGetWindowPID    = sessionUser32.NewProc("GetWindowThreadProcessId")
	sessionIsIconic        = sessionUser32.NewProc("IsIconic")
	sessionShowWindowAsync = sessionUser32.NewProc("ShowWindowAsync")
	sessionSetForeground   = sessionUser32.NewProc("SetForegroundWindow")
	sessionPostMessage     = sessionUser32.NewProc("PostMessageW")
)

func withSessionProcess(process *os.Process, action func() error) error {
	if process == nil {
		return action()
	} // Synthetic records in unit tests.
	var actionErr error
	if err := process.WithHandle(func(handle uintptr) {
		// Keep the specific child process handle (and thus its PID) alive
		// across the ownership check and window action, even during Wait.
		if status, err := syscall.WaitForSingleObject(syscall.Handle(handle), 0); err != nil || status != syscall.WAIT_TIMEOUT {
			actionErr = fmt.Errorf("会话进程已结束或不可访问")
			return
		}
		actionErr = action()
	}); err != nil {
		return fmt.Errorf("验证会话进程：%w", err)
	}
	return actionErr
}

func sessionWindowPID(hwnd uintptr) int {
	var pid uint32
	if thread, _, _ := sessionGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid))); thread == 0 {
		return 0
	}
	return int(pid)
}

func showSessionWindow(hwnd uintptr) error {
	const swRestore = 9
	if iconic, _, _ := sessionIsIconic.Call(hwnd); iconic != 0 {
		if ok, _, err := sessionShowWindowAsync.Call(hwnd, swRestore); ok == 0 {
			return fmt.Errorf("还原会话窗口：%w", err)
		}
	}
	if ok, _, _ := sessionSetForeground.Call(hwnd); ok == 0 {
		return errSessionForeground
	}
	return nil
}

func closeSessionWindow(hwnd uintptr) error {
	const wmClose = 0x0010
	if ok, _, err := sessionPostMessage.Call(hwnd, wmClose, 0, 0); ok == 0 {
		return fmt.Errorf("关闭会话窗口：%w", err)
	}
	return nil
}
