package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"testing"
	"testing/synctest"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

func TestDesktopToolPipe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		live, closeWindow := context.WithCancel(t.Context())
		defer closeWindow()
		r, w := io.Pipe()
		defer w.Close()
		defer r.Close()
		open := desktopToolLauncher(live, w)
		got := make(chan string, 3)
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			readDesktopToolRequests(bufio.NewReader(r), true, func(name string) { got <- name })
		}()
		if open("shell") == nil || open("") == nil {
			t.Fatal("accepted non-selector")
		}
		for _, name := range []string{desktopui.DeviceToolFiles, desktopui.DeviceToolTerminal, desktopui.DeviceToolPortMap} {
			if err := open(name); err != nil {
				t.Fatal(err)
			}
			if msg := <-got; msg != name {
				t.Fatalf("selected %s instead of %s", msg, name)
			}
		}
		closeWindow()
		synctest.Wait()
		if open(desktopui.DeviceToolTerminal) == nil {
			t.Fatal("accepted retired session")
		}
		w.Close()
		<-ended
	})
}

func TestDesktopToolScope(t *testing.T) {
	const tool = desktopui.DeviceToolTerminal
	for _, tc := range []struct {
		access         account.DesktopAccess
		watch, allowed bool
	}{
		{account.DesktopDirectory, false, true}, {account.DesktopDirectory, true, false},
		{account.DesktopIDAsk, false, false}, {account.DesktopIDPassword, false, false},
	} {
		r := desktopChildRequest{Access: tc.access, ViewOnly: tc.watch, Tool: tool, Token: account.NewSecret(), Self: "123456789", Target: "234567891", Label: "fixture"}
		if tc.access == account.DesktopIDPassword {
			r.Password = "local-test"
		}
		if r.allowToolWindow() != tc.allowed || (r.validate() == nil) != tc.allowed {
			t.Fatal("startup scope")
		}
		calls := 0
		readDesktopToolRequests(bytes.NewReader([]byte{1, 0, 1}), r.allowToolWindow(), func(s string) {
			calls++
			if s != tool {
				t.Fatal(s)
			}
		})
		if tc.allowed && calls != 1 || !tc.allowed && calls != 0 {
			t.Fatal("malformed, ID or watch tool accepted")
		}
	}
}

func TestDesktopToolExistingWindow(t *testing.T) {
	const id, other = "204958173", "204958174"
	app := &desktopui.App{}
	app.Account.SetDirectory("account", []desktopui.AccountDevice{{ID: id, Online: true}, {ID: other, Online: true}})
	d := accountDesktopController{ctx: t.Context(), app: app, login: desktopLogin{token: account.NewSecret(), deviceID: "123456789"}}
	calls := 0
	d.window = &desktopWindowRun{openTool: func(s string) error {
		if s != desktopui.DeviceToolTerminal {
			t.Fatal(s)
		}
		calls++
		return nil
	}}
	v := &app.Account.Desktop
	v.OutgoingID, v.OutgoingPhase = id, desktopui.DesktopStreaming
	if d.connectTool(id, desktopui.DeviceToolTerminal) != nil || calls != 1 {
		t.Fatal("active child was not reused")
	}
	if d.connectTool(other, desktopui.DeviceToolTerminal) == nil || d.connectTool(id, "shell") == nil {
		t.Fatal("wrong window or selector")
	}
	v.OutgoingWatch = true
	if d.connectTool(id, desktopui.DeviceToolTerminal) == nil {
		t.Fatal("tool in watch mode")
	}
	v.OutgoingWatch = false
	d.window.closing = true
	if d.connectTool(id, desktopui.DeviceToolTerminal) == nil || calls != 1 {
		t.Fatal("stale dispatch")
	}
}

func TestDesktopToolChecksSessionAtDispatch(t *testing.T) {
	var queued func()
	p := &livePresenter{schedule: func(f func()) { queued = f }}
	p.toolControl = func(uint32, []byte) error { t.Fatal("unexpected write"); return nil }
	p.model.quality.authorized = true
	p.model.videoReady = true
	p.scheduleDirectoryTool(t.Context(), desktopui.DeviceToolTerminal)
	if queued == nil {
		t.Fatal("request did not reach UI")
	}
	p.model.ended = true
	queued()
	if p.term != nil {
		t.Fatal("created a terminal after disconnection")
	}
}
