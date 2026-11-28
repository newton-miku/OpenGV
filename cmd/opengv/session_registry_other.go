//go:build !windows

package main

import (
	"errors"
	"os"
)

func withSessionProcess(_ *os.Process, action func() error) error { return action() }
func sessionWindowPID(_ uintptr) int                              { return 0 }
func showSessionWindow(_ uintptr) error                           { return errors.New("会话窗口激活仅支持 Windows") }
func closeSessionWindow(_ uintptr) error                          { return errors.New("会话窗口关闭仅支持 Windows") }
