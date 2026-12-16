package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Opt in on an interactive desktop, with other OpenGV instances closed.
// Use a disposable profile. Disable ID reservation against real services.
func TestMainStartupAndTrayRecall(t *testing.T) {
	exe := os.Getenv("OGV_STARTUP_TEST_CLIENT")
	slow := os.Getenv("OGV_STARTUP_TEST_SLOW") == "1"
	pending := make(chan struct{}, 1)
	releaseID := make(chan struct{})
	var attempts atomic.Int32
	if slow {
		shutdown := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/desktop/guest-identity" || r.Method != "POST" {
				http.NotFound(w, r)
				return
			}
			attempt := attempts.Add(1)
			select {
			case pending <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-shutdown:
			case <-releaseID:
				// The first lookup straddles first paint and fails. The same
				// process must recover without another click or opening a lease.
				if attempt == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"deviceId":"123456789"}`))
			}
		}))
		defer server.Close()
		defer close(shutdown)
		exe = filepath.Join(t.TempDir(), "slow-account.exe")
		build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-ldflags", "-H windowsgui -X main.accountServerURL="+server.URL, "-o", exe, ".")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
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
		args := []string{"--assist-dev-loopback"}
		if slow {
			args = append(args, "--account-dev-http")
		} else {
			args = append(args, "--guest-id-lookup=false")
		}
		c := exec.CommandContext(ctx, exe, args...)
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
	if slow {
		select {
		case <-pending:
		case <-time.After(3 * time.Second):
			t.Fatal("no guest ID request observed")
		}
		if !responsive() {
			t.Fatal("window blocked during pending account request")
		}
		close(releaseID)
		wait("guest ID saved after first paint", time.Now(), func() bool {
			ids, _ := filepath.Glob(filepath.Join(dir, "OpenGV", "guest-display", "guest-display-id-*.bin"))
			return len(ids) == 1
		})
		if attempts.Load() != 2 || !responsive() {
			t.Fatal("startup lookup did not recover cleanly")
		}
	}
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
	// Normal desktop: expect an icon and a genuinely hidden window.
	// On an isolated desktop without a notification area, explicitly
	// require a *visible*, minimized window instead of accepting either.
	closeMode := os.Getenv("OGV_STARTUP_TEST_CLOSE")
	if closeMode == "" {
		closeMode = "tray"
	}
	if closeMode != "tray" && closeMode != "taskbar" {
		t.Fatalf("unknown OGV_STARTUP_TEST_CLOSE %q", closeMode)
	}
	for _, step := range []struct {
		name             string
		message, command uintptr
	}{{closeMode, 0x10, 0}, {"minimized", 0x112, 0xf020}} {
		iconic := func() bool { ok, _, _ := sessionIsIconic.Call(hwnd); return ok != 0 }
		if ok, _, err := sessionPostMessage.Call(hwnd, step.message, step.command, 0); ok == 0 {
			t.Fatal(err)
		}
		wait(step.name, time.Now(), func() bool {
			if step.name == "tray" {
				return !shown()
			}
			return shown() && iconic()
		})
		again := time.Now()
		if err := launch().Run(); err != nil {
			t.Fatal(err)
		}
		wait("relaunch from "+step.name, again, func() bool { return !iconic() && responsive() })
	}
}
