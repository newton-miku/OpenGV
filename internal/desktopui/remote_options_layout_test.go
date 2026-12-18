package desktopui

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRemoteOptionsSummaryLongFeedback(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic, s.QualityBusy = true, true
	s.QualityAutoReason = strings.Repeat("3840×2160 · 中转上限 8 Mbps · 硬件编码 · 本机 144 / 对端 165 Hz；", 12)
	s.QualityNotice = strings.Repeat("正在等待本次画质调整的确认。", 15)
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("reading feedback sent a request") }
	w := newTestWindow(t, s.View, 1024, 740)
	clickSessionOptions(t, w)
	w.Resize(784, 462)
	_, current, _ := s.qualitySummary()
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		w.SetScale(scale)
		w.Frame()
		mode := qualityNode(t, w, ui.RoleText, "画质模式：自动推荐")
		value := qualityNode(t, w, ui.RoleText, current).Bounds
		reason := qualityNode(t, w, ui.RoleText, s.QualityAutoReason).Bounds
		closeBtn := qualityNode(t, w, ui.RoleButton, "关闭选项").Bounds
		if mode.Offscreen || !w.HasText("根据设备和网络") || value.H < 16 || value.Y+value.H > reason.Y ||
			reason.H < 16 || reason.Y+reason.H >= closeBtn.Y || closeBtn.H < 31 || closeBtn.Y+closeBtn.H > 462 {
			t.Fatalf("DPI %.2f: reading=%+v reason=%+v close=%+v", scale, value, reason, closeBtn)
		}
		w.Scroll(ui.Point{X: 392, Y: reason.Y + 5}, 0, 5000)
		w.Frame()
		notice := qualityNode(t, w, ui.RoleText, s.QualityNotice).Bounds
		if notice.H < 16 || notice.Y <= value.Y+value.H || notice.Y+notice.H >= closeBtn.Y ||
			qualityNode(t, w, ui.RoleButton, "关闭选项").Bounds != closeBtn ||
			qualityNode(t, w, ui.RoleText, current).Bounds != value {
			t.Fatalf("DPI %.2f after scroll: reading=%+v notice=%+v close=%+v", scale, value, notice, closeBtn)
		}
		w.Scroll(ui.Point{X: 392, Y: notice.Y + 5}, 0, -5000)
	}
	// With no samples, the longer, explicitly qualified ACK can wrap at 200%.
	s.Stats = SessionStats{}
	s.QualityAppliedKbps, s.QualityAppliedFPS = 199999, 240
	w.SetZoom(2)
	w.refresh()
	_, current, _ = s.qualitySummary()
	ack := qualityNode(t, w, ui.RoleText, current).Bounds
	closeBtn := qualityNode(t, w, ui.RoleButton, "关闭选项").Bounds
	if ack.H < 60 || ack.Y+ack.H >= closeBtn.Y || closeBtn.H < 62 || closeBtn.Y+closeBtn.H > 462 {
		t.Fatalf("zoomed fallback=%+v close=%+v", ack, closeBtn)
	}
	w.Scroll(ui.Point{X: 392, Y: closeBtn.Y - 26}, 0, 5000)
	if notice := qualityNode(t, w, ui.RoleText, s.QualityNotice); notice.Offscreen || notice.Bounds.Y+notice.Bounds.H >= closeBtn.Y {
		t.Fatalf("zoomed feedback=%+v close=%+v", notice.Bounds, closeBtn)
	}
	clickQuality(t, w, "关闭选项")
	if s.qualityOpen {
		t.Fatal("could not close from the small window")
	}
}

