package desktopui

import (
	"errors"
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

var firstUseGuidePNG = flag.String("first-use-guide-preview", "", "write a synthetic offscreen home page to a new PNG")

func guideFixture(t *testing.T) (*App, *[]firstUseProgress) {
	t.Helper()
	a := &App{Nav: navRemote, Devs: []Device{{Name: "示例电脑", Addr: "192.0.2.24:47000"}}}
	// Installing a callback makes any accidental live operation observable without doing it.
	a.OnConnect = func(string, string) error { t.Fatal("guide started a control session"); return nil }
	a.OnWatch = func(string, string) error { t.Fatal("guide started a watch session"); return nil }
	a.OnSetAssistance = func(bool) { t.Fatal("guide changed receiving permissions") }
	a.OnFilesUpload = func() { t.Fatal("guide uploaded a file") }
	a.OnFilesWithPassword = func(string, string) { t.Fatal("guide started a file session") }
	a.OnStreamQuality = func(int32, int32) error { t.Fatal("guide changed the actual stream"); return nil }
	a.OnFollowHostQuality = func() error { t.Fatal("guide changed the actual quality policy"); return nil }
	var writes []firstUseProgress
	a.ConfigureFirstUseGuide(0, false, false, func(step int, dismissed, seen bool) error {
		writes = append(writes, firstUseProgress{step, dismissed, seen})
		return nil
	})
	return a, &writes
}

func TestFirstUseGuidePagesAtWindowSizesAndDPI(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		scale         float32
	}{{920, 680, 1}, {920, 680, 1.25}, {920, 680, 1.5}, {920, 680, 2}, {740, 540, 1.25}, {640, 480, 1.5}} {
		t.Run(fmt.Sprintf("%dx%d@%.2f", tc.width, tc.height, tc.scale), func(t *testing.T) {
			a, writes := guideFixture(t)
			w := newTestWindow(t, a.View, tc.width, tc.height)
			w.SetScale(tc.scale)
			w.Frame()
			checkPage := func(i int, action string) {
				t.Helper()
				step := firstUseSteps[i]
				if !w.HasText(fmt.Sprintf("使用引导  %d / 3", i+1)) || !w.HasText(step.title) || !w.HasText(step.body) {
					t.Fatalf("missing teaching content on page %d: %q", i+1, w.Texts())
				}
				body, ok := w.Find(step.body)
				next := qualityNode(t, w, ui.RoleButton, action)
				skip := qualityNode(t, w, ui.RoleButton, "跳过教学")
				if !ok || body.W <= 0 || body.H <= 0 || skip.Offscreen || next.Offscreen || skip.Bounds.H < 20 || next.Bounds.H < 24 ||
					body.X < 0 || body.X+body.W > float32(tc.width)+1 || body.Y+body.H > next.Bounds.Y+1 ||
					skip.Bounds.Y+skip.Bounds.H > body.Y+1 || next.Bounds.Y+next.Bounds.H > float32(tc.height)+1 {
					t.Fatalf("overlapping or clipped page %d: skip=%+v body=%+v forward=%+v", i+1, skip.Bounds, body, next.Bounds)
				}
				if i > 0 {
					prev := qualityNode(t, w, ui.RoleButton, "上一步")
					if prev.Offscreen || prev.Bounds.W < 30 || prev.Bounds.X+prev.Bounds.W > next.Bounds.X+1 {
						t.Fatalf("page controls collide: %+v %+v", prev.Bounds, next.Bounds)
					}
				}
			}
			// Check idle before querying accessibility. On short windows MyGo
			// lays out offscreen controls for AccessByRole and queues one paint.
			if len(*writes) != 0 || w.Focused("下一步") || w.Focused("跳过教学") || w.FrameRequested() {
				t.Fatal("initial paint wrote state, grabbed focus or started background frames")
			}
			checkPage(0, "下一步")
			w.Frame()
			if w.FrameRequested() {
				t.Fatal("guide kept requesting frames after accessibility layout")
			}
			clickQuality(t, w, "下一步")
			checkPage(1, "下一步")
			clickQuality(t, w, "上一步")
			checkPage(0, "下一步")
			clickQuality(t, w, "下一步")
			clickQuality(t, w, "下一步")
			checkPage(2, "完成教学")
			clickQuality(t, w, "完成教学")
			want := []firstUseProgress{{1, false, false}, {0, false, false}, {1, false, false}, {2, false, false}, {2, true, false}}
			if !slices.Equal(*writes, want) || w.HasText("跳过教学") || !w.HasText("伙伴的设备ID") || a.Nav != navRemote || w.Clipboard() != "" {
				t.Fatalf("completion: writes=%+v nav=%d", *writes, a.Nav)
			}
		})
	}
}

