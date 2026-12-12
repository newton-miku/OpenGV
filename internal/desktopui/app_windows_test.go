package desktopui

import (
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

func TestAppWindowEntryAndPicker(t *testing.T) {
	session := sampleSession()
	calls := 0
	session.OnAppWindows = func() { calls++ }
	header := ui.NewTester(session.View, 800, 480)
	if err := header.Click("独立窗口"); err != nil || calls != 1 {
		t.Fatalf("title entry: %v, calls=%d", err, calls)
	}
	session.ViewOnly = true
	header.Frame()
	if header.HasText("独立窗口") {
		t.Fatal("watcher offered independent apps")
	}
	p := &AppWindowPicker{Peer: "Studio-PC", Opened: map[uint64]bool{2: true}, Windows: []proto.AppWindow{
		{ID: 1, Title: "年度计划.docx - Word", Width: 1200, Height: 832},
		{ID: 2, Title: "OpenGV — Visual Studio Code", Width: 1440, Height: 900},
		{ID: 3, Title: "会议纪要 - 记事本", Minimized: true, Width: 410, Height: 290},
		{ID: 4, Title: "计算器", Width: 362, Height: 515},
	}}
	var opened uint64
	p.Open = func(w proto.AppWindow) { opened = w.ID }
	p.Refresh = func() { p.Loading = true }
	p.Desktop = func() {}
	w := ui.NewTester(p.View, 510, 535)
	w.SetScale(1.5)
	w.Frame()
	if path := os.Getenv("OGV_APP_PICKER_PREVIEW"); path != "" {
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		if e = png.Encode(f, w.Image()); e != nil {
			t.Fatal(e)
		}
	}
	if !w.HasText("等待还原") || !w.HasText("已打开 1 / 3") {
		t.Fatal(w.Texts())
	}
	if err := w.Click("切回窗口"); err != nil || opened != 2 {
		t.Fatalf("recall: %v %v", err, opened)
	}
	p.Search = "word"
	w.Frame()
	if err := w.Click("独立打开"); err != nil || opened != 1 || w.HasText("计算器") {
		t.Fatalf("filtered open: %v %v", err, opened)
	}
	p.Search = "不存在的应用"
	w.Frame()
	if !w.HasText("没有匹配的窗口") {
		t.Fatal(w.Texts())
	}
	p.Windows = nil
	p.Denied = true
	w.Frame()
	if !w.HasText("未获得窗口共享许可") || w.HasText("刷新") {
		t.Fatal(w.Texts())
	}
}

func TestAppWindowConsentDuringActiveLANOnly(t *testing.T) {
	var alerts []bool
	a := &App{OnWindowConsent: func(pending bool) { alerts = append(alerts, pending) }}
	s := &AssistanceSession{Peer: "192.0.2.1"}
	decided := false
	req := &AssistanceRequest{Peer: s.Peer, AppWindows: true, Decide: func(allow bool) bool { decided = allow; return true }}
	state := AssistanceStatus{Enabled: true, Session: s}
	a.SetAssistanceStatus(state)
	w := ui.NewTester(a.View, 920, 680)
	state.Request = req
	a.SetAssistanceStatus(state)
	w.Frame()
	a.SetAssistanceStatus(state) // periodic elapsed-time refresh, not a new prompt
	if len(alerts) != 1 || !alerts[0] {
		t.Fatal("missing or repeated local reminder", alerts)
	}
	if !w.HasText("允许独立窗口远程？") {
		t.Fatal(w.Texts())
	}
	if err := w.Click("本次允许"); err != nil || !decided {
		t.Fatalf("confirmation: %v %v", err, decided)
	}
	state.Request = nil
	a.SetAssistanceStatus(state)
	if len(alerts) != 2 || alerts[1] {
		t.Fatal("local reminder not stopped", alerts)
	}
	state.Request = req
	for _, other := range []*AssistanceSession{nil, {Peer: "other"}, {Peer: s.Peer, WatchOnly: true}} {
		state.Session = other
		a.SetAssistanceStatus(state)
		if a.pendingAssistance() != nil {
			t.Fatal("consent crossed session scope")
		}
	}
}

func TestAppWindowInputRequiresImageAndFocus(t *testing.T) {
	v := &AppWindowView{Desktop: func() {}, Picker: func() {}, TogglePin: func() {}}
	s := &v.Surface
	s.FrameWidth, s.FrameHeight = 640, 480
	s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 640, 480)))
	var events []SessionInput
	resets := 0
	s.OnInput = func(e SessionInput) bool { events = append(events, e); return true }
	s.OnInputReset = func() { resets++ }
	w := ui.NewTester(v.View, 800, 520)
	w.SetFocused(true)
	w.ClickAt(10, 280)
	w.CodeDown(0, ui.CodeKeyA)
	if len(events) != 0 {
		t.Fatal("letterbox armed input")
	}
	w.ClickAt(400, 280)
	if len(events) < 2 || events[0].X != 32768 || events[0].Y != 32768 {
		t.Fatalf("center projected incorrectly: %+v", events)
	}
	w.SetFocused(false)
	if resets != 1 {
		t.Fatal("missing focus release")
	}
}
