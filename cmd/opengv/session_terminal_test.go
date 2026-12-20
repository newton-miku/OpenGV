package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

// Only the in-memory sender runs in these tests; no UI event loop, network
// or process is needed. Wait observes all work up to a blocked send.
func testTerminalWorkspace(t *testing.T, mode terminalMode, send func(uint32, []byte) error) *terminalWorkspace {
	t.Helper()
	w := newTerminalWorkspace(send)
	t.Cleanup(func() {
		w.close()
		<-w.workerDone
	})
	w.setLink("测试设备", mode, "")
	return w
}

func terminalTestStart(w *terminalWorkspace, id uint32) {
	w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalStarted, Data: proto.TerminalGeometry(toolTerminalCols, toolTerminalRows)}, false)
}

func TestTerminalWorkspaceNegotiationAndRevoke(t *testing.T) {
	for _, tt := range []struct {
		allowed, public, mux bool
		want                 terminalMode
	}{
		{false, true, true, terminalDisabled},
		{false, false, false, terminalDisabled},
		{true, true, false, terminalDisabled},
		{true, true, true, terminalMux},
		{true, false, true, terminalLegacy},
	} {
		if got := negotiateTerminal(tt.allowed, tt.public, tt.mux); got != tt.want {
			t.Errorf("negotiate %+v = %d", tt, got)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		w := testTerminalWorkspace(t, terminalWaiting, func(uint32, []byte) error { return nil })
		var m desktopui.TerminalManager
		w.fillManager(&m)
		if m.Connected || m.OnCreate != nil || w.create() != 0 {
			t.Fatal("available before negotiation")
		}
		w.setLink("设备", terminalMux, "")
		id := w.create()
		synctest.Wait()
		w.receive(proto.TerminalPacket{Op: proto.TerminalData, Data: []byte("old")}, true)
		if w.input(id, "x") || w.create() != 0 {
			t.Fatal("accepted input or parallel create before the prompt was resolved")
		}
		terminalTestStart(w, id)
		w.setLink("设备", terminalWaiting, "")
		if !w.input(id, "ok") {
			t.Fatal("stale waiting model undid admission")
		}
		w.setLink("设备", terminalLegacy, "")
		w.setLink("设备", terminalMux, "")
		w.fillManager(&m)
		if m.Connected || m.OnCreate != nil || !m.Sessions[0].Ended || w.input(id, "x") || w.create() != 0 {
			t.Fatal("changed protocols or resumed a revoked session")
		}
		<-w.workerDone
	})
}

func TestTerminalWorkspaceLegacyCloseAndReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent []uint32
		resume := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(resume) })
		defer unblock()
		w := testTerminalWorkspace(t, terminalLegacy, func(typ uint32, body []byte) error {
			sent = append(sent, typ)
			switch typ {
			case proto.CtrlTerminalOpen:
				if len(body) != 8 {
					t.Errorf("open length %d", len(body))
				}
			case proto.CtrlTerminalClose:
				if len(body) != 0 {
					t.Errorf("close length %d", len(body))
				}
				<-resume
			}
			return nil
		})
		id := w.create()
		synctest.Wait()
		w.receive(proto.TerminalPacket{Op: proto.TerminalData, Data: []byte("提示>")}, true)
		if !w.input(id, "中文") || w.create() != 0 {
			t.Fatal("legacy slot")
		}
		synctest.Wait()
		w.end(id)
		w.end(id)
		synctest.Wait()
		w.remove(id)
		w.receive(proto.TerminalPacket{Op: proto.TerminalExited}, true)
		var m desktopui.TerminalManager
		w.fillManager(&m)
		if len(m.Sessions) != 1 || !m.Sessions[0].Ending || m.OnCreate != nil || w.create() != 0 || w.input(id, "\r") {
			t.Fatalf("legacy close in flight: %+v", m.Sessions)
		}
		unblock()
		synctest.Wait()
		w.fillManager(&m)
		if !m.Sessions[0].Ended || m.Sessions[0].Ending || m.OnCreate == nil || strings.Contains(m.Status, "正在结束") {
			t.Fatalf("legacy waited for a nonexistent ACK: %+v", m)
		}
		w.remove(id)
		next := w.create()
		synctest.Wait()
		w.receive(proto.TerminalPacket{Op: proto.TerminalData, Data: []byte("新>")}, true)
		if next <= id || w.input(id, "stale") || w.tabs[next].legacy.partial != "新>" {
			t.Fatal("reused legacy identity or output")
		}
		w.receive(proto.TerminalPacket{Op: proto.TerminalExited}, true)
		w.end(next)
		synctest.Wait()
		if !slices.Equal(sent, []uint32{proto.CtrlTerminalOpen, proto.CtrlTerminalInput, proto.CtrlTerminalClose, proto.CtrlTerminalOpen}) {
			t.Fatalf("legacy order %v", sent)
		}
	})
}

