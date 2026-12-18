package desktopui

import (
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func absentControl(t *testing.T, w *testWindow, role ui.AccessRole, label string) {
	t.Helper()
	if _, exists := w.AccessByRole(role, label); exists {
		t.Fatalf("unexpected control %q (%v)", label, role)
	}
}

func TestBasicSettingsAutomaticManualAndRestore(t *testing.T) {
	a := &App{Settings: Settings{Quality: 2, Fps: 30}}
	writes, clears := 0, 0
	a.OnStreamQuality = func(int32, int32) error { writes++; return nil }
	fail := true
	a.OnFollowHostQuality = func() error {
		clears++
		if fail {
			return errors.New("模拟保存失败")
		}
		return nil
	}
	w := basicSettingsWindow(t, a, 920, 680, 1)
	if !w.HasText("自动推荐") || !w.HasText(autoQualityHint) || !w.HasText(replayGuideLabel) {
		t.Fatal("new install did not explain the default and offer a voluntary guide")
	}
	absentControl(t, w, ui.RoleButton, streamFollowLabel)
	absentControl(t, w, ui.RoleTextField, qualityInputLabel)
	for _, name := range []string{"144 FPS", stillPacingTitle, decodeTitle, displayCheckTitle} {
		if w.HasText(name) {
			t.Fatalf("advanced setting %q appeared on basic page", name)
		}
	}
	a.SetStreamQuality(12500, 90) // A previously saved pair, including a fractional Mbps value.
	w.refresh()
	if !w.HasText("手动设置") || !w.HasText("已保存 12.5 Mbps · 90 FPS") {
		t.Fatal("existing manual preference was disguised as a recommendation")
	}
	clickQuality(t, w, openAdvancedLabel)
	typeQuality(t, w, "18.125")
	clickQuality(t, w, "144 FPS")
	clickQuality(t, w, "安全")
	if !w.HasText(lanAccessLabel) || !w.HasText("允许同账号控制本设备") {
		t.Fatal("separating advanced options hid the assistance security settings")
	}
	clickQuality(t, w, "常规")
	if writes != 0 || clears != 0 || !w.HasText("已保存 12.5 Mbps · 90 FPS") || w.HasText("18.125") {
		t.Fatal("switching tabs wrote preferences or showed the unsaved draft as current")
	}
	clickQuality(t, w, "高级设置")
	input, rate := qualityNode(t, w, ui.RoleTextField, qualityInputLabel), qualityNode(t, w, ui.RoleButton, "144 FPS")
	if input.Value != "18.125" || !rate.Checked { // ButtonBase.Selected maps to the pressed state for RoleButton.
		t.Fatalf("browsing between tabs discarded a staged preference: draft=%+v input=%+v rate=%+v", a.streamDraft, input, rate)
	}
	clickQuality(t, w, "常规")
	clickQuality(t, w, streamFollowLabel)
	if clears != 1 || !w.HasText("模拟保存失败") || !w.HasText("已保存 12.5 Mbps · 90 FPS") {
		t.Fatal("failed clear did not retain manual summary and explain the failure")
	}
	fail = false
	clickQuality(t, w, streamFollowLabel)
	w.Frame()
	if clears != 2 || writes != 0 || a.Settings.QualityKbps != 0 || a.Settings.Fps != 30 || !w.HasText(autoQualityHint) {
		t.Fatalf("explicit restore cleared/wrote the wrong settings: clears=%d writes=%d settings=%+v", clears, writes, a.Settings)
	}
	absentControl(t, w, ui.RoleButton, streamFollowLabel)
}

func TestBasicSettingsUnavailableNeverClaimsAutoOrWrites(t *testing.T) {
	a := &App{Settings: Settings{Quality: 2, Fps: 30}, StreamQualityUnavailable: true}
	a.SetStreamQuality(18875, 144) // Even stale in-memory fields must not override a read failure.
	a.OnStreamQuality = func(int32, int32) error { t.Fatal("wrote unavailable preference"); return nil }
	a.OnFollowHostQuality = func() error { t.Fatal("cleared unavailable preference"); return nil }
	w := basicSettingsWindow(t, a, 600, 680, 1.5)
	check := func() {
		t.Helper()
		if !w.HasText("沿用被控端画质") || !w.HasText(hostQualityHint) || w.HasText("自动推荐") || w.HasText("18.875") {
			t.Fatal("unreadable preference was presented as a new installation or a known manual setting")
		}
		absentControl(t, w, ui.RoleTextField, qualityInputLabel)
		absentControl(t, w, ui.RoleButton, streamFollowLabel)
	}
	check()
	clickQuality(t, w, openAdvancedLabel)
	check()
	a.streamDraft.mbps = "15"
	a.applyStreamQuality()
	a.followHostQuality()
	if a.Settings.QualityKbps != 18875 || a.Settings.Fps != 144 {
		t.Fatal("stale action changed manual values after a read failure")
	}
}

func TestBasicSessionSummaryUsesEvidenceAndDisclosureOnly(t *testing.T) {
	s := &Session{PeerName: "合成设备", QualityControl: true, QualitySettings: true,
		QualityAutomatic: true, QualityAutoReason: "根据本次设备与网络选择。",
		QualityDesiredKbps: 18000, QualityDesiredFPS: 90,
		OnQualitySettings: func(int32, int32, uint32) { t.Fatal("browsing or staging sent a picture request") },
	}
	w := newTestWindow(t, s.View, 600, 680)
	clickSessionOptions(t, w)
	if !w.HasText("画质模式：自动推荐") || !w.HasText(s.QualityAutoReason) || !w.HasText("当前画质") || !w.HasText("等待对方确认或收到画面") || w.HasText("18 Mbps") || w.HasText("编码目标") {
		t.Fatal("basis, current measurement and request were conflated on the simple panel")
	}
	absentControl(t, w, ui.RoleTextField, qualityInputLabel)
	absentControl(t, w, ui.RoleButton, "应用")
	s.QualityAppliedKbps, s.QualityAppliedFPS = 7500, 60
	w.refresh()
	if !w.HasText("已确认目标：7.5 Mbps · 60 FPS（尚无接收读数）") || w.HasText("解码 60") {
		t.Fatal("lack of measurements mislabeled encoder target as received FPS")
	}
	s.Stats = SessionStats{FPS: "31.5 fps", Bitrate: "4.3 Mbps"}
	w.refresh()
	if !w.HasText("解码 31.5 fps · 接收 4.3 Mbps") || w.HasText("7.5 Mbps") {
		t.Fatal("received numbers did not replace the qualified ACK fallback")
	}
	clickQuality(t, w, "高级设置")
	typeQuality(t, w, "20.125")
	clickQuality(t, w, "144 fps")
	clickQuality(t, w, "收起高级设置")
	absentControl(t, w, ui.RoleButton, "应用")
	if !w.HasText("画质模式：自动推荐") || s.QualityDesiredKbps != 18000 {
		t.Fatal("collapsing the editor applied the draft or changed the runtime mode")
	}
	clickQuality(t, w, "高级设置")
	if qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value != "20.125" {
		t.Fatal("disclosure destroyed the uncommitted session draft")
	}
	clickQuality(t, w, "取消")
	clickSessionOptions(t, w)
	absentControl(t, w, ui.RoleTextField, qualityInputLabel)
	if s.qualityMbps != "18" {
		t.Fatal("cancelled draft was retained as the next request")
	}
	s.Stats = SessionStats{FPS: "34.0 fps"}
	s.QualityAutomatic = false
	w.refresh()
	if !w.HasText("画质模式：手动设置") || !w.HasText("解码 34.0 fps") || w.HasText("接收 0") || w.HasText(s.QualityAutoReason) {
		t.Fatal("partial measurements or manual mode yielded stale or invented readings")
	}
	s.ViewOnly = true
	w.refresh()
	if !w.HasText("画质模式：仅观看") {
		t.Fatal("watch-only mode was described as an active controller")
	}
	s.Ended = true
	w.refresh()
	if !w.HasText("会话已结束") || w.HasText("34.0 fps") || w.HasText("7.5 Mbps") {
		t.Fatal("ended window kept stale numerical evidence")
	}
}

// Export is opt-in, to these two exact new files only. Rendering is in memory;
// no native screen, remote connection, output enumeration or user profile is consulted.
func TestBasicSettingsLayoutAndPreviews(t *testing.T) {
	for _, tc := range []struct {
		w, h  int
		scale float32
	}{{560, 680, 1}, {560, 680, 1.5}, {920, 680, 1.5}} {
		t.Run(fmt.Sprintf("%dx%d@%.1f", tc.w, tc.h, tc.scale), func(t *testing.T) {
			a := &App{Settings: Settings{Quality: 2, Fps: 60, PreferHardwareDecode: true},
				OnStreamQuality:       func(int32, int32) error { t.Fatal("preview saved quality"); return nil },
				OnMediaPreferences:    func(bool, bool) error { t.Fatal("preview saved media"); return nil },
				OnCheckDisplays:       func() { t.Fatal("preview invoked a display check") },
				OnOpenDisplaySettings: func() { t.Fatal("preview opened Windows settings") },
			}
			w := basicSettingsWindow(t, a, tc.w, tc.h, tc.scale)
			for _, name := range []string{"常规", "安全", "高级设置", openAdvancedLabel, replayGuideLabel} {
				n := qualityNode(t, w, ui.RoleButton, name)
				r := n.Bounds
				if n.Offscreen || n.Disabled || r.X < 260 || r.X+r.W > float32(tc.w) || r.Y < 0 || r.Y+r.H > float32(tc.h) {
					t.Fatalf("%q not usable within the narrow content pane: %+v", name, n)
				}
			}
			save := func(name string) {
				t.Helper()
				if os.Getenv("OGV_SIMPLE_SETTINGS_PREVIEW") != "1" || tc.w != 920 {
					return
				}
				dir := filepath.Join("..", "..", "reports", "simple-experience")
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(png.Encode(f, w.Image()), f.Close()); err != nil {
					t.Fatal(err)
				}
			}
			save("basic-settings.png")
			clickQuality(t, w, openAdvancedLabel)
			if !w.HasText("手动画质") || !w.HasText("144 FPS") || !w.HasText(displayIdleHint) || a.DisplayCheck != "" {
				t.Fatal("advanced layout omitted the editor or reported a display measurement")
			}
			save("advanced-settings.png")
		})
	}
}
