package desktopui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Check the menu row geometry before clicking its center.
func openOptionsAt(t *testing.T, s *Session, width, height int, dpi float32) *testWindow {
	t.Helper()
	w := newTestWindow(t, s.View, width, height)
	w.SetScale(dpi)
	w.SetWindowActive(true)
	clickQuality(t, w, "控制中心")
	row := qualityNode(t, w, ui.RoleMenuItem, "远控选项").Bounds
	checkControlRow(t, "远控选项", row, width, height)
	clickMediaRect(w, row)
	w.Frame()
	if !s.qualityOpen || s.menuOpen || s.inputArmed {
		t.Fatal("options did not open locally")
	}
	return w
}

func TestRemoteOptionsLiveOverview(t *testing.T) {
	s := fixtureQualitySession()
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	s.QualityAutomatic, s.HostMaxFPS = true, 240
	s.QualityAutoReason = "本机 165 Hz / 对端 144 Hz · 按网络自动选档"
	s.OnAutomaticQuality = func(string) bool { t.Fatal("opening a tab sent a request"); return false }
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("preview changed settings") }
	w := openOptionsAt(t, s, 864, 576, 1.25)
	if !w.HasText("自动推荐") && !w.HasText("画质模式：自动推荐") {
		t.Fatal("missing automatic summary")
	}
	workspacePreview(t, "OGV_OPTIONS_OVERVIEW", w.Image())
	clickQuality(t, w, "画质")
	workspacePreview(t, "OGV_OPTIONS_PICTURE", w.Image())
	w.Resize(465, 292)
	w.Frame()
	workspacePreview(t, "OGV_OPTIONS_NARROW", w.Image())
	clickQuality(t, w, "鼠标")
	workspacePreview(t, "OGV_OPTIONS_MOUSE", w.Image())
	clickQuality(t, w, "取消")
	if s.qualityOpen || !s.QualityAutomatic {
		t.Fatal("preview changed automatic mode")
	}
}