func TestFirstUseGuideResumeSkipReplayAndConnect(t *testing.T) {
	a, writes := guideFixture(t)
	save := a.FirstUseGuide.save
	a.ConfigureFirstUseGuide(1, false, false, save)
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText(firstUseSteps[1].title) || len(*writes) != 0 {
		t.Fatal("did not quietly resume recorded progress")
	}
	// The real partner field and the device navigation still accept input before skip/finish.
	// The caption and field share a name: target the interactive role rather than its caption.
	clickMediaRect(w, qualityNode(t, w, ui.RoleTextField, "伙伴的设备ID").Bounds)
	w.Type("234567891")
	w.Frame()
	field := qualityNode(t, w, ui.RoleTextField, "伙伴的设备ID")
	if !field.Focused || field.Value != "234567891" || a.RemotePartnerID != field.Value || !a.FirstUseGuide.homeVisible() {
		t.Fatalf("partner field lost input: %+v", field)
	}
	a.Account.Configured, a.Account.Username = true, "fixture"
	connects := 0
	a.Account.Desktop.OnConnectID = func(id, pw string) {
		if id != a.RemotePartnerID || pw != "" {
			t.Fatal("guide modified connection input")
		}
		connects++ // No server, child process or real connection.
	}
	w.refresh()
	clickQuality(t, w, "连接")
	if connects != 1 || len(*writes) != 0 {
		t.Fatal("explicit connect did not work before touching the guide")
	}
	clickQuality(t, w, "跳过教学")
	if w.HasText("跳过教学") || !w.HasText("远控伙伴设备") || !slices.Equal(*writes, []firstUseProgress{{1, true, true}}) {
		t.Fatalf("skip did not silence both guides: %+v", *writes)
	}
	a.FirstUseAdvancedChanged(true)
	if a.qualityTipOpen {
		t.Fatal("skip-all rearmed an advanced hint")
	}
	clickQuality(t, w, "设置")
	clickQuality(t, w, "重新查看使用引导")
	if a.Nav != navRemote || !w.HasText(firstUseSteps[0].title) || len(*writes) != 1 {
		t.Fatal("explicit replay did not open the guide quietly")
	}
	clickQuality(t, w, "下一步")
	clickQuality(t, w, "下一步")
	clickQuality(t, w, "完成教学")
	if len(*writes) != 1 || a.FirstUseGuide.homeVisible() || !a.progress.qualityTipSeen || a.progress.step != 1 {
		t.Fatal("replay resurrected auto guides or mutated durable progress")
	}
}

