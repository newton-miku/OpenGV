package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/hostedinvite"
	"opengv/internal/invitesignal"
	"opengv/internal/proto"
)

// Use the real broker, confined to its host endpoint on ephemeral IPv4 loopback.
// Viewer and every other route are explicitly unavailable, so this fixture cannot
// join or approve; it only exercises the host-side pre-consent share path.
func shareBroker(t *testing.T, compact bool) (hostedinvite.Config, *atomic.Int32) {
	t.Helper()
	s := httptest.NewUnstartedServer(nil)
	host := s.Listener.Addr().String()
	if !strings.HasPrefix(host, "127.0.0.1:") {
		_ = s.Listener.Close()
		t.Fatal("loopback IPv4 fixture unavailable")
	}
	cfg := invitesignal.Defaults()
	cfg.CompactInvites = compact
	cfg.ViewerOrigin, cfg.SignalHost = "http://"+host, host
	b, err := invitesignal.New(cfg)
	if err != nil {
		_ = s.Listener.Close()
		t.Fatal("could not initialize isolated signaling broker")
	}
	var upgrades atomic.Int32
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/host" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		upgrades.Add(1)
		b.ServeHTTP(w, r)
	})
	s.Start()
	t.Cleanup(func() { b.Close(); s.Close() })
	return hostedinvite.Config{ViewerBase: cfg.ViewerOrigin + "/assist/", HostSignal: "ws://" + host + "/v1/host"}, &upgrades
}

// shareURLFromText extracts and validates the viewer URL from a share text payload.
// The share text may wrap the URL after a localised prefix; returns "" on failure.
func shareURLFromText(raw, base string) string {
	candidate := raw
	const pfx = "\n点击链接可直接发起远程协助："
	if idx := strings.LastIndex(raw, pfx); idx >= 0 {
		candidate = raw[idx+len(pfx):]
	}
	u, err := url.Parse(candidate)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment == "" {
		return ""
	}
	fragment := "#" + u.Fragment
	parts, valid := proto.ParseInviteFragment(fragment)
	clear(parts.Key[:])
	if !valid || candidate != base+fragment {
		return ""
	}
	return candidate
}

func shareURLValid(raw, base string) bool { return shareURLFromText(raw, base) != "" }

func shareAssertPrivate(t *testing.T, w *controllerWindow, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("privacy check received a malformed fixture link")
	}
	blocked := []string{"#r=", "&t=", "&k=", "#2.", "127.0.0.1:", "IN_MEMORY_WRITER_SENTINEL", raw}
	if parts, ok := proto.ParseInviteFragment("#" + u.Fragment); ok {
		blocked = append(blocked, parts.Room, parts.Ticket, base64.RawURLEncoding.EncodeToString(parts.Key[:]))
		clear(parts.Key[:])
	}
	if encoded, ok := strings.CutPrefix(u.Fragment, "2."); ok {
		buf, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil || len(buf) != 32 {
			t.Fatal("malformed compact privacy fixture")
		}
		blocked = append(blocked, encoded, base64.RawURLEncoding.EncodeToString(buf[:16]))
		clear(buf)
	}
	check := func(text string) {
		for _, secret := range blocked {
			if secret != "" && strings.Contains(text, secret) {
				t.Fatal("invitation material, endpoint or raw clipboard error appeared in the desktop UI")
			}
		}
	}
	for _, s := range w.Texts() {
		check(s)
	}
	for _, n := range w.AccessAll() {
		check(n.Name)
		check(n.Value)
		check(n.Description)
		check(n.Placeholder)
	}
}