func TestRemoteOptionsClientSizes(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		dpi           float32
	}{{465, 292, 1}, {480, 300, 1.25}, {540, 340, 1.5}, {800, 450, 2}, {1280, 720, 1}, {1920, 1080, 1.5}} {
		t.Run(fmt.Sprintf("%dx%d", tc.width, tc.height), func(t *testing.T) {
			s := fixtureQualitySession()
			s.QualityAutomatic = true
			s.QualityDesiredKbps, s.QualityDesiredFPS = 8000, 60
			s.QualityAutoReason = strings.Repeat("中转上限 8 Mbps，按网络自动选择。", 20)
			s.QualityNotice = strings.Repeat("正在等待对方确认。", 30)
			s.OnAutomaticQuality = func(string) bool { t.Fatal("unexpected auto request"); return false }
			s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("unexpected manual request") }
			s.OnCaptureMouse = func(bool) bool { t.Fatal("captured while editing"); return false }
			s.OnDisconnect = func() { t.Fatal("unexpected disconnect") }
			s.OnSendCtrlAltDel = func() {}
			s.OnSetPrivacy = func(on bool) { s.PrivacyOn = on }
			s.Displays = []string{s.DisplayName, "副屏"}
			s.OnSelectDisplay = func(int) { t.Fatal("changed display") }
			s.OnSwitchDisplay = func() { t.Fatal("changed display") }
			w := openOptionsAt(t, s, tc.width, tc.height, tc.dpi)
			// Bounds are clipped by MyGo. Merely finding a label doesn't
			// establish that the button, or even its caption, can be seen.
			visible := func(role ui.AccessRole, name string, minW, minH float32) ui.Rect {
				t.Helper()
				r := qualityNode(t, w, role, name).Bounds
				if r.W < minW || r.H < minH || r.X < 0 || r.Y < 0 ||
					r.X+r.W > float32(tc.width) || r.Y+r.H > float32(tc.height) {
					t.Fatalf("clipped %q: %+v", name, r)
				}
				return r
			}
			scroll := func(delta float32, footer string) {
				t.Helper()
				before := visible(ui.RoleButton, footer, 70, 31)
				body := visible(ui.RoleScroll, "", 380, 80)
				w.Scroll(body.Center(), 0, delta)
				if visible(ui.RoleButton, footer, 70, 31) != before || body.Y+body.H >= before.Y {
					t.Fatal("scrolling obscured the footer")
				}
			}
			var edge float32
			tab := func(label string) {
				t.Helper()
				r := visible(ui.RoleTab, label, 46, 29)
				if r.X < edge {
					t.Fatalf("%q overlaps the preceding tab", label)
				}
				edge = r.X + r.W
				clickMediaRect(w, r)
				w.Frame()
				if !qualityNode(t, w, ui.RoleTab, label).Selected {
					t.Fatalf("tab %q not activated", label)
				}
			}
			modes := func(names []string) {
				t.Helper()
				for _, name := range names {
					visible(ui.RoleRadio, name, 88, 25)
					clickQuality(t, w, name)
					if !qualityNode(t, w, ui.RoleRadio, name).Checked {
						t.Fatalf("mode %s not selected", name)
					}
				}
			}
			tab("概览")
			visible(ui.RoleText, s.QualityAutoReason, 360, 16)
			scroll(5000, "关闭选项")
			visible(ui.RoleText, s.QualityNotice, 360, 16)

			tab("画质")
			visible(ui.RoleButton, "自动", 37, 27)
			visible(ui.RoleButton, "手动", 37, 27)
			for _, tier := range sessionQualityModes {
				detail := tier.chipDetail()
				r := visible(ui.RoleButton, tier.label+" "+detail, 96, 39)
				if cap, ok := w.Find(detail); !ok || cap.H < 11 || cap.X < r.X || cap.X+cap.W > r.X+r.W || cap.Y+cap.H > r.Y+r.H {
					t.Fatalf("clipped %q: %+v in %+v", detail, cap, r)
				}
			}
			if !qualityNode(t, w, ui.RoleButton, "自动").Checked || qualityNode(t, w, ui.RoleButton, "高清 8 Mbps · 60 fps").Checked {
				t.Fatal("automatic recommendation shown as a manual preset")
			}
			field := visible(ui.RoleTextField, qualityInputLabel, 99, 29)
			scroll(field.Y+field.H-qualityNode(t, w, ui.RoleScroll, "").Bounds.Y, "应用")
			for _, rate := range sessionFrameRates {
				visible(ui.RoleButton, rate.label, 72, 27)
			}
			for _, color := range sessionColors {
				visible(ui.RoleButton, color.label+" · "+color.detail, 65, 27)
			}
			clickQuality(t, w, "90 fps")
			clickQuality(t, w, "HDR · 10 位")
			if s.qualityDraftFPS != 90 || s.qualityDraftColor != 2 || qualityNode(t, w, ui.RoleButton, "应用").Disabled {
				t.Fatal("scrolled picture controls didn't stage a manual change")
			}
			scroll(-5000, "应用")
			clickQuality(t, w, "自动")
			if !qualityNode(t, w, ui.RoleButton, "自动").Checked || !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
				t.Fatal("returning to the active automatic mode left a pending request")
			}
			scroll(5000, "应用")
			visible(ui.RoleText, s.QualityNotice, 360, 16)

			tab("鼠标")
			modes(mousePolicies)
			scroll(5000, "取消")
			visible(ui.RoleButton, "发送 Ctrl+Alt+Del", 115, 27)
			tab("显示")
			modes(sessionScaleLabels)
			clickQuality(t, w, "显示网络状态")
			clickQuality(t, w, "窗口模式显示标题栏")
			if s.ControlBarVisible() || !qualityNode(t, w, ui.RoleTab, "显示").Selected {
				t.Fatal("hiding the title bar interrupted the options dialog")
			}
			clickQuality(t, w, "窗口模式显示标题栏")
			tab("隐私")
			clickQuality(t, w, "隐私黑屏")
			tab("会话")
			visible(ui.RoleButton, "断开连接", 380, 31)
			visible(ui.RoleButton, "连接信息与诊断", 100, 31)
			if !s.ShowStats || !s.PrivacyOn || !s.QualityAutomatic || !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
				t.Fatal("switch caption failed or local changes staged a manual request")
			}
			w.Key(0, ui.KeyHome)
			w.Key(0, ui.KeyRight)
			if !qualityNode(t, w, ui.RoleTab, "画质").Selected {
				t.Fatal("keyboard navigation lost the active tab")
			}
			visible(ui.RoleText, s.QualityNotice, 360, 16)
			clickQuality(t, w, "取消")
			if s.qualityOpen || s.inputArmed {
				t.Fatal("cancel didn't dismiss locally")
			}
		})
	}
}

