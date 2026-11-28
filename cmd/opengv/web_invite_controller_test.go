package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/hostedinvite"
)

type fixtureUIQueue chan func()

func (q fixtureUIQueue) post(f func()) { q <- f }

func (q fixtureUIQueue) until(t *testing.T, condition func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for !condition() {
		select {
		case f := <-q:
			f()
		case <-timer.C:
			t.Fatal("fixture UI transition timed out")
		}
	}
}

func fixtureInviteConfig() (hostedinvite.Config, error) {
	return hostedinvite.Config{ViewerBase: "http://127.0.0.1:4567/v/", HostSignal: "ws://127.0.0.1:4567/v1/host"}, nil
}

func fixtureOffered(cfg hostedinvite.Config) hostedinvite.Event {
	return hostedinvite.Event{State: "invited", URL: cfg.ViewerBase + "#fixture-only", ExpiresAt: time.Now().Add(time.Minute)}
}

func TestWebInviteControllerForegroundLifecycle(t *testing.T) {
	for _, allow := range []bool{false, true} {
		t.Run(map[bool]string{false: "deny", true: "allow and scoped stop"}[allow], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			q := make(fixtureUIQueue, 96)
			join, finish := make(chan struct{}), make(chan struct{})
			var release sync.Once
			released := func() { release.Do(func() { close(finish) }) }
			var loads, starts, opens, decisions, writes, reveals atomic.Int32
			media := new(fixtureInviteMedia)
			visible := true
			a := &desktopui.App{}
			c := bindWebInvite(ctx, a, q.post, webInviteDeps{
				visible: func() bool { return visible },
				reveal:  func() { reveals.Add(1) },
				write: func(link string) error {
					writes.Add(1)
					cfg, _ := fixtureInviteConfig()
					if !strings.Contains(link, fixtureOffered(cfg).URL) {
						t.Error("clipboard did not contain the fixture viewer URL")
					}
					return nil
				},
				load: func() (hostedinvite.Config, error) {
					loads.Add(1)
					return fixtureInviteConfig()
				},
				run: func(r context.Context, cfg hostedinvite.Config, acquire hostedinvite.Acquire, notify func(hostedinvite.Event)) error {
					starts.Add(1)
					e := fixtureOffered(cfg)
					e.Message = "never display this test provider message"
					notify(e)
					select {
					case <-r.Done():
						return r.Err()
					case <-join:
					}
					m, err := acquire(r, func() { notify(hostedinvite.Event{State: "waiting"}) })
					if err != nil {
						notify(hostedinvite.Event{State: "closed", Message: "denied"})
						return err
					}
					notify(hostedinvite.Event{State: "connected"})
					<-r.Done()
					notify(hostedinvite.Event{State: "closed", Message: "closed"})
					<-finish // deliberately hold the simulated host/role despite closed event
					m.Close()
					return r.Err()
				},
				local: func(r context.Context, waiting func(), ask inviteAsk) (hostedinvite.Media, error) {
					opens.Add(1)
					waiting()
					answer := make(chan bool, 1)
					ask(func(v bool) bool { decisions.Add(1); answer <- v; return true })
					select {
					case yes := <-answer:
						if !yes {
							return nil, errWebNativeDeny
						}
						return media, nil
					case <-r.Done():
						return nil, r.Err()
					}
				},
			})
			t.Cleanup(func() { cancel(); released(); c.workers.Wait() })
			w := ui.NewTester(a.View, 920, 680)
			if loads.Load() != 0 || starts.Load() != 0 || opens.Load() != 0 {
				t.Fatal("binding must not load config, signal or open native host")
			}
			if err := w.Click("复制并分享"); err != nil {
				t.Fatal(err)
			}
			a.OnCreateWebInvite() // a repeated click must not create a second round
			q.until(t, func() bool { return a.WebInvite.State == "invited" })
			if opens.Load() != 0 || starts.Load() != 1 || loads.Load() != 1 || a.WebInvite.URL == "" || a.WebInvite.Message != inviteCopiedMessage || writes.Load() != 1 {
				t.Fatal("created link state incorrect or host opened before join")
			}
			old, staleStop := c.current, a.WebInvite.Stop
			close(join) // synthetic verified join; no socket or device access
			q.until(t, func() bool { w.Frame(); return w.HasText("同意网页协助") })
			if a.WebInvite.State != "waiting" || a.WebInvite.URL != "" || a.WebInvite.Message != inviteWaitingMessage || decisions.Load() != 0 || opens.Load() != 1 || reveals.Load() != 1 {
				t.Fatal("claim must clear the link, reveal the window and wait for manual approval")
			}
			button, reason := "不同意", "你已拒绝"
			if allow {
				button, reason = "同意网页协助", "你已结束"
			}
			if err := w.Click(button); err != nil {
				t.Fatal(err)
			}
			if allow {
				q.until(t, func() bool { return a.WebInvite.State == "connected" })
				w.Frame()
				if !w.HasText("网页协助已连接") || a.RemoteAssistEnabled || a.RemoteAssistCode != "" {
					t.Fatal("foreground web status missing or polluted LAN state")
				}
				if err := w.Click("结束网页协助"); err != nil {
					t.Fatal(err)
				}
				a.OnCreateWebInvite()
				if a.WebInvite.State != "stopping" || c.current != old || starts.Load() != 1 || media.closes.Load() != 0 {
					t.Fatal("reused the generation before true host release")
				}
				released()
			}
			q.until(t, func() bool { return a.WebInvite.State == "closed" })
			if decisions.Load() != 1 || (media.closes.Load() == 1) != allow || !strings.Contains(a.WebInvite.Message, reason) || c.current != nil {
				t.Fatal("incorrect release, decision count or end provenance")
			}
			a.OnCreateWebInvite()
			c.event(old, hostedinvite.Event{State: "invited", URL: "stale-fixture"})
			staleStop(desktopui.WebInviteByOwner)
			if a.WebInvite.State != "creating" || a.WebInvite.URL != "" || c.current == old || writes.Load() != 1 {
				t.Fatal("stale callback revived/stopped another round")
			}
			visible = false // tray or minimize: the round must survive
			flushInviteUI(t, q)
			if c.current == nil || a.WebInvite.State == "closed" || a.WebInvite.State == "stopping" {
				t.Fatal("hiding the main window ended the web invitation")
			}
			a.WebInvite.Stop(desktopui.WebInviteByOwner)
			q.until(t, func() bool { return a.WebInvite.State == "closed" })
		})
	}
}

func TestWebInviteControllerConflictAndConfigFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := make(fixtureUIQueue, 64)
	a := &desktopui.App{}
	var loads, runs, writes atomic.Int32
	var missing atomic.Bool
	missing.Store(true)
	c := bindWebInvite(ctx, a, q.post, webInviteDeps{
		visible: func() bool { return true },
		write:   func(string) error { writes.Add(1); return nil },
		load: func() (hostedinvite.Config, error) {
			loads.Add(1)
			if missing.Load() {
				return hostedinvite.Config{}, errWebInviteNoConfig
			}
			return fixtureInviteConfig()
		},
		run: func(r context.Context, cfg hostedinvite.Config, _ hostedinvite.Acquire, notify func(hostedinvite.Event)) error {
			runs.Add(1)
			notify(fixtureOffered(cfg))
			<-r.Done()
			return errors.New("never expose test provider credentials")
		},
	})
	t.Cleanup(func() { cancel(); c.workers.Wait() })
	a.SetAssistanceStatus(desktopui.AssistanceStatus{Enabled: true, Code: "fixture-LAN"})
	a.OnCreateWebInvite()
	q.until(t, func() bool { return a.WebInvite.State == "closed" })
	if loads.Load() != 1 || runs.Load() != 0 || writes.Load() != 0 || !strings.Contains(a.WebInvite.Message, "opengv-webinvite.json") || a.RemoteAssistCode != "fixture-LAN" {
		t.Fatal("an idle LAN listener must neither block sharing nor be disturbed; absent configuration must not create a signal connection")
	}
	a.SetAssistanceStatus(desktopui.AssistanceStatus{})
	missing.Store(false)
	a.OnCreateWebInvite()
	q.until(t, func() bool { return a.WebInvite.State == "invited" })
	account := &desktopui.AssistanceSession{Peer: "fixture account", Public: true, FilesOnly: true}
	a.SetAccountAssistanceStatus(nil, account, 0)
	if a.WebInvite.State != "stopping" || a.WebInvite.URL != "" || writes.Load() != 1 {
		t.Fatal("account role conflict did not revoke the URL immediately")
	}
	q.until(t, func() bool { return a.WebInvite.State == "closed" })
	w := ui.NewTester(a.View, 920, 680)
	if !w.HasText("文件会话进行中") || !strings.Contains(a.WebInvite.Message, "其他协助会话") || strings.Contains(a.WebInvite.Message, "credentials") {
		t.Fatal("web cleanup changed another role or exposed raw provider text")
	}
}

