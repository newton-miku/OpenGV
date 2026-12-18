package desktopui

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

var streamPreviewDir = flag.String("quality-preview-dir", "", "write two new synthetic stream settings PNGs (never overwrite)")

func TestStreamQualityExactDecimalMbps(t *testing.T) {
	for text, want := range map[string]int32{"1": 1000, "1.001": 1001, " 12.5 ": 12500, "16.250": 16250, "199.999": 199999, "200.000": 200000} {
		kbps, ok := sessionQualityKbps(text)
		round, again := sessionQualityKbps(sessionMbpsText(kbps))
		if !ok || kbps != want || !again || round != want {
			t.Fatalf("%q -> %d (%t), round-trip %d (%t); want %d", text, kbps, ok, round, again, want)
		}
	}
	for _, text := range []string{"", ".", ".99", "12.", "0.999", "0.9999", "200.001", "200.0001", "1.2345", "-1", "+12", "1e2", "0x1p4", "NaN", "Inf", "1,2", "１２", "9999999999999999999"} {
		if kbps, ok := sessionQualityKbps(text); ok || kbps != 0 {
			t.Fatalf("invalid Mbps %q produced (%d,%t)", text, kbps, ok)
		}
	}
}

func qualityNode(t *testing.T, w *testWindow, role ui.AccessRole, label string) ui.AccessInfo {
	t.Helper()
	n, ok := w.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing %v %q", role, label)
	}
	return n
}

func clickQuality(t *testing.T, w *testWindow, label string) {
	t.Helper()
	if err := w.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
	w.Frame()
}

func typeQuality(t *testing.T, w *testWindow, value string) {
	t.Helper()
	n := qualityNode(t, w, ui.RoleTextField, qualityInputLabel)
	if n.Disabled || n.ReadOnly || n.Offscreen {
		t.Fatalf("non-editable quality field: %+v", n)
	}
	clickMediaRect(w, n.Bounds)
	w.Key(ui.Ctrl, ui.KeyA)
	w.Key(0, ui.KeyBackspace)
	w.Type(value)
	w.Frame()
	if got := qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value; got != value {
		t.Fatalf("edited value = %q, want %q", got, value)
	}
}

func TestStreamQualityLocalApplyAndRetry(t *testing.T) {
	a := &App{Settings: Settings{Quality: 2, Fps: 30}}
	a.OnSettingsChange = func() { t.Fatal("explicit quality went through legacy settings") }
	var calls [][2]int32
	fail := true
	a.OnStreamQuality = func(kbps, fps int32) error {
		calls = append(calls, [2]int32{kbps, fps})
		if fail {
			return errors.New("模拟写入失败")
		}
		return nil
	}
	w := advancedSettingsWindow(t, a, 920, 800, 1)
	w.Frame()
	if v := qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value; v != "8" || len(calls) != 0 || a.Settings.QualityKbps != 0 {
		t.Fatalf("render altered legacy default: draft=%q saved=%d calls=%v", v, a.Settings.QualityKbps, calls)
	}
	clickQuality(t, w, "90 FPS")
	typeQuality(t, w, "200.0001")
	if !qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Invalid || !qualityNode(t, w, ui.RoleButton, streamApplyLabel).Disabled || !w.HasText(qualityInputError) {
		t.Fatal("invalid Mbps did not show an error and disable Apply")
	}
	a.applyStreamQuality()
	typeQuality(t, w, "18.125")
	if len(calls) != 0 || a.Settings.Fps != 30 || a.Settings.QualityKbps != 0 {
		t.Fatal("editing applied a preference")
	}
	clickQuality(t, w, streamApplyLabel)
	if len(calls) != 1 || calls[0] != [2]int32{18125, 90} || !w.HasText("模拟写入失败") || a.Settings.QualityKbps != 0 || a.Settings.Fps != 30 {
		t.Fatalf("failed commit not kept staged: calls=%v settings=%+v", calls, a.Settings)
	}
	fail = false
	clickQuality(t, w, streamApplyLabel)
	a.applyStreamQuality() // Redundant explicit action does not write again.
	if len(calls) != 2 || calls[1] != calls[0] || a.Settings.QualityKbps != 18125 || a.Settings.Fps != 90 || !qualityNode(t, w, ui.RoleButton, streamApplyLabel).Disabled {
		t.Fatalf("retry did not commit exactly once: calls=%v settings=%+v", calls, a.Settings)
	}
	clickQuality(t, w, "流畅 4M")
	clickQuality(t, w, "144 FPS")
	if a.Settings.Quality != 2 || len(calls) != 2 {
		t.Fatal("preset bypassed explicit Apply")
	}
	clickQuality(t, w, streamApplyLabel)
	if len(calls) != 3 || calls[2] != [2]int32{4000, 144} || a.Settings.Quality != 3 {
		t.Fatalf("preset did not preserve the legacy preset index: %v %+v", calls, a.Settings)
	}
}

