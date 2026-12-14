package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Opt in on an interactive desktop, with other OpenGV instances closed.
// Use an unconfigured local build and a disposable profile, never the user's data.
func TestMainStartupAndTrayRecall(t *testing.T) {
	exe := os.Getenv("OGV_STARTUP_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_STARTUP_TEST_CLIENT to a local Windows build")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := windows.UTF16PtrFromString("OpenGV 远程")
	if existing, _, _ := findWindowW.Call(0, uintptr(unsafe.Pointer(title))); existing != 0 {
		t.Skip("exit the running OpenGV client before testing tray recall")
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	dir := filepath.Join(t.TempDir(), "首次启动 测试")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	launch := func() *exec.Cmd {
		c := exec.CommandContext(ctx, exe, "--assist-dev-loopback")
		c.Dir = dir
		c.Env = append(c.Environ(), "APPDATA="+dir, "LOCALAPPDATA="+dir)
		c.Stderr = os.Stderr
		return c
	}
	p := launch()
	start := time.Now()
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = p.Wait(); close(done) }()
	defer func() { stop(); <-done }()
	t.Log("process started", time.Since(start))
	visible := user32wake.NewProc("IsWindowVisible")
	dwm := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	ping := user32wake.NewProc("SendMessageTimeoutW")
	var hwnd uintptr
	wait := func(label string, since time.Time, check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-done:
				t.Fatalf("%s: main process exited: %v", label, p.ProcessState)
			case <-time.After(10 * time.Millisecond):
			}
			if time.Since(since) > 8*time.Second {
				t.Fatalf("%s timeout", label)
			}
		}
		t.Log(label, time.Since(since))
	}
	// Simulate impatient double-clicks after the first process owns the
	// profile lock but before it has necessarily created a window.
	trace := filepath.Join(dir, "OpenGV", "startup.log")
	var repeats []<-chan error
	if os.Getenv("OGV_STARTUP_TEST_BURST") == "1" {
		wait("profile locked", start, func() bool {
			data, _ := os.ReadFile(trace)
			return bytes.Contains(data, []byte("ms preferences"))
		})
		for i := 0; i < 3; i++ {
			result := make(chan error, 1)
			repeats = append(repeats, result)
			c := launch()
			go func() { result <- c.Run() }()
		}
	}
	shown := func() bool { ok, _, _ := visible.Call(hwnd); return ok != 0 }
	wait("first visible window", start, func() bool {
		hwnd, _, _ = findWindowW.Call(0, uintptr(unsafe.Pointer(title)))
		var pid uint32
		_, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
		return err == nil && int(pid) == p.Process.Pid && shown()
	})
	// MyGo can show a still-cloaked window before drawing the first frame.
	responsive := func() bool {
		if !shown() {
			return false
		}
		var cloaked uint32
		const dwmwaCloaked = 14
		hr, _, _ := dwm.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
		if hr != 0 || cloaked != 0 {
			return false
		}
		var result uintptr
		ok, _, _ := ping.Call(hwnd, 0, 0, 0, 2, 50, uintptr(unsafe.Pointer(&result)))
		return ok != 0
	}
	wait("uncloaked and responding", start, responsive)
	for _, result := range repeats {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	wait("startup trace complete", start, func() bool {
		data, err := os.ReadFile(trace)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(data, []byte("ms ready")) != 1 || bytes.Count(data, []byte("ms existing-instance")) != len(repeats) {
			return false
		}
		t.Log(string(data))
		return true
	})
	if _, err := os.Stat(filepath.Join(dir, "OpenGV-go-host.log")); err == nil {
		t.Fatal("empty host log at startup")
	}
	for _, step := range []struct {
		name             string
		message, command uintptr
	}{{"tray", 0x10, 0}, {"minimized", 0x112, 0xf020}} {
		iconic := func() bool { ok, _, _ := sessionIsIconic.Call(hwnd); return ok != 0 }
		if ok, _, err := sessionPostMessage.Call(hwnd, step.message, step.command, 0); ok == 0 {
			t.Fatal(err)
		}
		wait(step.name, time.Now(), func() bool {
			if step.name == "tray" {
				return !shown()
			}
			return iconic()
		})
		again := time.Now()
		if err := launch().Run(); err != nil {
			t.Fatal(err)
		}
		wait("relaunch from "+step.name, again, func() bool { return !iconic() && responsive() })
	}
}