func TestOneClickShareBeforeConsent(t *testing.T) {
	t.Setenv("OGV_INVITE_HOST_KEY", "") // Never attach local credentials to this test broker.
	for _, tc := range []struct {
		name        string
		failWrite   bool
		missingOnce bool
		compact     bool
	}{
		{name: "first-click-copies"},
		{name: "compact-first-click-copies", compact: true},
		{name: "writer-busy-retry", failWrite: true},
		{name: "missing-config-retry", missingOnce: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, upgrades := shareBroker(t, tc.compact)
			ctx, cancel := context.WithCancel(context.Background())
			q := make(fixtureUIQueue, 96)
			a := shareFixture(t)
			var loads, nativeCalls atomic.Int32
			attempts := 0
			var first [sha256.Size]byte
			c := bindWebInvite(ctx, a, q.post, webInviteDeps{
				visible: func() bool { return true },
				load: func() (hostedinvite.Config, error) {
					if loads.Add(1) == 1 && tc.missingOnce {
						return hostedinvite.Config{}, errWebInviteNoConfig
					}
					return cfg, nil
				},
				run: hostedinvite.Run,
				local: func(context.Context, func(), inviteAsk) (hostedinvite.Media, error) {
					nativeCalls.Add(1)
					return nil, errors.New("unexpected native acquisition")
				},
				write: func(s string) error {
					attempts++
					if !shareURLValid(s, cfg.ViewerBase) || a.WebInvite.State != "invited" || !strings.Contains(s, a.WebInvite.URL) ||
						strings.HasPrefix(a.WebInvite.URL, cfg.ViewerBase+"#2.") != tc.compact {
						t.Fatal("writer did not receive share text containing the valid invite URL")
					}
					h := sha256.Sum256([]byte(s))
					if attempts == 1 {
						first = h // In-memory equality witness only; never emit or persist this digest.
						if tc.failWrite {
							return errors.New("IN_MEMORY_WRITER_SENTINEL")
						}
					} else if h != first {
						t.Fatal("re-copy minted or substituted a different link")
					}
					return nil
				},
			})
			t.Cleanup(func() { cancel(); c.workers.Wait(); clear(first[:]) })
			w := newControllerWindow(t, a.View, 920, 680)
			w.SetScale(1.25)
			w.Frame()
			click := func(label string) {
				t.Helper()
				if err := w.Click(label); err != nil {
					t.Fatalf("could not click desktop action %q", label)
				}
			}
			if attempts != 0 || loads.Load() != 0 || upgrades.Load() != 0 {
				t.Fatal("mounting the page created or copied an invite")
			}
			click(shareAction)
			if a.WebInvite.State != "creating" || attempts != 0 {
				t.Fatal("one click did not enter creating before the broker reply")
			}
			// The UI queue is still unpumped: this frame is observably before any async result.
			w.Frame()
			bar, hasBar := w.AccessByRole(ui.RoleStatus, "邀请状态")
			row, hasRow := w.AccessByRole(ui.RoleGroup, "本设备")
			if !hasBar || bar.Offscreen || !hasRow || !strings.Contains(bar.Description, "正在生成邀请链接") ||
				min(bar.Bounds.Y+bar.Bounds.H, row.Bounds.Y+row.Bounds.H) > max(bar.Bounds.Y, row.Bounds.Y) {
				t.Fatal("waiting feedback is missing or overlaps the ID row")
			}
			wantLoads := int32(1)
			if tc.missingOnce {
				q.until(t, func() bool { return a.WebInvite.State == "closed" })
				w.publish()
				bar, ok := w.AccessByRole(ui.RoleStatus, "邀请状态")
				card := shareLocalRow(t, w.Tester, 920, 680)
				if !ok || bar.Offscreen || !strings.Contains(bar.Description, "未找到网页邀请配置") ||
					min(bar.Bounds.Y+bar.Bounds.H, card.Y+card.H) > max(bar.Bounds.Y, card.Y) ||
					attempts != 0 || upgrades.Load() != 0 || nativeCalls.Load() != 0 || loads.Load() != 1 || a.WebInvite.URL != "" {
					t.Fatal("missing configuration did not end with only safe retry feedback")
				}
				shareAssertPrivate(t, w, "")
				wantLoads++
				click(shareAction) // The next isolated load supplies the loopback configuration.
				if a.WebInvite.State != "creating" || attempts != 0 {
					t.Fatal("retry after generation failure did not start a fresh attempt")
				}
			}
			q.until(t, func() bool { return attempts > 0 || a.WebInvite.State == "closed" })
			assertLive := func(n int, feedback string) {
				t.Helper()
				w.publish()
				if attempts != n || loads.Load() != wantLoads || upgrades.Load() != 1 || nativeCalls.Load() != 0 || a.WebInvite.State != "invited" {
					t.Fatal("expected one unclaimed broker round and the requested number of memory-only writes")
				}
				shareAssertPrivate(t, w, a.WebInvite.URL)
				card := shareLocalRow(t, w.Tester, 920, 680)
				bar, ok := w.AccessByRole(ui.RoleStatus, "邀请状态")
				stop, hasStop := w.AccessByRole(ui.RoleButton, "撤销网页邀请")
				if !ok || bar.Offscreen || !hasStop || stop.Offscreen || stop.Disabled || !shareContains(bar.Bounds, stop.Bounds) ||
					min(bar.Bounds.Y+bar.Bounds.H, card.Y+card.H) > max(bar.Bounds.Y, card.Y) {
					t.Fatal("invite feedback or revoke action is missing or overlays the device card")
				}
				for _, s := range w.Texts() {
					if r, ok := w.Find(s); ok && strings.Contains(s, feedback) && shareContains(bar.Bounds, r) {
						return
					}
				}
				t.Fatal("copy result is not visible in the global status bar")
			}
			feedback := "已复制协助信息"
			if tc.failWrite {
				feedback = "复制失败"
			}
			assertLive(1, feedback) // No extra UI input between the click and this write.
			click(shareAction)
			assertLive(2, "已复制协助信息")
			click("撤销网页邀请")
			q.until(t, func() bool { return c.current == nil })
			w.publish()
			if a.WebInvite.State != "closed" || a.WebInvite.URL != "" || attempts != 2 || nativeCalls.Load() != 0 ||
				w.Clipboard() != "" || len(w.OpenedURLs()) != 0 {
				t.Fatal("revoke did not clear the invite or an unintended host/browser action was observed")
			}
			shareAssertPrivate(t, w, "")
			click("收起邀请通知")
			if _, ok := w.AccessByRole(ui.RoleStatus, "邀请状态"); ok {
				t.Fatal("dismissed invite notice stayed on the start page")
			}
		})
	}
}
