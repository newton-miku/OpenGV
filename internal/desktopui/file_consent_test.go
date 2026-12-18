package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestFileConsentRetryAndStop(t *testing.T) {
	a := &App{}
	w := newTestWindow(t, a.View, 920, 680)
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Code: "local-code"})
	var decisions []bool
	busy := true
	request := func() *AssistanceRequest {
		return &AssistanceRequest{Peer: "fixture sender", Public: true, FilesOnly: true, Decide: func(allow bool) bool {
			if busy {
				return false
			}
			decisions = append(decisions, allow)
			return true
		}}
	}
	first := request()
	a.SetAccountAssistanceStatus(first, nil, 0)
	w.refresh()
	if !w.HasText("同账号文件传输请求") || !w.HasText("同意仅建立本次文件会话，不开放文件或目录，也不共享屏幕、声音或键鼠。") || w.HasText("同意协助") || w.HasText("同意观看") {
		t.Fatal("incorrect file permissions in prompt")
	}
	if err := w.Click("同意文件会话"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.assistConsentOpen || !w.HasText("同意文件会话") || len(decisions) != 0 {
		t.Fatal("busy queue swallowed the pending request")
	}
	busy = false
	w.Key(0, ui.KeyEscape)
	if a.assistConsentOpen || len(decisions) != 1 || decisions[0] {
		t.Fatal("Escape must decline only this file request")
	}
	second := request()
	a.SetAccountAssistanceStatus(second, nil, 0)
	a.answerAssistance(first, true)
	w.refresh()
	if err := w.Click("同意文件会话"); err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 2 || !decisions[1] {
		t.Fatal("stale file consent affected the current request")
	}
	var stops int
	s := &AssistanceSession{Peer: second.Peer, Public: true, FilesOnly: true, Disconnect: func() { stops++ }}
	a.SetAccountAssistanceStatus(nil, s, time.Second)
	w.refresh()
	if !w.HasText("文件会话进行中") || !w.HasText("仅文件") || w.HasText("本机被控中") || w.HasText("本机被观看中") {
		t.Fatal("file session was presented as another scope")
	}
	if err := w.Click("结束文件会话"); err != nil {
		t.Fatal(err)
	}
	a.disconnectAssistance(s)
	if stops != 1 || !a.RemoteAssistEnabled || a.RemoteAssistCode != "local-code" {
		t.Fatal("file stop changed the LAN receiver or ran twice")
	}
	a.SetAccountAssistanceStatus(nil, nil, 0)
	w.refresh()
	if a.outboundBlocked() || w.HasText("文件会话进行中") {
		t.Fatal("file indicator survived local stop")
	}
}