func TestFirstUseGuideQuietDefaultsAndClampedProgress(t *testing.T) {
	a, writes := guideFixture(t)
	save := a.FirstUseGuide.save
	for _, tc := range []struct {
		step, want int
	}{{-9, 0}, {10, 2}} {
		a.ConfigureFirstUseGuide(tc.step, false, false, save)
		if a.FirstUseGuide.pageIndex() != tc.want {
			t.Fatalf("step %d not clamped", tc.step)
		}
	}
	for _, fixture := range []*App{{}, a} {
		if fixture == a {
			a.ConfigureFirstUseGuide(0, true, true, save) // old installs or skipped tutorials
		}
		w := newTestWindow(t, fixture.View, 920, 680)
		fixture.FirstUseAdvancedChanged(true)
		if w.HasText("跳过教学") || fixture.qualityTipOpen || len(*writes) != 0 {
			t.Fatal("zero or returning user was interrupted")
		}
		fixture.ReplayFirstUseGuide()
		w.refresh()
		if !w.HasText(firstUseSteps[0].title) {
			t.Fatal("explicit replay should also work with no writable store")
		}
		clickQuality(t, w, "设置")
		clickQuality(t, w, "开始协助")
		if w.HasText("跳过教学") {
			t.Fatal("navigating away from replay made it return by itself")
		}
	}
}

func TestFirstUseGuideGivesWayToConsentAndSessions(t *testing.T) {
	a, writes := guideFixture(t)
	w := newTestWindow(t, a.View, 920, 680)
	denyCalls := 0
	r := &AssistanceRequest{Peer: "测试伙伴", Decide: func(bool) bool { denyCalls++; return true }}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Request: r})
	w.refresh()
	if w.HasText("跳过教学") || !w.HasText("远程协助请求") || denyCalls != 0 {
		t.Fatal("guide covered or answered live consent")
	}
	a.ReplayFirstUseGuide()
	a.FirstUseAdvancedChanged(true)
	a.finishGuide(0, true) // stale queued click
	if !a.assistConsentOpen || a.pendingAssistance() != r || denyCalls != 0 || len(*writes) != 0 || a.qualityTipOpen || a.replaying {
		t.Fatal("stale guide action stole consent")
	}
	s := &AssistanceSession{Peer: "测试伙伴", Disconnect: func() { t.Fatal("guide disconnected a session") }}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Session: s})
	w.refresh()
	clickQuality(t, w, "收起本机协助状态")
	if w.HasText("跳过教学") || !w.HasText("断开远控") {
		t.Fatal("guide interrupted an active receiver after its panel folded")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	a.Account.Desktop.OutgoingID = "fixture-id"
	w.refresh()
	if w.HasText("跳过教学") {
		t.Fatal("guide appeared during an outbound desktop session")
	}
	a.Account.Desktop.OutgoingID = ""
	a.LANSessionWindows = func() []LANSessionWindow {
		return []LANSessionWindow{{Address: "fixture", Show: func() error { t.Fatal("guide raised session window"); return nil }}}
	}
	w.refresh()
	if w.HasText("跳过教学") || len(*writes) != 0 {
		t.Fatal("guide appeared or recorded progress over a LAN session")
	}
	a.LANSessionWindows = nil
	w.refresh()
	if !w.HasText(firstUseSteps[0].title) {
		t.Fatal("idle home lost the unfinished guide")
	}
}

func TestFirstUseGuideSaveFailureIsNonblocking(t *testing.T) {
	a, _ := guideFixture(t)
	fail := true
	writes := 0
	a.ConfigureFirstUseGuide(0, false, false, func(int, bool, bool) error {
		writes++
		if fail {
			return errors.New("fixture-write-error: private path")
		}
		return nil
	})
	w := newTestWindow(t, a.View, 920, 680)
	clickQuality(t, w, "下一步")
	if !w.HasText(firstUseSteps[1].title) || !w.HasText("教学进度未保存") || w.HasText("private path") {
		t.Fatal("write failure rolled back action, disappeared or leaked error details")
	}
	fail = false
	clickQuality(t, w, "上一步")
	if w.HasText("教学进度未保存") {
		t.Fatal("successful subsequent write did not clear the notification")
	}
	fail = true
	clickQuality(t, w, "跳过教学")
	w.Frame()
	if w.HasText("跳过教学") || !w.HasText("教学进度未保存") || !w.HasText("远控伙伴设备") || writes != 3 {
		t.Fatal("failed skip trapped user or retried on repaint")
	}
	clickQuality(t, w, "收起提示")
	w.Frame()
	if w.HasText("教学进度未保存") || w.HasText("跳过教学") || !a.progress.qualityTipSeen || writes != 3 {
		t.Fatal("dismissing notice resurrected the guide")
	}
}

