package desktopui

import (
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFirstUseDeviceTipLeavesOriginalActionsClickable(t *testing.T) {
	a, writes := guideFixture(t)
	addr := a.Devs[0].Addr
	var actions []string
	record := func(mode string) func(string, string) error {
		return func(got, password string) error {
			if got != addr || password != "" {
				t.Fatalf("unexpected %s args: %q, %q", mode, got, password)
			}
			actions = append(actions, mode) // No session windows, sockets or remote callbacks.
			return nil
		}
	}
	a.OnWatch, a.OnConnect = record("watch"), record("control")
	w := ui.NewTester(a.View, 920, 680)
	w.SetScale(1.5)
	w.Frame()
	clickQuality(t, w, a.Devs[0].Name)
	if !w.HasText("「观看模式」只看画面；需要操作时才选「进入桌面」") || len(actions) != 0 || len(*writes) != 0 || w.Focused("知道了") {
		t.Fatal("selecting a device disturbed normal actions or did not explain both modes")
	}
	target := a.deviceTip
	clickQuality(t, w, "观看模式")
	clickQuality(t, w, "进入桌面")
	if !slices.Equal(actions, []string{"watch", "control"}) || len(*writes) != 0 {
		t.Fatalf("original actions=%v writes=%v", actions, *writes)
	}
	clickQuality(t, w, "知道了")
	a.acknowledgeDeviceTip(target) // already closed, stale gesture
	w.Frame()
	if w.HasText("知道了") || !slices.Equal(*writes, []firstUseProgress{{1, false, false}}) || len(actions) != 2 {
		t.Fatalf("acknowledgement came back, started another operation, or wrote twice: %+v", *writes)
	}
	clickQuality(t, w, "开始协助")
	if !w.HasText(firstUseSteps[1].title) {
		t.Fatal("acknowledgement did not advance the existing home progress")
	}
	clickQuality(t, w, a.Devs[0].Name)
	if w.HasText("知道了") {
		t.Fatal("revisiting a device raised the acknowledged hint")
	}
}

func TestFirstUseDeviceTipUsesCurrentDeviceCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, text     string
		watch, control bool
	}{
		{"both", "需要操作时才选「远程控制」", true, true},
		{"watch-only", "只支持「观看模式」", true, false},
		{"control-only", "当前没有可用的观看模式", false, true},
		{"no callbacks", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, writes := guideFixture(t)
			const id = "204958173"
			a.Account.Configured = true
			a.Account.SetDirectory("fixture", []AccountDevice{{ID: id, Name: "账号示例电脑", Online: true, ViewAvailable: true}})
			if tc.watch {
				a.Account.Desktop.OnWatch = func(string) { t.Fatal("tutorial requested a view") }
			}
			if tc.control {
				a.Account.Desktop.OnConnect = func(string) { t.Fatal("tutorial requested control") }
			}
			w := ui.NewTester(a.View, 920, 680)
			clickQuality(t, w, "账号示例电脑")
			if w.HasText("知道了") != (tc.text != "") || (tc.text != "" && !w.HasText(tc.text)) || len(*writes) != 0 {
				t.Fatalf("wrong modes for %s: %q", tc.name, w.Texts())
			}
			// Account devices must never inherit the (always present here) LAN callbacks.
			if tc.text == "" {
				clickQuality(t, w, a.Devs[0].Name)
				if !w.HasText("知道了") {
					t.Fatal("unavailable device used up the first genuine device tip")
				}
			}
		})
	}
}

func TestFirstUseDeviceTipQuietOrExpired(t *testing.T) {
	for _, name := range []string{"unbound", "old", "skipped", "completed", "past-step-zero", "replaying", "no LAN callbacks", "live control"} {
		t.Run(name, func(t *testing.T) {
			a, writes := guideFixture(t)
			save := a.FirstUseGuide.save
			switch name {
			case "unbound":
				a.ConfigureFirstUseGuide(0, false, false, nil)
			case "old", "skipped":
				a.ConfigureFirstUseGuide(0, true, true, save)
			case "completed":
				a.ConfigureFirstUseGuide(2, true, false, save)
			case "past-step-zero":
				a.ConfigureFirstUseGuide(1, false, false, save)
			case "replaying":
				a.ReplayFirstUseGuide() // Leaving an explicit replay also stays quiet.
			case "no LAN callbacks":
				a.OnConnect, a.OnWatch = nil, nil
			case "live control":
				a.HasControlSession = func(string) bool { return true }
			}
			w := ui.NewTester(a.View, 920, 680)
			clickQuality(t, w, a.Devs[0].Name)
			a.acknowledgeDeviceTip(firstUseDevice{addr: a.Devs[0].Addr})
			if w.HasText("知道了") || len(*writes) != 0 {
				t.Fatal("opened or persisted an ineligible device hint")
			}
		})
	}
	a, writes := guideFixture(t)
	w := ui.NewTester(a.View, 920, 680)
	clickQuality(t, w, a.Devs[0].Name)
	target := a.deviceTip
	r := &AssistanceRequest{Peer: "测试伙伴", Decide: func(bool) bool { t.Fatal("guide answered consent"); return false }}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Request: r})
	w.Frame()
	a.acknowledgeDeviceTip(target)
	if w.HasText("知道了") || !w.HasText("远程协助请求") || !a.assistConsentOpen || len(*writes) != 0 {
		t.Fatal("pending consent did not take priority over cached device click")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	w.Frame()
	clickQuality(t, w, "开始协助")
	a.acknowledgeDeviceTip(target)
	clickQuality(t, w, a.Devs[0].Name)
	if w.HasText("知道了") || a.progress.step != 0 || len(*writes) != 0 {
		t.Fatal("back navigation repeated a passive hint or recorded an unacknowledged step")
	}
}

func TestFirstUseDeviceTipLocalProgressOnSaveFailure(t *testing.T) {
	a, _ := guideFixture(t)
	writes := 0
	a.ConfigureFirstUseGuide(0, false, false, func(step int, dismissed, seen bool) error {
		if step != 1 || dismissed || seen {
			t.Fatalf("bad acknowledgement: %d %t %t", step, dismissed, seen)
		}
		writes++
		return errors.New("synthetic storage failure")
	})
	w := ui.NewTester(a.View, 920, 680)
	clickQuality(t, w, a.Devs[0].Name)
	clickQuality(t, w, "知道了")
	w.Frame()
	if w.HasText("知道了") || !w.HasText("教学进度未保存") || !w.HasText("进入桌面") || writes != 1 {
		t.Fatal("storage failure blocked the device controls or retried")
	}
	clickQuality(t, w, "收起提示")
	clickQuality(t, w, "开始协助")
	if !w.HasText(firstUseSteps[1].title) || w.HasText("教学进度未保存") || writes != 1 {
		t.Fatal("memory-only acknowledgement lost progress on returning home")
	}
}