func TestRemoteOptionsResizeDuringEdit(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic = true
	s.HostWidth, s.HostHeight, s.HostDisplayHz, s.HostMaxFPS = 1920, 1080, 120, 165
	s.QualityNotice = strings.Repeat("等待对方确认。", 100)
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("resize or cancel sent a request") }
	s.OnDisconnect = func() { t.Fatal("scrolling disconnected the session") }
	before := s.QualityDesiredKbps
	w := openQualityWindow(t, s, 1024, 740, 1.5)
	panel := qualityNode(t, w, ui.RoleDialog, "远控选项").Bounds
	typeQuality(t, w, "20.125")
	w.Resize(784, 462)
	// Unlike DPI, content zoom also changes the available layout width.
	for _, zoom := range []float32{1, 1.25, 1.5, 2, 1} {
		w.SetZoom(zoom)
		w.Frame()
		field := qualityNode(t, w, ui.RoleTextField, qualityInputLabel)
		apply := qualityNode(t, w, ui.RoleButton, "应用").Bounds
		cancel := qualityNode(t, w, ui.RoleButton, "取消").Bounds
		if !field.Focused || field.Bounds.H < 29*zoom || field.Value != "20.125" || field.Bounds.Y+field.Bounds.H >= apply.Y ||
			apply.H < 31*zoom || cancel.H < 31*zoom || apply.Y+apply.H > 462 || cancel.X+cancel.W >= apply.X {
			t.Fatalf("zoom %.2f: editor=%+v apply=%+v cancel=%+v", zoom, field.Bounds, apply, cancel)
		}
	}
	w.Scroll(ui.Point{X: 392, Y: 231}, 0, -5000)
	apply := qualityNode(t, w, ui.RoleButton, "应用").Bounds
	w.Scroll(ui.Point{X: 392, Y: 231}, 0, 340)
	notice := qualityNode(t, w, ui.RoleText, s.QualityNotice).Bounds
	if notice.H < 16 || notice.Y+notice.H >= apply.Y {
		t.Fatalf("scrolling feedback=%+v crossed footer=%+v", notice, apply)
	}
	w.Scroll(ui.Point{X: 392, Y: 231}, 0, 5000)
	if qualityNode(t, w, ui.RoleButton, "应用").Bounds != apply {
		t.Fatal("scrolling moved apply")
	}
	// Once manually scrolled away, resizing must not snap back to the editor.
	for _, size := range [][2]int{{784, 462}, {1024, 740}} {
		w.Resize(float32(size[0]), float32(size[1]))
		w.Frame()
		if !qualityNode(t, w, ui.RoleTextField, qualityInputLabel).Offscreen ||
			qualityNode(t, w, ui.RoleText, s.QualityNotice).Offscreen {
			t.Fatalf("lost the feedback while resizing to %v", size)
		}
	}
	clickQuality(t, w, "会话")
	for _, size := range [][2]int{{784, 462}, {1024, 740}} {
		w.Resize(float32(size[0]), float32(size[1]))
		w.Frame()
		disconnect := qualityNode(t, w, ui.RoleButton, "断开连接").Bounds
		last := qualityNode(t, w, ui.RoleButton, "连接信息与诊断").Bounds
		cancel := qualityNode(t, w, ui.RoleButton, "取消").Bounds
		if disconnect.H < 31 || disconnect.Y+disconnect.H >= last.Y || last.H < 31 || last.Y+last.H >= cancel.Y {
			t.Fatalf("at end of %v: disconnect=%+v diagnostics=%+v cancel=%+v", size, disconnect, last, cancel)
		}
	}
	if got := qualityNode(t, w, ui.RoleDialog, "远控选项").Bounds; got != panel {
		t.Fatalf("restored dialog=%+v, started at %+v", got, panel)
	}
	clickQuality(t, w, "取消")
	if s.qualityOpen || !s.QualityAutomatic || s.QualityDesiredKbps != before {
		t.Fatal("cancel committed the resized editor")
	}
}

func TestRemoteOptionsTierCaptionsFit(t *testing.T) {
	s := fixtureQualitySession()
	w := openQualityWindow(t, s, 784, 462, 1.5)
	w.Resize(360, 680)
	w.Frame()
	for _, mode := range sessionQualityModes {
		detail := mode.chipDetail()
		chip := qualityNode(t, w, ui.RoleButton, mode.label+" "+detail).Bounds
		r, ok := w.Find(detail)
		if !ok || r.H <= 0 || r.X < chip.X || r.X+r.W > chip.X+chip.W {
			t.Fatalf("tier %q spills into the next button: caption=%+v chip=%+v", mode.label, r, chip)
		}
	}
}

func TestRemoteOptionsPictureAndLocalChanges(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic = true
	s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("sent a picture request") }
	w := openQualityWindow(t, s, 784, 462, 1.25)
	clickQuality(t, w, "显示")
	clickQuality(t, w, "等比填满")
	if s.videoScale != sessionScaleFill || !s.QualityAutomatic || !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("local scaling did not take effect independently of picture settings")
	}
	clickQuality(t, w, "画质")
	clickQuality(t, w, "高清 8M")
	s.ViewOnly = true
	w.refresh()
	if !w.HasText("观看模式不发送画质请求") || w.HasText("退出自动推荐") || !qualityNode(t, w, ui.RoleButton, "应用").Disabled {
		t.Fatal("watch-only session still offers a manual quality change")
	}
	clickQuality(t, w, "取消")
	if s.videoScale != sessionScaleFill || !s.QualityAutomatic || s.qualityOpen {
		t.Fatal("cancel reverted a local option or changed automatic mode")
	}

	s.ViewOnly = false
	var sent [][3]int32
	s.OnQualitySettings = func(k, fps int32, color uint32) { sent = append(sent, [3]int32{k, fps, int32(color)}) }
	clickAdvancedOptions(t, w)
	clickQuality(t, w, "超清 14 Mbps · 60 fps")
	s.QualityDesiredKbps = 6000 // a new recommendation must not replace an explicit draft
	w.refresh()
	clickQuality(t, w, "应用")
	if s.qualityOpen || len(sent) != 1 || sent[0] != [3]int32{14000, 60, 0} {
		t.Fatalf("manual preset did not take precedence: %v", sent)
	}
}