func TestRemoteOptionsClipboardSync(t *testing.T) {
	s := fixtureQualitySession()
	w := openOptionsAt(t, s, 465, 292, 1.5)
	clickQuality(t, w, "鼠标")
	check := func(checked, disabled bool, hint string) {
		t.Helper()
		w.refresh()
		sw := qualityNode(t, w, ui.RoleSwitch, "剪贴板同步")
		if sw.Offscreen || sw.Checked != checked || sw.Disabled != disabled || !strings.Contains(sw.Description, hint) {
			t.Fatalf("clipboard switch: %+v, want %q", sw, hint)
		}
		note := qualityNode(t, w, ui.RoleText, sw.Description).Bounds
		if note.H < 11 || note.Y < sw.Bounds.Y+sw.Bounds.H {
			t.Fatalf("clipped hint: %+v below %+v", note, sw.Bounds)
		}
		if disabled {
			clickMediaRect(w, sw.Bounds)
		}
	}
	check(false, true, "未开放或受限")
	var calls []bool
	s.OnClipboardSync = func(on bool) { calls = append(calls, on) }
	s.ClipboardSyncOn = true
	check(true, false, "仅本次会话")
	s.ClipboardLimit, s.ClipboardOverLimit = 8192, true
	check(true, false, "超过 8 KiB，未同步；粘贴可能仍是旧内容")
	clickQuality(t, w, "剪贴板同步")
	if s.ClipboardOverLimit {
		t.Fatal("the old copy survived disabling sync")
	}
	s.ClipboardLimit = 0
	check(false, false, "仅本次会话")
	clickQuality(t, w, "剪贴板同步")
	check(true, false, "双向同步新复制的文本")
	s.ClipboardLimit = 8192
	check(true, false, "8 KiB")
	s.ClipboardLimit = 1 << 20
	check(true, false, "1 MiB")
	s.ClipboardOverLimit = true
	check(true, false, "超过 1 MiB，未同步")
	s.ViewOnly = true
	check(false, true, "观看模式")
	s.Ended = true
	check(false, true, "会话已结束")
	if len(calls) != 2 || calls[0] || !calls[1] || s.qualityDraftEdited {
		t.Fatalf("unexpected sync changes: %v, picture edited: %t", calls, s.qualityDraftEdited)
	}
}

func TestClipboardWarningStaysInTitle(t *testing.T) {
	s := fixtureQualitySession()
	s.OnClipboardSync = func(bool) {}
	s.ClipboardSyncOn, s.ClipboardOverLimit, s.ClipboardLimit = true, true, 8192
	s.PeerName, s.Stats.Duration = strings.Repeat("工作站", 10), "100:58:59"
	s.Displays = []string{s.DisplayName, "副屏", "投影仪"}
	s.OnSelectDisplay, s.OnAppWindows = func(int) {}, func() {}
	w := newTestWindow(t, s.View, 784, 462)
	w.SetScale(1.5)
	for _, width := range []int{280, 320, 465, 568, 640, 641, 680, 720, 784} {
		w.Resize(float32(width), 360)
		w.Frame()
		var warning string
		for _, text := range w.Texts() {
			if strings.Contains(text, "未同步") {
				warning = text
			}
		}
		if warning == "" || width >= 640 && !w.HasText(s.Stats.Duration) {
			t.Fatalf("width %d: missing warning or duration", width)
		}
		var edge float32
		for _, label := range []string{"独立窗口", "连接信息", warning, "控制中心", "最小化", "最大化", "关闭"} {
			r, ok := w.Find(label)
			if !ok || r.X < edge-1 || r.X+r.W > float32(width)+1 || r.W < 23 || r.Y < -1 || r.Y+r.H > SessionTitleBarHeight+1 {
				t.Fatalf("width %d: clipped or overlapping %q: %+v after %.1f", width, label, r, edge)
			}
			edge = r.X + r.W
		}
	}
	s.controlBarHidden = true
	w.refresh()
	if strings.Contains(strings.Join(w.Texts(), " "), "未同步") {
		t.Fatal("clipboard warning escaped the hidden title")
	}
}