func TestStreamQualityPreferenceHydration(t *testing.T) {
	a := &App{Settings: Settings{Quality: 1, Fps: 60}, OnStreamQuality: func(int32, int32) error { t.Fatal("load wrote preferences"); return nil }}
	for _, pair := range [][2]int32{{0, 0}, {500, 90}, {8000, 0}, {8000, 59}} {
		a.SetStreamQuality(pair[0], pair[1])
	}
	if a.Settings.Quality != 1 || a.Settings.QualityKbps != 0 || a.Settings.Fps != 60 {
		t.Fatalf("invalid hydration changed defaults: %+v", a.Settings)
	}
	a.SetStreamQuality(14375, 144)
	w := advancedSettingsWindow(t, a, 920, 800, 1)
	if qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value != "14.375" || !qualityNode(t, w, ui.RoleButton, streamApplyLabel).Disabled {
		t.Fatal("saved pair not reflected in field and Apply")
	}
	typeQuality(t, w, "22")
	w.Key(ui.Shift, ui.KeyLeft)
	a.SetStreamQuality(14375, 144)
	w.refresh()
	if n := qualityNode(t, w, ui.RoleTextField, qualityInputLabel); n.Value != "22" || !n.Focused {
		t.Fatalf("refresh of the same saved pair erased a user's draft or focus: %+v", n)
	}
	w.Type("3")
	if a.streamDraft.mbps != "23" || a.Settings.QualityKbps != 14375 {
		t.Fatalf("refresh lost the Mbps selection or committed the draft: draft=%q saved=%d", a.streamDraft.mbps, a.Settings.QualityKbps)
	}
}

func TestStreamQualityExplicitFollowHost(t *testing.T) {
	a := &App{Settings: Settings{Quality: 2, Fps: 30}}
	a.OnStreamQuality = func(int32, int32) error { t.Fatal("reset saved a new quality pair"); return nil }
	a.OnSettingsChange = func() { t.Fatal("reset invoked legacy settings") }
	var clears int
	fail := true
	a.OnFollowHostQuality = func() error {
		clears++
		if fail {
			return errors.New("模拟删除失败")
		}
		return nil
	}
	w := advancedSettingsWindow(t, a, 920, 800, 1)
	a.followHostQuality()
	if _, ok := w.AccessByRole(ui.RoleButton, streamFollowLabel); ok || clears != 0 {
		t.Fatal("offered or ran reset without a saved preference")
	}
	a.SetStreamQuality(30000, 144)
	w.refresh()
	typeQuality(t, w, "18.25")
	clickQuality(t, w, "90 FPS")
	if clears != 0 {
		t.Fatal("reset without an explicit click")
	}
	clickQuality(t, w, streamFollowLabel)
	if clears != 1 || a.Settings.QualityKbps != 30000 || a.Settings.Fps != 144 || a.Settings.Quality != 0 ||
		qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value != "18.25" || a.streamDraft.fps != 90 || !w.HasText("模拟删除失败") {
		t.Fatalf("failed reset changed saved/draft settings: clears=%d stored=%+v draft=%+v", clears, a.Settings, a.streamDraft)
	}
	fail = false
	clickQuality(t, w, streamFollowLabel)
	a.followHostQuality()
	if clears != 2 || a.Settings.QualityKbps != 0 || a.Settings.Quality != 2 || a.Settings.Fps != 30 || a.streamDraft.fps != 30 ||
		qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value != "8" || !w.HasText("已恢复自动推荐，下次控制时生效") {
		t.Fatalf("follow-host did not restore the original legacy baseline: clears=%d stored=%+v draft=%+v", clears, a.Settings, a.streamDraft)
	}
	if _, ok := w.AccessByRole(ui.RoleButton, streamFollowLabel); ok {
		t.Fatal("reset still shown after clearing the preference")
	}
	a.SetStreamQuality(14200, 60)
	a.OnFollowHostQuality = nil
	w.refresh()
	if !qualityNode(t, w, ui.RoleButton, streamFollowLabel).Disabled {
		t.Fatal("unbound reset appeared actionable")
	}
}

