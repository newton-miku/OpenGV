package main

import "golang.org/x/sys/windows"

func startupNotice(message string) {
	title, _ := windows.UTF16PtrFromString("OpenGV 启动提示")
	body, _ := windows.UTF16PtrFromString(message + "\n可检查本机诊断记录：%LOCALAPPDATA%\\OpenGV\\startup.log")
	_, _ = windows.MessageBox(0, body, title, windows.MB_OK|windows.MB_ICONWARNING)
}
