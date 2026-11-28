package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/hostedinvite"
)

// A marker behind posted callbacks flushes the UI queue without time-based sleeps.
func flushInviteUI(t *testing.T, q fixtureUIQueue) {
	t.Helper()
	seen := false
	q.post(func() { seen = true })
	q.until(t, func() bool { return seen })
}

func awaitInviteFixture(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture broker did not post its event")
	}
}

// Each runner parks an offer in the UI queue. Change the foreground or broker
// state before draining that queue; none of these cases may write the clipboard.
func TestWebInviteShareQueuedOfferGuards(t *testing.T) {
	for _, phase := range []string{
		"window-closed", "revoked", "other-session", "other-request",
		"returned", "broker-ended", "signal-done", "expired", "missing-deadline",
		"missing-link", "different-viewer", "multi-line",
	} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			q, parked, ended := make(fixtureUIQueue, 64), make(chan struct{}), make(chan struct{})
			a := new(desktopui.App)
			visible := true
			var writes, runs atomic.Int32
			c := bindWebInvite(ctx, a, q.post, webInviteDeps{
				load: fixtureInviteConfig, visible: func() bool { return visible },
				write: func(string) error { writes.Add(1); return nil },
				run: func(ctx context.Context, cfg hostedinvite.Config, _ hostedinvite.Acquire, notify func(hostedinvite.Event)) error {
					runs.Add(1)
					e := fixtureOffered(cfg)
					e.Done = ended
					switch phase {
					case "expired":
						e.ExpiresAt = time.Now().Add(-time.Second)
					case "missing-deadline":
						e.ExpiresAt = time.Time{}
					case "missing-link":
						e.URL = ""
					case "different-viewer":
						e.URL = "http://127.0.0.1/other/#fixture-only"
					case "multi-line":
						e.URL += "\nnot-a-link"
					}
					notify(e)
					if phase == "broker-ended" {
						notify(hostedinvite.Event{State: "closed", Message: "denied"})
					}
					close(parked)
					if phase == "returned" {
						return nil
					}
					<-ctx.Done()
					return ctx.Err()
				},
			})
			t.Cleanup(func() { cancel(); c.workers.Wait() })
			c.create()
			awaitInviteFixture(t, parked)
			switch phase {
			case "window-closed":
				previousClick := a.OnCreateWebInvite
				c.windowClosed()
				previousClick() // closure captured by a now-disposed rendered button
				if a.OnCreateWebInvite != nil || c.current != nil {
					t.Fatal("window disposal did not disarm the retained share button")
				}
			case "revoked":
				a.WebInvite.Stop(desktopui.WebInviteByOwner)
			case "other-session":
				a.SetAccountAssistanceStatus(nil, &desktopui.AssistanceSession{}, 0)
			case "other-request":
				a.SetAccountAssistanceStatus(&desktopui.AssistanceRequest{}, nil, 0)
			case "returned":
				c.workers.Wait() // teardown was posted but neither callback was consumed
			case "signal-done":
				close(ended) // internal signal read has ended; runner still draining
			}
			flushInviteUI(t, q)
			if c.current != nil {
				c.create() // a stale share click must not write either
			}
			if writes.Load() != 0 || runs.Load() != 1 || a.WebInvite.Message == inviteCopiedMessage {
				t.Fatal("ineligible offer reached the clipboard or reported success")
			}
			if phase == "other-request" {
				if a.WebInvite.State != "invited" || a.WebInvite.URL == "" || !strings.Contains(a.WebInvite.Message, "请求") {
					t.Fatal("pending account consent should postpone rather than revoke the share")
				}
				a.SetAccountAssistanceStatus(nil, nil, 0)
				flushInviteUI(t, q)
				if writes.Load() != 0 {
					t.Fatal("dismissing someone else's request implicitly copied an invitation")
				}
				c.create()
				if writes.Load() != 1 || runs.Load() != 1 || a.WebInvite.Message != inviteCopiedMessage {
					t.Fatal("explicit retry failed to copy the existing live invitation")
				}
			} else if a.WebInvite.URL != "" {
				t.Fatal("an unavailable offer remained copyable in UI state")
			}
		})
	}
}

