package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

func TestDesktopFirstFrameStatusPipe(t *testing.T) {
	const deadline = "{\"event\":\"ended\",\"reason\":\"first_frame_timeout\"}\n"
	const ended = "{\"event\":\"ended\"}\n"
	const ready = "{\"event\":\"ready\",\"hwnd\":44}\n"
	for _, tc := range []struct {
		name, wire             string
		wantReady, wantTimeout bool
	}{
		{"typed failure before any render", deadline + ready + deadline, false, true},
		{"after render is just ended", ready + deadline, true, false},
		{"malformed HWND", "{\"event\":\"ended\",\"hwnd\":44,\"reason\":\"first_frame_timeout\"}\n" + ended, false, false},
		{"unrelated data", "{\"event\":\"ended\",\"reason\":\"diagnostic text\"}\n", false, false},
		{"oversized", strings.Repeat(" ", 260) + deadline, false, false},
		{"partial", strings.TrimSpace(deadline), false, false},
		{"bare EOF", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var nReady, nEnd int
			var got sessionEndReason
			readDesktopWindowEvents(t.Context(), strings.NewReader(tc.wire), false, func(h uintptr, action func(uintptr) error) error {
				if h != 44 || action != nil {
					t.Fatal("unexpected owned-window operation")
				}
				return nil
			}, func(s desktopWindowState) {
				if s.window != nil {
					nReady++
				} else {
					nEnd++
					got = s.reason
				}
			})
			if nEnd != 1 || nReady > 1 || (nReady == 1) != tc.wantReady || (got == sessionEndFirstFrameTimeout) != tc.wantTimeout {
				t.Fatalf("ready=%d end=%d reason=%q", nReady, nEnd, got)
			}
		})
	}
	var b bytes.Buffer
	reporter := sessionReporter{out: &b}
	reporter.finish(sessionEndFirstFrameTimeout)
	reporter.ready(44)
	reporter.end()
	if b.String() != deadline {
		t.Fatalf("terminal report was not a single fixed record: %q", b.String())
	}
	b.Reset()
	reporter = sessionReporter{out: &b}
	reporter.ready(44)
	reporter.finish(sessionEndFirstFrameTimeout)
	if b.String() != ready+ended {
		t.Fatalf("already-rendered window was mislabeled: %q", b.String())
	}
}

func TestDesktopFirstFrameStatusRetainedAfterChildExit(t *testing.T) {
	const target = "204958173"
	for _, tc := range []struct {
		name           string
		exitErr        error
		cancel, logout bool
		want           bool
	}{
		{"closed error window", nil, false, false, true},
		{"terminal status followed by child exit error", errors.New("generic exit error"), false, false, true},
		{"cancel before processing terminal result", nil, true, false, false},
		{"logout before processing terminal result", nil, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &desktopui.App{}
			ui := make(chan func(), 4)
			d := accountDesktopController{ctx: t.Context(), app: app, ice: desktopICE{LoopbackOnly: true}, update: func(f func()) { ui <- f }}
			calls := 0
			d.launch = func(_ context.Context, req desktopChildRequest, _ bool, publish func(desktopWindowState)) error {
				calls++
				if req.Target != target {
					return errors.New("wrong fixture target")
				}
				publish(desktopWindowState{reason: sessionEndFirstFrameTimeout})
				return tc.exitErr
			}
			d.openDesktopWindow(desktopChildRequest{Target: target, Label: "fixture", Access: account.DesktopDirectory})
			d.workers.Wait() // Let the child exit before the parent UI processes either callback.
			v := &app.Account.Desktop
			if tc.cancel {
				v.OnCancel()
			}
			if tc.logout {
				d.signOut()
			}
			close(ui)
			for f := range ui {
				f()
			}
			want := ""
			if tc.want {
				want = errDesktopFirstFrameTimeout.Error()
			}
			if calls != 1 || v.Outgoing != want || (v.OutgoingTargetID == target) != tc.want || v.OutgoingID != "" || v.OnCancel != nil || v.OnShow != nil || v.DirectoryPreview != nil || d.window != nil {
				t.Fatalf("terminal result: calls=%d status=%q target=%q active=%q cancel=%t show=%t preview=%t", calls, v.Outgoing, v.OutgoingTargetID, v.OutgoingID, v.OnCancel != nil, v.OnShow != nil, v.DirectoryPreview != nil)
			}
		})
	}
}
