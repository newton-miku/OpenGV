package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

const (
	iceSetupNotice        = "公网连接协商未完成，请检查双方网络和被控端状态。"
	iceNoCandidatesNotice = "本机未收集到公网连接所需的网络地址，请检查网络或中继服务后重试。"
	mediaSetupNotice      = "公网链路已建立，但桌面媒体协商未完成，请检查被控端的屏幕采集。"
)

func TestDesktopSetupFailureStatus(t *testing.T) {
	for _, tc := range []struct {
		reason sessionEndReason
		notice string
	}{
		{"ice_setup_failed", iceSetupNotice},
		{"ice_no_candidates", iceNoCandidatesNotice},
		{"media_setup_failed", mediaSetupNotice},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			var wire bytes.Buffer
			reporter := sessionReporter{out: &wire}
			reporter.finish(tc.reason)
			reporter.ready(44)
			reporter.end()
			wantWire := "{\"event\":\"ended\",\"reason\":\"" + string(tc.reason) + "\"}\n"
			if wire.String() != wantWire {
				t.Errorf("setup failure was erased by the reporter: %q", wire.String())
			}
			for _, presented := range []bool{false, true} {
				input, want := wantWire, tc.reason
				if presented {
					input, want = "{\"event\":\"ready\",\"hwnd\":44}\n"+input, ""
				}
				var got sessionEndReason
				var ready, ends int
				readDesktopWindowEvents(t.Context(), strings.NewReader(input), false, func(h uintptr, action func(uintptr) error) error {
					if !presented || h != 44 || action != nil {
						t.Fatal("unexpected HWND ownership check")
					}
					return nil
				}, func(s desktopWindowState) {
					if s.window != nil {
						ready++
					} else {
						ends++
						got = s.reason
					}
				})
				if got != want || ends != 1 || (ready == 1) != presented {
					t.Errorf("presented=%t: got reason=%q ready=%d ends=%d; want reason=%q", presented, got, ready, ends, want)
				}
			}

			for _, mode := range []string{"close-after-notice", "child-already-exited", "user-cancel", "logout", "view-only"} {
				t.Run(mode, func(t *testing.T) {
					const target = "204958173"
					app := &desktopui.App{}
					updates := make(chan func(), 4)
					d := accountDesktopController{ctx: t.Context(), app: app, ice: desktopICE{LoopbackOnly: true}, update: func(f func()) { updates <- f }}
					d.launch = func(ctx context.Context, _ desktopChildRequest, _ bool, publish func(desktopWindowState)) error {
						publish(desktopWindowState{reason: tc.reason})
						if mode == "close-after-notice" {
							<-ctx.Done()
						}
						return nil
					}
					d.openDesktopWindow(desktopChildRequest{Target: target, Label: "fixture", Access: account.DesktopDirectory, ViewOnly: mode == "view-only"})
					v := &app.Account.Desktop
					if mode == "close-after-notice" {
						select {
						case update := <-updates:
							update()
						case <-t.Context().Done():
							t.Fatal("missing setup status")
						}
						if v.Outgoing != tc.notice || v.OutgoingPhase != desktopui.DesktopEnded || v.OnShow != nil {
							t.Errorf("setup failure while child is open: status=%q phase=%v", v.Outgoing, v.OutgoingPhase)
						}
						v.OnCancel()
					} else {
						d.workers.Wait() // Queue both UI callbacks before handling cancellation/logout.
						if mode == "user-cancel" {
							v.OnCancel()
						}
						if mode == "logout" {
							d.signOut()
						}
					}
					d.workers.Wait()
					close(updates)
					for update := range updates {
						update()
					}
					want := ""
					if mode == "close-after-notice" || mode == "child-already-exited" {
						want = tc.notice
					}
					if v.Outgoing != want || (v.OutgoingTargetID == target) != (want != "") || v.OutgoingID != "" || v.OnShow != nil || v.OnCancel != nil || v.DirectoryPreview != nil || d.window != nil {
						t.Errorf("retained status=%q target=%q active=%q; want=%q", v.Outgoing, v.OutgoingTargetID, v.OutgoingID, want)
					}
				})
			}
		})
	}
}