func fixtureQualitySession() *Session {
	return &Session{PeerName: "合成设备", DisplayName: "合成屏幕", Status: "离屏预览", Preview: true,
		Conn:           SessionConnection{Transport: "演示中转", PathEvidence: "合成路由"},
		Stats:          SessionStats{Bitrate: "6.2 Mbps", FPS: "41.7 fps"},
		QualityControl: true, QualitySettings: true, QualityKbps: 8000, QualityAppliedKbps: 8000, QualityAppliedFPS: 60,
		QualityDesiredKbps: 18750, QualityDesiredFPS: 144, RelayMaxKbps: 8000,
		OnQuality: func(int32) {}, OnQualitySettings: func(int32, int32, uint32) {},
	}
}

func clickSessionOptions(t *testing.T, w *testWindow) {
	t.Helper()
	clickQuality(t, w, "控制中心")
	if err := w.chooseMenuItem("远控选项"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
}

func clickAdvancedOptions(t *testing.T, w *testWindow) {
	t.Helper()
	clickSessionOptions(t, w)
	clickQuality(t, w, "高级设置")
}

func openQualityWindow(t *testing.T, s *Session, width, height int, scale float32) *testWindow {
	t.Helper()
	w := newTestWindow(t, s.View, width, height)
	w.SetScale(scale)
	clickAdvancedOptions(t, w)
	return w
}

func TestStreamQualitySessionDraftTelemetryAndMenu(t *testing.T) {
	s := fixtureQualitySession()
	var calls [][3]int32
	s.OnQuality = func(int32) { t.Fatal("V2 picture edit degraded to V1") }
	s.OnQualitySettings = func(k, f int32, c uint32) { calls = append(calls, [3]int32{k, f, int32(c)}) }
	w := openQualityWindow(t, s, 920, 700, 1)
	for _, text := range []string{"期望设置：18.75 Mbps · 144 FPS", "编码目标：8 Mbps · 60 FPS", "实测接收：6.2 Mbps · 解码 41.7 fps", "中转受限 · 服务器上限：8 Mbps"} {
		if !w.HasText(text) {
			t.Fatalf("missing distinct reading: %q", text)
		}
	}
	var applies int
	for _, n := range w.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == "应用" {
			applies++
		}
	}
	if applies != 1 || qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Value != "18.75" {
		t.Fatalf("overlay count %d or staged target replaced request", applies)
	}
	typeQuality(t, w, "12.345")
	clickQuality(t, w, "90 fps")
	clickQuality(t, w, "取消")
	if len(calls) != 0 || s.qualityOpen {
		t.Fatal("cancel dispatched or left overlay open")
	}
	clickQuality(t, w, "控制中心")
	if err := w.chooseMenuItem("画质", "帧率", "90 fps"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(calls) != 1 || calls[0] != [3]int32{18750, 90, 0} {
		t.Fatalf("FPS-only menu edit solidified clamped encoder target: %v", calls)
	}
	clickAdvancedOptions(t, w)
	typeQuality(t, w, "12.345")
	clickQuality(t, w, "跟随被控端")
	clickQuality(t, w, "应用")
	if len(calls) != 2 || calls[1] != [3]int32{12345, 0, 0} || s.QualityAppliedKbps != 8000 || s.QualityAppliedFPS != 60 {
		t.Fatalf("wrong payload or optimistic targets: %v", calls)
	}
	s.RelayMaxKbps = 0
	s.QualityDesiredFPS = 0
	clickAdvancedOptions(t, w)
	if w.HasText("中转受限") || !w.HasText("期望设置：18.75 Mbps · 跟随被控端") || !w.HasText("编码目标：8 Mbps · 60 FPS") {
		t.Fatal("assumed an unknown cap or conflated follow with encoder FPS")
	}
	s.Ended = true
	w.refresh()
	if w.HasText("6.2 Mbps") || w.HasText("编码目标：8 Mbps") {
		t.Fatal("ended session presented stale live measurements/target")
	}
}

func TestStreamQualityLocalOptionsPreserveAutomaticMode(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic = true
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("an unedited draft was sent") }
	w := openQualityWindow(t, s, 920, 700, 1)
	if !w.HasText("退出自动推荐") {
		t.Fatal("manual mode transition not explained")
	}
	s.setStatsVisible(!s.ShowStats)
	s.QualityDesiredKbps = 24000 // adaptive recommendation changed behind the dialog
	w.refresh()
	if !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("local adjustment would disable automatic quality")
	}
	s.applyOptionsPanel()
	clickQuality(t, w, "高清 8M")
	if qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("explicit picture choice ignored")
	}
	clickQuality(t, w, "取消")
	clickAdvancedOptions(t, w)
	if !qualityNode(t, w, ui.RoleButton, "应用").Disabled || s.qualityMbps != "24" {
		t.Fatal("reopening retained an edited flag or stale recommendation")
	}
}