func TestRemoteOptionsManualDraftRefresh(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic = true
	s.OnAutomaticQuality = func(string) bool { t.Fatal("unexpected auto request"); return false }
	var sent [][3]int32
	s.OnQualitySettings = func(k, fps int32, color uint32) { sent = append(sent, [3]int32{k, fps, int32(color)}) }
	w := openOptionsAt(t, s, 465, 292, 1.5)
	clickQuality(t, w, "画质")
	clickQuality(t, w, "超清 14 Mbps · 60 fps")
	typeQuality(t, w, "20.12")
	for _, busy := range []bool{true, false} {
		s.QualityBusy = busy
		s.QualityDesiredKbps, s.QualityDesiredFPS = 4000, 30
		s.QualityAppliedKbps, s.QualityColor = 3200, 2
		s.QualityNotice = strings.Repeat("画质调整反馈。", 100)
		w.refresh()
		field := qualityNode(t, w, ui.RoleTextField, qualityInputLabel)
		if !field.Focused || field.Disabled || field.Bounds.H < 29 || field.Value != s.qualityMbps ||
			!qualityNode(t, w, ui.RoleButton, "手动").Checked || qualityNode(t, w, ui.RoleButton, "应用").Disabled != busy {
			t.Fatalf("refresh interrupted editor (busy=%v): %+v", busy, field)
		}
		if busy {
			w.Type("5")
		}
	}
	clickQuality(t, w, "鼠标")
	s.QualityAutomatic = false
	w.refresh()
	clickQuality(t, w, "画质")
	if !qualityNode(t, w, ui.RoleButton, "手动").Checked || len(sent) != 0 {
		t.Fatal("refresh replaced or sent the manual draft")
	}
	clickQuality(t, w, "应用")
	if s.qualityOpen || len(sent) != 1 || sent[0] != [3]int32{20125, 60, 0} {
		t.Fatalf("manual draft sent %v", sent)
	}
}

func TestRemoteOptionsAutomaticDraftRefresh(t *testing.T) {
	s := fixtureQualitySession()
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("unexpected manual request") }
	var calls int
	s.OnAutomaticQuality = func(policy string) bool {
		if policy != "Balanced" {
			t.Fatalf("policy %q", policy)
		}
		calls++
		return calls == 2
	}
	w := openOptionsAt(t, s, 480, 300, 1.25)
	clickQuality(t, w, "画质")
	typeQuality(t, w, "201")
	clickQuality(t, w, "自动")
	clickQuality(t, w, "显示")
	s.QualityDesiredKbps = 6000
	s.QualityBusy = true
	w.refresh()
	clickQuality(t, w, "画质")
	if calls != 0 || s.QualityAutomatic || !qualityNode(t, w, ui.RoleButton, "自动").Checked ||
		!qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("automatic choice was sent, lost or applicable while busy")
	}
	s.QualityBusy = false
	s.ViewOnly = true
	w.refresh()
	if !qualityNode(t, w, ui.RoleButton, "应用").Disabled || !qualityNode(t, w, ui.RoleButton, "自动").Disabled {
		t.Fatal("watch-only session offered an automatic request")
	}
	s.ViewOnly, s.QualitySettings = false, false
	w.refresh()
	if !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("legacy session could send the pending automatic choice")
	}
	s.QualitySettings = true
	w.refresh()
	if qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Invalid || qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("invalid manual Mbps interferes with automatic mode")
	}
	clickQuality(t, w, "应用")
	if calls != 1 || !s.qualityOpen || s.QualityAutomatic || !w.HasText("恢复失败，请重试") {
		t.Fatal("rejected automatic change should leave the draft open for retry")
	}
	clickQuality(t, w, "应用")
	if calls != 2 || s.qualityOpen || s.QualityAutomatic {
		t.Fatal("successful retry should close and wait for runtime projection")
	}
}