func TestWebShareReadsCurrentGuestCodeAtCopyTime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := make(fixtureUIQueue, 32)
	a := &desktopui.App{RemoteAssistEnabled: true, RemoteAssistCode: "lan-only"}
	a.Account.Configured = true
	g := &a.Account.Desktop.Guest
	*g = desktopui.GuestDesktopControls{Enabled: true, DeviceID: "123456789", Temporary: "0987654321"}
	var copied []string
	c := bindWebInvite(ctx, a, q.post, webInviteDeps{
		load: fixtureInviteConfig, visible: func() bool { return true },
		write: func(text string) error { copied = append(copied, text); return nil },
		run: func(r context.Context, cfg hostedinvite.Config, _ hostedinvite.Acquire, update func(hostedinvite.Event)) error {
			update(fixtureOffered(cfg))
			<-r.Done()
			return r.Err()
		},
	})
	t.Cleanup(func() { cancel(); c.workers.Wait() })
	a.OnCreateWebInvite()
	q.until(t, func() bool { return len(copied) == 1 })
	url := a.WebInvite.URL
	if !strings.Contains(copied[0], "\n设备ID：123456789\n设备验证码：0987654321\n") || strings.Contains(copied[0], a.RemoteAssistCode) || !strings.HasSuffix(copied[0], "\n点击链接可直接发起远程协助："+url) {
		t.Fatal("copy did not pair the receiver ID with its own temporary code and invite")
	}
	g.Temporary = "0123456789"
	a.OnCreateWebInvite()
	if len(copied) != 2 || !strings.Contains(copied[1], "\n设备验证码：0123456789\n") || strings.Contains(copied[1], "0987654321") || !strings.HasSuffix(copied[1], url) {
		t.Fatal("re-copy must use the freshly displayed code on the same invite")
	}
	g.Enabled = false
	a.OnCreateWebInvite()
	if len(copied) != 3 || strings.Contains(copied[2], "设备ID：") || strings.Contains(copied[2], "设备验证码：") || !strings.HasSuffix(copied[2], url) {
		t.Fatal("web-only sharing must not fabricate a device or reuse a stale/LAN code")
	}
}

func TestWebInviteControllerExitWithoutUIMessagePump(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q, entered := make(fixtureUIQueue, 64), make(chan struct{})
	a := &desktopui.App{}
	c := bindWebInvite(ctx, a, q.post, webInviteDeps{
		load: fixtureInviteConfig, visible: func() bool { return true },
		run: func(r context.Context, cfg hostedinvite.Config, acquire hostedinvite.Acquire, update func(hostedinvite.Event)) error {
			update(fixtureOffered(cfg))
			close(entered)
			_, err := acquire(r, nil)
			return err
		},
	})
	a.OnCreateWebInvite()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("fixture did not reach native admission gate")
	}
	cancel() // App.Run has exited; queued UI callbacks will not run.
	done := make(chan struct{})
	go func() { c.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("exit waits for an unavailable main-thread approval callback")
	}
}
