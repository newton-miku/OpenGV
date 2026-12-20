package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
)

func TestDesktopWindowConsentScopedDecision(t *testing.T) {
	for _, action := range []string{"allow", "deny", "terminal", "timeout", "replaced", "busy", "expired", "disconnect", "heartbeat"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link, stop := context.WithCancel(t.Context())
				defer stop()
				ask, cancel := context.WithTimeout(link, time.Minute)
				defer cancel()
				session := &desktopui.AssistanceSession{Peer: "fixture", ByID: true, Public: true}
				active := &desktopActivation{session: session, ctx: link}
				state := &desktopReceiverState{active: active}
				prompts, result := make(chan desktopWindowPrompt), make(chan bool, 1)
				terminal := action == "terminal"
				go func() { result <- askDesktopPermission(ask, link, session, prompts, terminal) }()
				first := <-prompts
				r := first.request
				if first.remove || r == nil || !r.Public || !r.ByID || r.Peer != session.Peer || r.Terminal != terminal || r.AppWindows == terminal {
					t.Fatal("prompt changed scope")
				}
				if action == "busy" || action == "expired" {
					other := &desktopui.AssistanceRequest{Terminal: true}
					if action == "busy" {
						state.request = other
					} else {
						copy := *session
						active.session = &copy
					}
					start := time.Now()
					if state.acceptWindowPrompt(first) || <-result || time.Since(start) != 0 || r.Decide(true) || action == "busy" && state.request != other {
						t.Fatal("stale or occupied prompt was accepted or waited for timeout")
					}
					return
				}
				if !state.acceptWindowPrompt(first) || state.request != r {
					t.Fatal("prompt not published")
				}
				switch action {
				case "disconnect":
					stop()
					if <-result || r.Decide(true) {
						t.Fatal("grant survived disconnect")
					}
					return
				case "timeout":
					<-ask.Done()
					if r.Decide(true) {
						t.Fatal("expired click accepted")
					}
				default:
					if !r.Decide(action != "deny") || r.Decide(true) {
						t.Fatal("expected exactly one decision")
					}
				}
				if action == "heartbeat" {
					time.Sleep(desktopRequestLimit)
				}
				remove := <-prompts
				if !remove.remove || remove.request != r {
					t.Fatal("wrong prompt withdrawn")
				}
				if action == "replaced" {
					other := &desktopui.AssistanceRequest{Terminal: true}
					state.request = other
					if state.acceptWindowPrompt(remove) || <-result || state.request != other {
						t.Fatal("old decision replaced another permission")
					}
					return
				}
				if !state.acceptWindowPrompt(remove) || state.request != nil || <-result != (action != "deny" && action != "timeout") || r.Decide(true) {
					t.Fatal("missing decision or prompt cleanup")
				}
			})
		})
	}
}

func TestDesktopWindowConsentOnlyOnePublicScope(t *testing.T) {
	s := &desktopui.AssistanceSession{Peer: "peer", Public: true}
	state := &desktopReceiverState{active: &desktopActivation{session: s, ctx: t.Context()}}
	for _, change := range []func(*desktopui.AssistanceRequest){
		func(r *desktopui.AssistanceRequest) { r.AppWindows = false },
		func(r *desktopui.AssistanceRequest) { r.Terminal = true },
		func(r *desktopui.AssistanceRequest) { r.WatchOnly = true },
		func(r *desktopui.AssistanceRequest) { r.FilesOnly = true },
		func(r *desktopui.AssistanceRequest) { r.WebInvite = true },
		func(r *desktopui.AssistanceRequest) { r.Public = false },
		func(r *desktopui.AssistanceRequest) { r.Peer = "other" },
		func(r *desktopui.AssistanceRequest) { r.ByID = true },
		func(r *desktopui.AssistanceRequest) { r.Decide = nil },
	} {
		r := &desktopui.AssistanceRequest{Peer: s.Peer, AppWindows: true, Public: true, Decide: func(bool) bool { return true }}
		change(r)
		if state.acceptWindowPrompt(desktopWindowPrompt{ctx: t.Context(), session: s, request: r}) || state.request != nil {
			t.Fatal("mismatched scope accepted")
		}
	}
}