func TestStreamQualityHighRefreshTiers(t *testing.T) {
	s := fixtureQualitySession()
	s.HostWidth, s.HostHeight = 3840, 2160
	s.HostMaxFPS, s.HostDisplayHz = 165, 164
	var requests [][2]int32
	s.OnQualitySettings = func(k, f int32, _ uint32) { requests = append(requests, [2]int32{k, f}) }
	w := openQualityWindow(t, s, 920, 700, 1.25)
	clickQuality(t, w, "4K144 60.48 Mbps · 144 fps")
	workspacePreview(t, "OGV_UHD_PREVIEW", w.Image())
	if len(requests) != 0 || s.qualityDraftFPS != 144 || s.qualityMbps != "60.48" {
		t.Fatalf("4K144 draft %q/%d, premature requests %v", s.qualityMbps, s.qualityDraftFPS, requests)
	}
	clickQuality(t, w, "应用")
	if len(requests) != 1 || requests[0] != [2]int32{60480, 144} {
		t.Fatalf("4K144: %v", requests)
	}
	clickAdvancedOptions(t, w)
	clickQuality(t, w, "165 fps")
	clickQuality(t, w, "应用")
	if len(requests) != 2 || requests[1] != [2]int32{18750, 165} {
		t.Fatalf("165 fps: %v", requests)
	}
	s.HostMaxFPS, s.HostDisplayHz = 164, 165
	clickAdvancedOptions(t, w)
	if !qualityNode(t, w, ui.RoleButton, "165 fps").Disabled {
		t.Fatal("exceeded hard cap")
	}
}