func TestWebInviteShareJoinedBeforeOfferUI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := make(fixtureUIQueue, 64)
	var writes, opens, decisions atomic.Int32
	a := new(desktopui.App)
	c := bindWebInvite(ctx, a, q.post, webInviteDeps{
		load: fixtureInviteConfig, visible: func() bool { return true },
		write: func(string) error { writes.Add(1); return nil },
		run: func(ctx context.Context, cfg hostedinvite.Config, acquire hostedinvite.Acquire, notify func(hostedinvite.Event)) error {
			notify(fixtureOffered(cfg))
			_, err := acquire(ctx, func() { notify(hostedinvite.Event{State: "waiting"}) })
			return err
		},
		local: func(ctx context.Context, waiting func(), ask inviteAsk) (hostedinvite.Media, error) {
			opens.Add(1)
			waiting()
			ask(func(bool) bool { decisions.Add(1); return false })
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	t.Cleanup(func() { cancel(); c.workers.Wait() })
	c.create()
	// Delay every UI callback until the worker has observed the verified claim.
	// The ticker may also post a callback; never infer a claim from queue length.
	r := c.current
	var delayed []func()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case f := <-q:
			delayed = append(delayed, f)
		case <-timeout.C:
			t.Fatal("fixture acquire did not reach its generation barrier")
		}
		r.shareMu.Lock()
		claimed := r.unshareable
		r.shareMu.Unlock()
		if claimed {
			break
		}
	}
	for _, f := range delayed {
		f()
	}
	q.until(t, func() bool { return a.WebInvite.State == "waiting" })
	c.create()
	if writes.Load() != 0 || opens.Load() != 1 || decisions.Load() != 0 || a.WebInvite.URL != "" || a.WebInvite.Message != inviteWaitingMessage {
		t.Fatal("claimed link was copied or waiting for manual consent was bypassed")
	}
}

func TestWebInviteShareDuplicateEventsAndRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q, parked, done := make(fixtureUIQueue, 64), make(chan struct{}), make(chan struct{})
	a := new(desktopui.App)
	cfg, _ := fixtureInviteConfig()
	e := fixtureOffered(cfg)
	e.Done = done
	var writes, runs atomic.Int32
	c := bindWebInvite(ctx, a, q.post, webInviteDeps{
		load: fixtureInviteConfig, visible: func() bool { return true },
		run: func(ctx context.Context, _ hostedinvite.Config, _ hostedinvite.Acquire, notify func(hostedinvite.Event)) error {
			runs.Add(1)
			notify(e)
			dup := e
			dup.URL += "-duplicate"
			notify(dup)
			close(parked)
			<-ctx.Done()
			return ctx.Err()
		},
		write: func(link string) error {
			if !strings.Contains(link, e.URL) {
				t.Error("duplicate offer replaced the original invitation")
			}
			switch writes.Add(1) {
			case 1:
				return errors.New("private fixture error; never show this")
			case 3:
				close(done) // signal died inside the simulated slow native write
			}
			return nil
		},
	})
	t.Cleanup(func() { cancel(); c.workers.Wait() })
	c.create()
	awaitInviteFixture(t, parked)
	c.create() // still creating: no second broker round or premature write
	if writes.Load() != 0 || runs.Load() != 1 {
		t.Fatal("worker wrote before the UI queue consumed the event")
	}
	flushInviteUI(t, q)
	if writes.Load() != 1 || a.WebInvite.URL != e.URL || a.WebInvite.Message != inviteRetryMessage {
		t.Fatal("failed writer lost the link, leaked error text, or retried without another click")
	}
	c.create()
	if writes.Load() != 2 || a.WebInvite.URL != e.URL || a.WebInvite.Message != inviteCopiedMessage {
		t.Fatal("owner retry did not re-copy the same valid invitation")
	}
	c.create()
	c.create()
	if writes.Load() != 3 || runs.Load() != 1 || a.WebInvite.URL != "" || a.WebInvite.Message == inviteCopiedMessage {
		t.Fatal("signaling cancellation during clipboard write falsely reported success or allowed re-copy")
	}
}