func TestTerminalWorkspaceLegacySplitLinesAndQueuedReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent []uint32
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		w := testTerminalWorkspace(t, terminalLegacy, func(typ uint32, _ []byte) error {
			sent = append(sent, typ)
			if typ == proto.CtrlTerminalInput {
				<-release
			}
			return nil
		})
		data := func(s string) {
			w.receive(proto.TerminalPacket{Op: proto.TerminalData, Data: []byte(s)}, true)
		}
		first := w.create()
		synctest.Wait()
		for _, b := range []byte("中文\r\n10%\r50%\r\n> ") {
			data(string([]byte{b}))
		}
		tab := w.tabs[first]
		view := w.tabView(tab, tab.name, true)
		view.Snapshot()
		if !slices.Equal(view.Lines, []string{"中文", "50%"}) || view.Partial != "> " {
			t.Fatalf("split CRLF: %q %q", view.Lines, view.Partial)
		}
		view.Input = "中文"
		view.OnSubmit()
		synctest.Wait()
		w.receive(proto.TerminalPacket{Op: proto.TerminalExited}, true)
		cancelled := w.create()
		data("late")
		w.receive(proto.TerminalPacket{Op: proto.TerminalExited}, true)
		if w.tabs[cancelled].started || w.tabs[cancelled].ended || view.Input != "" {
			t.Fatal("late legacy packet attached to a queued open")
		}
		w.end(cancelled)
		unblock()
		synctest.Wait()
		if !w.tabs[cancelled].ended || !slices.Equal(sent, []uint32{proto.CtrlTerminalOpen, proto.CtrlTerminalInput}) {
			t.Fatalf("sent a cancelled legacy open or extraneous close: %v", sent)
		}
		next := w.create()
		synctest.Wait()
		data("new")
		if next <= cancelled || w.tabs[next].legacy.partial != "new" || len(sent) != 3 {
			t.Fatal("legacy slot did not recover")
		}
	})
}

func TestTerminalWorkspaceManagerStatusAndDenial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := testTerminalWorkspace(t, terminalMux, func(uint32, []byte) error { return nil })
		var m desktopui.TerminalManager
		first := w.create()
		terminalTestStart(w, first)
		second := w.create()
		w.receive(proto.TerminalPacket{ID: first, Op: proto.TerminalExited}, false)
		w.fillManager(&m)
		if !strings.Contains(m.Status, "正在打开") || m.OnCreate != nil {
			t.Fatalf("normal exit hid opening status: %q", m.Status)
		}
		w.receive(proto.TerminalPacket{ID: second, Op: proto.TerminalBusy}, false)
		w.fillManager(&m)
		if !strings.Contains(m.Status, "稍后重试") || m.OnCreate == nil {
			t.Fatalf("busy is retryable: %q", m.Status)
		}
		third := w.create()
		w.receive(proto.TerminalPacket{ID: third, Op: proto.TerminalDenied}, false)
		w.remove(third)
		w.setLink("更名后", terminalMux, "")
		w.fillManager(&m)
		if m.Status != terminalDeniedStatus || m.OnCreate != nil || w.create() != 0 {
			t.Fatalf("removing the record lost refusal: %q", m.Status)
		}
	})
}

func TestTerminalWorkspaceResizeAndReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent []proto.TerminalPacket
		w := testTerminalWorkspace(t, terminalMux, func(typ uint32, b []byte) error {
			p, err := proto.ParseTerminalPacket(b, true)
			if typ != proto.CtrlTerminalMux || err != nil {
				t.Errorf("send %d: %v", typ, err)
			}
			sent = append(sent, p)
			return err
		})
		id := w.create()
		tab := w.tabs[id]
		first := w.tabView(tab, tab.name, false)
		first.OnResize(80, 24)
		first.OnResize(90, 25)
		synctest.Wait()
		if len(sent) != 1 || sent[0].Op != proto.TerminalCreate {
			t.Fatalf("before start %+v", sent)
		}
		terminalTestStart(w, id)
		first.OnResize(100, 27)
		first.OnResize(110, 32)
		ack := func(cols, rows int) {
			w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalResized, Data: proto.TerminalGeometry(cols, rows)}, false)
		}
		ack(100, 27)
		synctest.Wait()
		if len(sent) != 2 || sent[1].Op != proto.TerminalResize || !bytes.Equal(sent[1].Data, proto.TerminalGeometry(90, 25)) || tab.vt.Width() != toolTerminalCols {
			t.Fatalf("lost initial geometry or accepted stale ack: %+v", sent)
		}
		ack(90, 25)
		ack(110, 32)
		w.rename(id, "  工作台  ")
		for _, b := range []byte("中文\r\nPS> 你好") {
			w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalData, Data: []byte{b}}, false)
		}
		reopened := w.tabView(tab, tab.name, false)
		reopened.Snapshot()
		synctest.Wait()
		if len(sent) != 3 || sent[2].Op != proto.TerminalResize || !bytes.Equal(sent[2].Data, proto.TerminalGeometry(110, 32)) ||
			tab.vt.Width() != 110 || reopened.Title != "工作台" || !slices.Equal(reopened.Lines, []string{"中文"}) ||
			reopened.Partial != "PS> 你好" || reopened.CursorColumn != 8 || reopened.CursorRow != 1 {
			t.Fatalf("reopened=%+v wire=%+v", reopened, sent)
		}
		text := strings.Repeat("a", toolInputBytes-1) + "中🌙" + strings.Repeat("文", 1800)
		if !reopened.OnInput(text) || reopened.OnInput("\xff") {
			t.Fatal("input acceptance")
		}
		synctest.Wait()
		var joined strings.Builder
		for _, p := range sent[3:] {
			if p.Op != proto.TerminalWrite || !utf8.Valid(p.Data) {
				t.Fatal("split UTF-8 or unexpected operation")
			}
			joined.Write(p.Data)
		}
		if joined.String() != text {
			t.Fatal("truncated input")
		}
		w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalExited}, false)
		terminalTestStart(w, id)
		if first.OnInput("stale") || tab.vt != nil || !tab.ended {
			t.Fatal("stale view or late packet revived exited tab")
		}
	})
}

func TestTerminalWorkspaceQueueOverflowStopsOnlyAffectedTab(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(resume) })
		defer unblock()
		var sent []proto.TerminalPacket
		w := testTerminalWorkspace(t, terminalMux, func(_ uint32, b []byte) error {
			p, err := proto.ParseTerminalPacket(b, true)
			sent = append(sent, p)
			if p.Op == proto.TerminalWrite {
				<-resume
			}
			return err
		})
		a := w.create()
		terminalTestStart(w, a)
		b := w.create()
		terminalTestStart(w, b)
		w.input(b, "first")
		synctest.Wait()
		for range cap(w.out) - proto.MaxTerminals - 1 {
			if !w.input(a, "queued") {
				t.Fatal("queue filled early")
			}
		}
		if !w.input(a, strings.Repeat("x", toolInputBytes)) {
			t.Fatal("exactly one free packet rejected")
		}
		w.resize(b, 87, 28)
		w.resize(b, 97, 31)
		if w.input(a, "中\r") || w.input(a, "\r") {
			t.Fatal("overflow allowed command tail")
		}
		w.end(a)
		synctest.Wait()
		unblock()
		synctest.Wait()
		if len(sent) != 5 || sent[2].ID != b || sent[3].Op != proto.TerminalEnd || sent[3].ID != a ||
			sent[4].Op != proto.TerminalResize || sent[4].ID != b || !bytes.Equal(sent[4].Data, proto.TerminalGeometry(97, 31)) {
			t.Fatalf("unexpected queued input or lost final resize: %d writes", len(sent))
		}
		w.receive(proto.TerminalPacket{ID: a, Op: proto.TerminalExited}, false)
		if !strings.Contains(w.tabs[a].status, "积压") || !w.input(b, "next") {
			t.Fatal("lost overflow reason or stopped the other tab")
		}
	})
}