func TestStreamQualitySessionCapabilities(t *testing.T) {
	for _, blocked := range []string{"view", "ended", "pending", "no negotiation", "no callbacks"} {
		t.Run(blocked, func(t *testing.T) {
			s := fixtureQualitySession()
			s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("blocked V2 request") }
			s.OnQuality = func(int32) { t.Fatal("blocked V1 request") }
			switch blocked {
			case "view":
				s.ViewOnly = true
			case "ended":
				s.Ended = true
			case "pending":
				s.QualityBusy = true
			case "no negotiation":
				s.QualityControl = false // Even a bound V2 hook grants no capability.
			case "no callbacks":
				s.OnQuality, s.OnQualitySettings = nil, nil
			}
			w := openQualityWindow(t, s, 760, 680, 1)
			field := qualityNode(t, w, ui.RoleTextField, qualityInputLabel)
			// MyGo suppresses editor-specific read-only flags on disabled controls.
			// Check the effective access state and a real pointer/keyboard attempt.
			if !field.Disabled || field.Focusable {
				t.Fatalf("blocked field is enabled or focusable: %+v", field)
			}
			before := s.qualityMbps
			clickMediaRect(w, field.Bounds)
			w.Type("123")
			w.Frame()
			if s.qualityMbps != before {
				t.Fatal("blocked custom field accepted typing")
			}
			for _, b := range []string{"应用", "流畅 4M", "30 fps", "60 fps", "90 fps", "144 fps", "跟随被控端"} {
				if !qualityNode(t, w, ui.RoleButton, b).Disabled {
					t.Fatalf("blocked button enabled: %q", b)
				}
			}
			s.applyOptionsPanel() // Dispatch rechecks capability even after render.
			if !s.qualityOpen {
				t.Fatal("blocked apply closed the dialog")
			}
		})
	}
	s := fixtureQualitySession()
	s.QualitySettings = false
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("V1 dispatched unnegotiated V2") }
	var rates []int32
	s.OnQuality = func(rate int32) { rates = append(rates, rate) }
	w := openQualityWindow(t, s, 760, 680, 1)
	if !w.HasText("旧版被控端仅支持码率") || !qualityNode(t, w, ui.RoleButton, "144 fps").Disabled {
		t.Fatal("legacy-only constraints not shown")
	}
	typeQuality(t, w, "12.5")
	s.ViewOnly = true // Revoke after field is staged but before the next frame.
	s.applyOptionsPanel()
	if len(rates) != 0 {
		t.Fatal("late permission revocation bypassed")
	}
	s.ViewOnly = false
	w.refresh()
	clickQuality(t, w, "应用")
	if len(rates) != 1 || rates[0] != 12500 || s.qualityOpen {
		t.Fatalf("old peer did not receive exactly one bitrate-only request: %v", rates)
	}
}

func assertQualityGeometry(t *testing.T, w *testWindow, width, height, left int, rateUnit, apply string, extra ...string) {
	t.Helper()
	labels := []string{"原画 30M", "超清 14M", "高清 8M", "流畅 4M", qualityInputLabel, "30 " + rateUnit, "60 " + rateUnit, "90 " + rateUnit, "144 " + rateUnit, "165 " + rateUnit, "240 " + rateUnit, apply}
	labels = append(labels, extra...)
	var seen []ui.Rect
	for _, label := range labels {
		r, ok := w.Find(label)
		if !ok || r.X < float32(left) || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > float32(width) || r.Y+r.H > float32(height) {
			t.Fatalf("widget %q outside %dx%d left=%d: %+v", label, width, height, left, r)
		}
		for _, prior := range seen {
			if r.X < prior.X+prior.W && prior.X < r.X+r.W && r.Y < prior.Y+prior.H && prior.Y < r.Y+r.H {
				t.Fatalf("widget %q overlaps another: %+v %+v", label, r, prior)
			}
		}
		seen = append(seen, r)
	}
}

func TestStreamQualityNarrowDPI(t *testing.T) {
	for _, scale := range []float32{1, 1.5} {
		t.Run(fmt.Sprintf("x%.1f", scale), func(t *testing.T) {
			a := &App{Settings: Settings{Quality: 2, Fps: 30}, OnStreamQuality: func(int32, int32) error { return nil }}
			a.OnFollowHostQuality = func() error { return nil }
			a.SetStreamQuality(12000, 90)
			w := advancedSettingsWindow(t, a, 600, 820, scale)
			assertQualityGeometry(t, w, 600, 820, 270, "FPS", streamApplyLabel, streamFollowLabel)
			if size := w.Image().Bounds().Size(); size.X != int(scale*600) || size.Y != int(scale*820) {
				t.Fatalf("home DPI image = %v", size)
			}
			session := openQualityWindow(t, fixtureQualitySession(), 360, 680, scale)
			assertQualityGeometry(t, session, 360, 680, 0, "fps", "应用")
			if size := session.Image().Bounds().Size(); size.X != int(scale*360) || size.Y != int(scale*680) {
				t.Fatalf("session DPI image = %v", size)
			}
		})
	}
}