func TestRemoteOptionsSmallContentZoom(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityNotice = strings.Repeat("中转上限已生效。", 60)
	s.OnAutomaticQuality = func(string) bool { return false }
	w := openOptionsAt(t, s, 465, 292, 1)
	for _, zoom := range []float32{1.25, 1.5, 2} {
		w.SetZoom(zoom)
		closeBtn := qualityNode(t, w, ui.RoleButton, "关闭选项").Bounds
		body := qualityNode(t, w, ui.RoleScroll, "").Bounds
		if closeBtn.H < 31*zoom || closeBtn.Y+closeBtn.H > 292 || body.H < 42*zoom {
			t.Fatalf("zoom %.2f summary=%+v close=%+v", zoom, body, closeBtn)
		}
		w.Scroll(ui.Point{X: 232, Y: 146}, 0, 5000)
		if qualityNode(t, w, ui.RoleText, s.QualityNotice).Offscreen {
			t.Fatal("cannot scroll summary to its last notice")
		}
		clickQuality(t, w, "画质")
		clickQuality(t, w, "自动")
		clickQuality(t, w, "应用")
		apply := qualityNode(t, w, ui.RoleButton, "应用").Bounds
		cancel := qualityNode(t, w, ui.RoleButton, "取消").Bounds
		retry := qualityNode(t, w, ui.RoleText, "恢复失败，请重试").Bounds
		if apply.W < 44*zoom || apply.H < 31*zoom || apply.X+apply.W > 465 || cancel.X+cancel.W >= apply.X ||
			retry.W < 87*zoom || retry.X+retry.W >= cancel.X {
			t.Fatalf("zoom %.2f feedback=%+v cancel=%+v apply=%+v", zoom, retry, cancel, apply)
		}
		clickQuality(t, w, "显示")
		// Bring the first row to the top even when the group wraps.
		w.Scroll(ui.Point{X: 232, Y: 146}, 0, -5000)
		w.Scroll(ui.Point{X: 232, Y: 146}, 0, 23*zoom)
		if r, ok := w.Find("等比填满"); !ok || r.W < 51*zoom || r.H < 16*zoom {
			t.Fatalf("zoom %.2f abbreviated display caption: %+v", zoom, r)
		}
		clickQuality(t, w, "等比填满")
		clickQuality(t, w, "概览")
	}
	clickQuality(t, w, "关闭选项")
	if s.qualityOpen || s.videoScale != sessionScaleFill {
		t.Fatal("zoomed controls not operable")
	}
}

func TestRemoteOptionsAutomaticPreference(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic, s.AdaptationPolicy = true, "Balanced"
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("preference opened the encoder") }
	var calls []string
	s.OnAutomaticQuality = func(policy string) bool {
		calls = append(calls, policy)
		return len(calls) != 1
	}
	w := openOptionsAt(t, s, 480, 300, 1.25)
	clickQuality(t, w, "均衡")
	if len(calls) != 0 {
		t.Fatal("reselected active preference")
	}
	clickQuality(t, w, "帧率优先")
	if !w.HasText("偏好未更新，请重试") || !qualityNode(t, w, ui.RoleRadio, "均衡").Checked {
		t.Fatal("showed a rejected preference as active")
	}
	clickQuality(t, w, "帧率优先")
	s.AdaptationPolicy = "FrameRate"
	w.refresh()
	if w.HasText("偏好未更新，请重试") || !qualityNode(t, w, ui.RoleRadio, "帧率优先").Checked || !s.qualityOpen || !s.QualityAutomatic || strings.Join(calls, ",") != "FrameRate,FrameRate" {
		t.Fatal("lost selected policy or dialog", calls)
	}
	clickQuality(t, w, "画质")
	clickQuality(t, w, "超清 14 Mbps · 60 fps")
	clickQuality(t, w, "概览")
	if !w.HasText("手动画质尚未应用") {
		t.Fatal("hidden manual draft")
	}
	clickQuality(t, w, "画质优先")
	if len(calls) != 2 || !s.qualityDraftEdited {
		t.Fatal("manual edit overwritten")
	}
	clickQuality(t, w, "关闭选项")
	s.ViewOnly = true
	clickSessionOptions(t, w)
	absentControl(t, w, ui.RoleRadio, "帧率优先")
}
