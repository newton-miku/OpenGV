package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDeviceStatusDisclosure(t *testing.T) {
	const id, other = "204958173", "716307182"
	for _, watch := range []bool{false, true} {
		kind, stop := "远程控制", "断开所有远控"
		if watch {
			kind, stop = "只读观看", "结束观看"
		}
		t.Run(kind, func(t *testing.T) {
			a := &App{}
			a.Account.Configured = true
			a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Name: "Target", Online: true}, {ID: other, Name: "Other", Online: true}})
			a.SelectAccountDevice(id)
			v := &a.Account.Desktop
			v.OutgoingID, v.OutgoingWatch = id, watch
			var stops int
			v.OnCancel = func() { stops++ }
			v.OnConnect = func(string) { t.Fatal("disclosure started a control invitation") }
			v.OnWatch = func(string) { t.Fatal("disclosure started a watch invitation") }
			v.OnShow = func(string) error { t.Fatal("disclosure activated a remote window"); return nil }
			w := ui.NewTester(a.View, 920, 680)
			click := func(s string) {
				t.Helper()
				if err := w.Click(s); err != nil {
					t.Fatal(err)
				}
			}
			row := "本机会话：" + kind
			if w.HasText("展开连接详情") || w.HasText(row) {
				t.Fatal("session shown before first frame")
			}
			v.OutgoingPhase = DesktopStreaming
			w.Frame()
			if !w.HasText("展开连接详情") || w.HasText(row) {
				t.Fatal("rendered session needs a collapsed disclosure")
			}
			click("展开连接详情")
			if !w.HasText(row) || !w.HasText("目标设备：Target") || !w.HasText("收起连接详情") || stops != 0 {
				t.Fatalf("wrong expanded row or side effect, stops=%d", stops)
			}
			click("收起连接详情")
			if w.HasText(row) {
				t.Fatal("row still shown after collapse")
			}
			click("展开连接详情")
			a.SelectAccountDevice(other)
			w.Frame()
			if w.HasText(row) || w.HasText("收起连接详情") {
				t.Fatal("previous session leaked to another device")
			}
			a.SelectAccountDevice(id)
			w.Frame()
			if !w.HasText("展开连接详情") {
				t.Fatal("selection did not reset disclosure")
			}
			click("展开连接详情")
			v.OutgoingPhase = DesktopEnded
			w.Frame()
			if w.HasText(row) || w.HasText(stop) || w.HasText("收起连接详情") {
				t.Fatal("ended session kept stale controls")
			}
			v.OutgoingPhase = DesktopStreaming
			w.Frame()
			if !w.HasText("展开连接详情") {
				t.Fatal("new session inherited old expansion")
			}
			click(stop)
			if stops != 1 {
				t.Fatalf("stop dispatched %d times", stops)
			}
		})
	}
}