func TestRemoteOptionsMouseReselectAfterFailure(t *testing.T) {
	for _, mode := range []mousePolicy{mouseSmart, mouseGame} {
		label := mousePolicies[mode]
		t.Run(label, func(t *testing.T) {
			f := newMouseFixture(t)
			w := f.w
			f.setMousePolicy(mode)
			if mode == mouseSmart {
				f.scene(true)
			}
			f.fail = true
			w.ClickAt(ui.Point{X: 480, Y: 320})
			f.fail = false
			if !f.mouse.fallback || f.inputArmed || len(f.events) != 0 {
				t.Fatal("failed capture did not fall back locally", f.mouse, f.events)
			}

			clickAdvancedOptions(t, w)
			clickQuality(t, w, "鼠标")
			choice := qualityNode(t, w, ui.RoleRadio, label)
			if !choice.Checked || choice.Offscreen || choice.Disabled || !f.mouse.fallback {
				t.Fatalf("opening options changed or hid the failed mode: %+v", choice)
			}
			hint := "重选「" + label + "」"
			if !strings.Contains(choice.Description, hint) || !strings.Contains(choice.Description, "单击画面重试") ||
				qualityNode(t, w, ui.RoleText, choice.Description).Offscreen {
				t.Fatalf("missing recovery steps for %s: %q", label, choice.Description)
			}
			clickQuality(t, w, label)
			if f.mouse.fallback || f.mouse.policy != mode || f.mouse.notice != "" || w.HasText(hint) || f.qualityDraftEdited {
				t.Fatal("reselecting the current mode did not clear only the failure", f.mouse)
			}
			clickQuality(t, w, "取消")
			w.MoveTo(ui.Point{X: 480, Y: 320})
			if f.inputArmed || len(f.events) != 0 || !slices.Equal(f.captures, []bool{true}) {
				t.Fatal("retry did not wait for a canvas click", f.captures, f.events)
			}
			w.ClickAt(ui.Point{X: 480, Y: 320})
			if !f.mouse.captured || len(f.events) != 0 || !slices.Equal(f.captures, []bool{true, true}) {
				t.Fatal("retry failed or clicked through", f.captures, f.events)
			}
		})
	}
}

func TestRemoteOptionsMouseModeAvailability(t *testing.T) {
	s := &Session{OnCaptureMouse: func(bool) bool { t.Fatal("options attempted capture"); return false }}
	w := newTestFragment(t, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(4)).Children(func() { s.optionsMouseModes() })
	}, 320, 160)
	if w.HasText("重试") || !qualityNode(t, w, ui.RoleRadio, "智能").Checked {
		t.Fatal("normal smart mode should not offer a retry")
	}
	clickQuality(t, w, "桌面")
	w.Key(0, ui.KeyRight)
	if s.mouse.policy != mouseGame || !qualityNode(t, w, ui.RoleRadio, "游戏").Checked {
		t.Fatal("mouse or keyboard selection stopped working")
	}

	s.MouseUnavailable()
	w.refresh()
	w.Key(0, ui.KeySpace)
	if s.mouse.fallback || w.HasText("重试") || s.mouse.policy != mouseGame {
		t.Fatal("Space on the checked mode did not clear fallback")
	}

	s.MouseUnavailable()
	for _, reason := range []string{"watch", "ended", "no capture"} {
		s.ViewOnly, s.Ended = reason == "watch", reason == "ended"
		if reason == "no capture" {
			s.OnCaptureMouse = nil
		}
		w.refresh()
		choice := qualityNode(t, w, ui.RoleRadio, "游戏")
		if !choice.Disabled || w.HasText("重试") || !w.HasText("当前会话不可控制鼠标") {
			t.Fatalf("%s still offers retry: %+v", reason, choice)
		}
		clickMediaRect(w, choice.Bounds)
		if !s.mouse.fallback || s.mouse.policy != mouseGame {
			t.Fatalf("%s accepted a disabled choice", reason)
		}
	}
}
