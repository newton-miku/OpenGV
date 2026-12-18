package desktopui

import (
	"image"
	"image/png"
	"os"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

func TestAppWindowEntryAndPicker(t *testing.T) {
	session := sampleSession()
	calls := 0
	session.OnAppWindows = func() { calls++ }
	header := newTestWindow(t, session.View, 800, 480)
	if err := header.Click("独立窗口"); err != nil || calls != 1 {
		t.Fatalf("title entry: %v, calls=%d", err, calls)
	}
	session.ViewOnly = true
	header.refresh()
	if header.HasText("独立窗口") {
		t.Fatal("watcher offered independent apps")
	}
	p := &AppWindowPicker{Peer: "Studio-PC", Opened: []AppWindowPreview{{WindowStream: proto.WindowStream{ID: 2, Stream: 1}, Title: "OpenGV — Visual Studio Code", Status: "连接中"}}, Windows: []proto.AppWindow{
		{ID: 1, Title: "年度计划.docx - Word", Width: 1200, Height: 832},
		{ID: 2, Title: "OpenGV — Visual Studio Code", Width: 1440, Height: 900},
		{ID: 3, Title: "会议纪要 - 记事本", Minimized: true, Width: 410, Height: 290},
		{ID: 4, Title: "计算器", Width: 362, Height: 515},
	}}
	var opened uint64
	p.Open = func(w proto.AppWindow) { opened = w.ID }
	p.Refresh = func() { p.Loading = true }
	p.Desktop = func() {}
	w := newTestWindow(t, p.View, 540, 675)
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
	w.refresh()
	if err := w.Click("独立打开"); err != nil || opened != 1 || w.HasText("计算器") {
		t.Fatalf("filtered open: %v %v", err, opened)
	}
	p.Search = "不存在的应用"
	w.refresh()
	if !w.HasText("没有匹配的窗口") {
		t.Fatal(w.Texts())
	}
	p.Windows = nil
	p.Denied = true
	w.refresh()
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
	w := newTestWindow(t, a.View, 920, 680)
	state.Request = req
	a.SetAssistanceStatus(state)
	w.refresh()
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
	w := newTestWindow(t, v.View, 800, 520)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 10, Y: 260})
	w.CodeDown(0, ui.CodeKeyA)
	if len(events) != 0 {
		t.Fatal("letterbox armed input")
	}
	w.ClickAt(ui.Point{X: 400, Y: 260})
	if len(events) < 2 || events[0].X != 32768 || events[0].Y != 32768 {
		t.Fatalf("center projected incorrectly: %+v", events)
	}
	w.SetFocused(false)
	if resets != 1 {
		t.Fatal("missing focus release")
	}
}

func TestAppWindowSeamlessSurface(t *testing.T) {
	var actions []string
	local := func(s string) func() { return func() { actions = append(actions, s) } }
	v := &AppWindowView{Desktop: local("desktop"), Picker: local("apps"), TogglePin: local("pin"), CanResize: true}
	s := &v.Surface
	s.PeerName = "Studio-PC"
	s.Window = WindowControls{Minimize: local("min"), ToggleMaximize: local("max"), Close: local("close")}
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	clicks := 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputPointerDown {
			clicks++
		}
		return true
	}
	w := newTestWindow(t, v.View, 720, 528)
	w.SetFocused(true)
	w.MoveTo(ui.Point{X: 300, Y: 220})
	w.Frame()
	r, ok := w.Find("远程画面")
	if !ok || r.X != 0 || r.Y != 0 || r.W != 720 || r.H != 528 || v.barVisible {
		t.Fatal("app does not own the full client area", r, w.Texts())
	}
	w.MoveTo(ui.Point{X: 28, Y: 10})
	if v.barVisible {
		t.Fatal("remote application menu covered by local controls")
	}
	w.Press(ui.Point{X: 360, Y: 240}, 0)
	w.MoveTo(ui.Point{X: 360, Y: 12})
	if v.barVisible {
		t.Fatal("controls intercepted a drag")
	}
	w.Release(ui.Point{X: 360, Y: 12})
	w.MoveTo(ui.Point{X: 360, Y: 12})
	w.Frame()
	if !v.barVisible {
		t.Fatal("top edge did not reveal controls")
	}
	for _, label := range []string{"窗口列表", "完整桌面", "置顶", "最小化", "最大化", "关闭本地窗口"} {
		if err := w.Click(label); err != nil {
			t.Fatal(label, err)
		}
	}
	if clicks != 1 || !slices.Equal(actions, []string{"apps", "desktop", "pin", "min", "max", "close"}) {
		t.Fatalf("local control leaked through: %v, %d", actions, clicks)
	}
	if err := w.Click("窗口设置"); err != nil {
		t.Fatal(err)
	}
	if err := w.chooseMenuItem("拖边同步远端尺寸"); err != nil || !v.LocalScaleOnly {
		t.Fatal("resize opt-out failed", err)
	}
	w.MoveTo(ui.Point{X: 360, Y: 320})
	w.Frame()
	if v.barVisible {
		t.Fatal("local controls did not recede")
	}
	w.Resize(260, 150)
	w.MoveTo(ui.Point{X: 130, Y: 12})
	w.Frame()
	for _, label := range []string{"拖动本地窗口", "窗口列表", "关闭本地窗口"} {
		r, ok := w.Find(label)
		if !ok || r.X < 0 || r.W < 18 || r.X+r.W > 260 {
			t.Fatal("compact controls clipped", label, r)
		}
	}
}