func TestTerminalWorkspaceCancelQueuedOpenAndDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := make(chan struct{}), make(chan struct{})
		releaseFirst := sync.OnceFunc(func() { close(first) })
		releaseSecond := sync.OnceFunc(func() { close(second) })
		defer releaseFirst()
		defer releaseSecond()
		var ops []byte
		w := testTerminalWorkspace(t, terminalMux, func(_ uint32, b []byte) error {
			p, err := proto.ParseTerminalPacket(b, true)
			ops = append(ops, p.Op)
			if p.Op == proto.TerminalWrite {
				if string(p.Data) == "one" {
					<-first
				} else {
					<-second
				}
			}
			return err
		})
		id := w.create()
		terminalTestStart(w, id)
		w.input(id, "one")
		synctest.Wait()
		cancelled := w.create()
		w.end(cancelled)
		releaseFirst()
		synctest.Wait()
		if !w.tabs[cancelled].ended || !slices.Equal(ops, []byte{proto.TerminalCreate, proto.TerminalWrite}) {
			t.Fatalf("cancelled create reached peer or got stuck: %v", ops)
		}
		w.input(id, "two")
		synctest.Wait()
		w.input(id, "\r")
		w.end(id)
		p := &livePresenter{term: w}
		p.updateTerminal(liveSessionModel{ended: true})
		p.close()
		if w.create() != 0 || w.input(id, "x") || len(w.tabs) != 0 || len(w.out) != 0 {
			t.Fatal("disconnect left pending work")
		}
		releaseSecond()
		<-w.workerDone
		if len(ops) != 3 {
			t.Fatalf("sent after disconnect: %v", ops)
		}
	})
}

func TestTerminalWorkspaceFailureAndStalePresenter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		w := testTerminalWorkspace(t, terminalMux, func(uint32, []byte) error { calls++; return errors.New("offline") })
		id := w.create()
		<-w.workerDone
		w.setLink("new name", terminalMux, "")
		if w.mode != terminalDisabled || !w.tabs[id].ended || w.create() != 0 || calls != 1 {
			t.Fatal("retried failed send")
		}
		p := &livePresenter{model: liveSessionModel{terminalMode: terminalMux}, toolControl: func(uint32, []byte) error { calls++; return nil }}
		if p.sendTerminal(proto.CtrlTerminalOpen, nil) == nil {
			t.Fatal("downgraded public session")
		}
		p.model.limitedAssist = true
		if p.sendTerminal(proto.CtrlTerminalMux, nil) == nil {
			t.Fatal("limited assist accepted input")
		}
		p.model.limitedAssist = false
		p.model.ended = true
		if p.sendTerminal(proto.CtrlTerminalMux, nil) == nil || calls != 1 {
			t.Fatal("sent from stale UI model")
		}
	})
}

func TestTerminalWorkspaceConcurrentManagerAndHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := testTerminalWorkspace(t, terminalMux, func(uint32, []byte) error { return nil })
		var views sync.WaitGroup
		for range 4 {
			views.Go(func() {
				var m desktopui.TerminalManager
				for range 40 {
					w.fillManager(&m)
				}
			})
		}
		for range terminalHistoryLimit + 3 {
			id := w.create()
			w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalBusy}, false)
		}
		for range proto.MaxTerminals {
			id := w.create()
			terminalTestStart(w, id)
		}
		views.Wait()
		var m desktopui.TerminalManager
		w.fillManager(&m)
		if len(m.Sessions) != terminalHistoryLimit || m.Sessions[0].Ended || !m.Sessions[proto.MaxTerminals].Ended || m.OnCreate != nil || w.create() != 0 {
			t.Fatalf("limit or history order: %+v", m.Sessions)
		}
		w.close()
		w.fillManager(&m)
		if m.Connected || m.OnCreate != nil || len(m.Sessions) != 0 {
			t.Fatal("stale manager after close")
		}
	})
}

func TestTerminalWorkspaceConcurrentExitAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := testTerminalWorkspace(t, terminalMux, func(uint32, []byte) error { return nil })
		id := w.create()
		terminalTestStart(w, id)
		tab := w.tabs[id]
		view := w.tabView(tab, tab.name, false)
		synctest.Wait()
		var calls sync.WaitGroup
		for range 8 {
			calls.Go(func() {
				var m desktopui.TerminalManager
				w.fillManager(&m)
				w.input(id, "中文")
				w.resize(id, 100, 30)
				w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalData, Data: []byte("远端")}, false)
				w.end(id)
				w.receive(proto.TerminalPacket{ID: id, Op: proto.TerminalExited}, false)
				w.remove(id)
			})
		}
		calls.Go(view.Snapshot)
		calls.Go(w.close)
		calls.Go(w.close)
		calls.Wait()
		<-w.workerDone
		if tab.vt != nil || !tab.ended || len(w.out) != 0 || w.create() != 0 || view.OnInput("stale") {
			t.Fatal("exit raced disconnect and retained a console, queued input or admission")
		}
	})
}