func TestStreamQualitySyntheticPreviews(t *testing.T) {
	// No process capture, account I/O, transport, native display query or real desktop.
	a := &App{Settings: Settings{Quality: 2, Fps: 60}, MediaNote: "合成预览 · 仅展示本机设置", OnStreamQuality: func(int32, int32) error { return nil }}
	a.OnFollowHostQuality = func() error { return nil }
	a.SetStreamQuality(12500, 90)
	settings := advancedSettingsWindow(t, a, 920, 760, 1.5)
	typeQuality(t, settings, "18.75")
	clickQuality(t, settings, "144 FPS")
	s := fixtureQualitySession()
	bg := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			shade := uint8((x/80 + y/90) % 2 * 9)
			bg.SetRGBA(x, y, color.RGBA{R: 28 + uint8(32*x/640), G: 72 + uint8(82*y/360), B: 138 + shade, A: 255})
		}
	}
	s.FrameWidth, s.FrameHeight, s.Frame = 640, 360, ui.NewBitmap(bg)
	session := openQualityWindow(t, s, 900, 680, 1.5)
	if !session.HasText("演示读数（合成）") || !settings.HasText(streamApplyLabel) || !settings.HasText(streamFollowLabel) {
		t.Fatal("synthetic fixtures did not render")
	}
	if *streamPreviewDir == "" {
		return
	}
	for _, file := range []struct {
		name string
		w    *testWindow
	}{{"stream-settings.png", settings}, {"session-quality.png", session}} {
		f, err := os.OpenFile(filepath.Join(*streamPreviewDir, file.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(png.Encode(f, file.w.Image()), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionQualityQuickChoices(t *testing.T) {
	s := fixtureQualitySession()
	s.Preview = false
	var policies []string
	var pictures [][2]int32
	s.OnAutomaticQuality = func(policy string) bool {
		policies = append(policies, policy)
		return true
	}
	s.OnQualitySettings = func(kbps, fps int32, _ uint32) { pictures = append(pictures, [2]int32{kbps, fps}) }
	w := newTestWindow(t, s.View, 800, 480)
	choose := func(path ...string) {
		t.Helper()
		clickQuality(t, w, "控制中心")
		if err := w.chooseMenuItem(append([]string{"画质"}, path...)...); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	choose("自动推荐")
	if s.QualityAutomatic || s.AdaptationPolicy != "" {
		t.Fatal("UI claimed a new mode before a presenter update")
	}
	s.QualityAutomatic = true
	w.refresh()
	choose("适应策略", "帧率优先")
	s.AdaptationPolicy = "FrameRate"
	w.refresh()
	choose("适应策略", "帧率优先")
	choose("适应策略", "画质优先")
	if strings.Join(policies, ",") != "Balanced,FrameRate,Quality" || len(pictures) > 0 {
		t.Fatal(policies, pictures)
	}
	// A matching target in auto mode can still be selected explicitly.
	s.QualityDesiredKbps, s.QualityDesiredFPS = 8000, 60
	w.refresh()
	choose("高清")
	choose("帧率", "60 fps")
	if len(pictures) != 2 || pictures[0] != [2]int32{8000, 60} || pictures[1] != pictures[0] {
		t.Fatal(pictures)
	}
	s.HostDisplayHz = 60
	w.refresh()
	clickQuality(t, w, "控制中心")
	if err := w.chooseMenuItem("画质", "帧率", "144 fps"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal("unsupported refresh rate offered", err)
	}
	w.Key(0, ui.KeyEscape)
	s.QualityAutomatic = false
	for _, state := range []string{"busy", "ended", "legacy", "watching"} {
		s.QualityBusy, s.Ended, s.QualitySettings, s.ViewOnly = state == "busy", state == "ended", state != "legacy", state == "watching"
		w.refresh()
		clickQuality(t, w, "控制中心")
		if err := w.chooseMenuItem("画质", "自动推荐"); err == nil {
			t.Fatalf("auto action available when %s", state)
		}
		w.Key(0, ui.KeyEscape)
	}
	if len(policies) != 3 || len(pictures) != 2 {
		t.Fatal(policies, pictures)
	}
}