func TestFirstUseQualityTipOnceOnExplicitEntry(t *testing.T) {
	a, writes := guideFixture(t)
	save := a.FirstUseGuide.save
	a.ConfigureFirstUseGuide(2, true, false, save) // completed home guide only
	w := newTestFragment(t, a.FirstUseQualityTip, 420, 180)
	w.SetScale(1.5)
	w.Frame()
	if w.HasText("知道了") || len(*writes) != 0 {
		t.Fatal("painting advanced settings consumed the hint before user opened it")
	}
	a.FirstUseAdvancedChanged(true)
	w.refresh()
	w.Frame()
	if !w.HasText("保留自动推荐") || !slices.Equal(*writes, []firstUseProgress{{2, true, true}}) {
		t.Fatalf("first advanced entry writes=%+v", *writes)
	}
	clickQuality(t, w, "知道了")
	a.FirstUseAdvancedChanged(false)
	a.FirstUseAdvancedChanged(true)
	w.refresh()
	if w.HasText("知道了") || len(*writes) != 1 {
		t.Fatal("acknowledged advanced hint replayed")
	}
}

func TestFirstUseAdvancedHintViaSettingsControls(t *testing.T) {
	for _, tc := range []struct {
		name               string
		seen, unbound, err bool
	}{{"after completion", false, false, false}, {"old or skipped", true, false, false}, {"no store", false, true, false}, {"write fails", false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := guideFixture(t)
			var writes []firstUseProgress
			save := func(step int, dismissed, seen bool) error {
				writes = append(writes, firstUseProgress{step, dismissed, seen})
				if tc.err {
					return errors.New("synthetic disk failure")
				}
				return nil
			}
			if tc.unbound {
				save = nil
			}
			a.ConfigureFirstUseGuide(2, true, tc.seen, save)
			w := newTestWindow(t, a.View, 920, 680)
			clickQuality(t, w, "设置")
			if len(writes) != 0 || w.HasText("知道了") {
				t.Fatal("opening General consumed the advanced hint")
			}
			clickQuality(t, w, "查看高级设置")
			wantTip := !tc.unbound && !tc.seen
			if w.HasText("知道了") != wantTip || w.HasText("教学进度未保存") != tc.err || w.Focused("知道了") {
				t.Fatal("advanced hint missed its intended entry, grabbed focus or hid a save problem")
			}
			if wantTip {
				if !slices.Equal(writes, []firstUseProgress{{2, true, true}}) {
					t.Fatalf("unexpected progress when entering advanced: %v", writes)
				}
				clickQuality(t, w, "知道了")
				if tc.err {
					clickQuality(t, w, "收起提示")
				}
			} else if len(writes) != 0 {
				t.Fatal("returning user unexpectedly wrote a hint")
			}
			n := len(writes)
			clickQuality(t, w, "常规")
			clickQuality(t, w, "查看高级设置")
			w.Frame()
			if len(writes) != n || w.HasText("知道了") || w.HasText("教学进度未保存") {
				t.Fatal("explicit reentry retried or interrupted the user")
			}
		})
	}
}

func TestFirstUseGuideOfflinePreview(t *testing.T) {
	if *firstUseGuidePNG == "" {
		t.Skip("no output path requested")
	}
	a, writes := guideFixture(t)
	w := newTestWindow(t, a.View, 920, 680)
	w.SetScale(1.25)
	w.Frame()
	if len(*writes) != 0 || !w.HasText("跳过教学") || !w.HasText("复制并分享") || a.RemoteAssistEnabled {
		t.Fatal("synthetic homepage preview state changed")
	}
	if err := os.MkdirAll(filepath.Dir(*firstUseGuidePNG), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*firstUseGuidePNG, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, w.Image()), f.Close()); err != nil {
		t.Fatal(err)
	}
}
