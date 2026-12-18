package desktopui

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

type appKeyProbe struct {
	AppWindowView
	text   []string
	keys   []ui.InputEvent
	resets int
}

func newAppKeyProbe(t *testing.T, ime bool) (*appKeyProbe, *testWindow) {
	p := &appKeyProbe{}
	s := &p.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	s.OnInput = func(in SessionInput) bool {
		switch in.Event.Kind {
		case ui.InputPointerDown, ui.InputPointerUp, InputPointerMove:
		default:
			p.keys = append(p.keys, in.Event)
		}
		return true
	}
	s.OnInputReset = func() { p.resets++ }
	if ime {
		p.OnText = func(text string) { p.text = append(p.text, text) }
	}
	w := newTestWindow(t, p.View, 720, 528)
	w.SetFocused(true)
	return p, w
}

func TestAppWindowLocalComposition(t *testing.T) {
	p, w := newAppKeyProbe(t, true)
	w.Type("not armed")
	if _, ok := w.TextCaret(); ok || len(p.text) != 0 {
		t.Fatal("IME before click")
	}
	w.ClickAt(ui.Point{X: 328, Y: 245})
	initial, ok := w.TextCaret()
	if !ok || initial.X != 328 || initial.Y > 245 || initial.Y+initial.H < 245 {
		t.Fatal("missing local IME caret", initial, ok)
	}
	w.Compose("ni'hao", 2)
	caret, ok := w.TextCaret()
	if !ok || caret.X <= initial.X || !w.HasText("ni'hao") {
		t.Fatal("composition not anchored", caret, w.Texts())
	}
	w.CodeDown(0, ui.CodeSpace)
	w.CodeUp(0, ui.CodeSpace)
	if len(p.keys)+len(p.text) != 0 {
		t.Fatal("preedit or candidate keys escaped")
	}
	w.Type("你好🙂")
	w.Compose("", 0)
	w.KeyPress(0, ui.KeyA)
	w.Type("a")
	w.KeyRelease(0, ui.KeyA)
	w.KeyPress(ui.Shift, ui.Key1)
	w.Type("!")
	w.KeyRelease(ui.Shift, ui.Key1)
	w.CodeDown(0, ui.CodeNumpad1)
	w.Type("1")
	w.CodeUp(0, ui.CodeNumpad1)
	w.Type(" ")
	w.Compose("cancel", 6)
	w.Compose("", 0)
	w.Command("paste")
	w.Type("\r\n")
	w.Type(strings.Repeat("字", proto.MaxAppWindowTextBytes))
	if !w.HasText("文字未发送，请分段输入单行文字") || w.HasText("ni'hao") || w.HasText("cancel") || len(p.keys) != 0 || !slices.Equal(p.text, []string{"你好🙂", "a", "!", "1", " "}) {
		t.Fatal("duplicate, rejected or uncommitted text reached the peer", len(p.keys), len(p.text), w.Texts())
	}
	w.ClickAt(ui.Point{X: 715, Y: 525})
	w.Compose("靠近边缘", 4)
	if r, ok := w.TextCaret(); !ok || r.X+r.W > 720 || r.Y+r.H > 528 || p.Surface.appKeys.rejected {
		t.Fatal("edge placement", r)
	}
	w.SetFocused(false)
	w.SetFocused(true)
	w.Type("late")
	if p.resets != 1 || w.HasText("靠近边缘") || len(p.text) != 5 || p.Surface.inputArmed {
		t.Fatal("composition lived across focus change")
	}
	w.ClickAt(ui.Point{X: 300, Y: 240})
	w.Compose("test", 3)
	p.Surface.DisplayBusy = true
	w.refresh()
	w.Type("lost")
	if _, ok := w.TextCaret(); ok || len(p.text) != 5 || p.resets != 2 || w.HasText("test") {
		t.Fatal("IME remained active during resize")
	}
}

func TestAppWindowShortcutPairs(t *testing.T) {
	p, w := newAppKeyProbe(t, true)
	w.ClickAt(ui.Point{X: 300, Y: 230})
	w.CodeDown(ui.Ctrl, ui.CodeControlLeft)
	w.CodeDown(ui.Ctrl, ui.CodeKeyC)
	w.Type("c") // a shortcut must never type the underlying character too
	w.CodeUp(0, ui.CodeControlLeft)
	w.CodeUp(0, ui.CodeKeyC)
	w.CodeDown(0, ui.CodeEnter)
	w.CodeUp(0, ui.CodeEnter)
	w.CodeDown(0, ui.CodeArrowLeft)
	w.CodeUp(0, ui.CodeArrowLeft)
	w.CodeUp(0, ui.CodeKeyZ)
	w.Key(ui.Alt, ui.KeyF4)
	w.CodeDown(ui.Super, ui.CodeSuperLeft)
	w.KeyPress(ui.Super, ui.KeyD)
	w.Type("d")
	w.KeyRelease(ui.Super, ui.KeyD)
	w.CodeUp(0, ui.CodeSuperLeft)
	want := []ui.KeyCode{ui.CodeControlLeft, ui.CodeKeyC, ui.CodeControlLeft, ui.CodeKeyC, ui.CodeEnter, ui.CodeEnter, ui.CodeArrowLeft, ui.CodeArrowLeft}
	if len(p.keys) != len(want) || len(p.text) != 0 {
		t.Fatal("shortcut leaked or lost a key", p.keys)
	}
	for i, ev := range p.keys {
		down := i == 0 || i == 1 || i == 4 || i == 6
		if ev.Code != want[i] || (ev.Kind == ui.InputKeyDown) != down {
			t.Fatal("key pairing", p.keys)
		}
	}
	w.CodeDown(0, ui.CodeBackspace)
	w.SetFocused(false)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 300, Y: 230})
	n := len(p.keys)
	w.CodeUp(0, ui.CodeBackspace)
	w.KeyRepeat(0, ui.KeyA)
	w.Type("a")
	w.KeyRelease(0, ui.KeyA)
	if len(p.keys) != n || len(p.text) != 0 || p.resets != 1 {
		t.Fatal("stale release or repeat after switching back")
	}
}

func TestAppWindowPhysicalFallback(t *testing.T) {
	for _, supported := range []bool{true, false} {
		p, w := newAppKeyProbe(t, supported)
		w.ClickAt(ui.Point{X: 300, Y: 230})
		if supported {
			w.Compose("draft", 2)
			w.MoveTo(ui.Point{X: 360, Y: 12})
			if err := w.Click("窗口设置"); err != nil {
				t.Fatal(err)
			}
			if err := w.chooseMenuItem("使用本机输入法"); err != nil {
				t.Fatal(err)
			}
			if p.resets != 1 || p.Surface.inputArmed || p.localIME() || w.HasText("draft") {
				t.Fatal("menu kept input active")
			}
			w.ClickAt(ui.Point{X: 300, Y: 230})
		}
		w.CodeDown(0, ui.CodeKeyA)
		w.Type("a")
		w.CodeUp(0, ui.CodeKeyA)
		w.Compose("abc", 1)
		w.Type("汉字")
		if _, ok := w.TextCaret(); ok || len(p.text) != 0 || len(p.keys) != 2 || p.keys[0].Code != ui.CodeKeyA || p.keys[1].Kind != ui.InputKeyUp {
			t.Fatal("physical keyboard fallback", supported, p.keys)
		}
	}
}

func TestAppWindowCaretProjectionAndPointer(t *testing.T) {
	p, w := newAppKeyProbe(t, true)
	w.Resize(800, 528)
	w.ClickAt(ui.Point{X: 380, Y: 200})
	n := &proto.NativeWindowInfo{Width: 2160, Height: 1584, DPI: 144, WindowHints: proto.WindowHints{Cursor: proto.AppCursorText, CaretX: 540, CaretY: 780, CaretH: 24}}
	p.UpdateInputHints(n)
	w.refresh()
	w.MoveTo(ui.Point{X: 350, Y: 200})
	for _, test := range []struct {
		mode sessionScale
		x    float32
	}{
		{sessionScaleFit, 220}, {sessionScaleFill, 200}, {sessionScaleStretch, 200}, {sessionScaleOriginal, 130},
	} {
		p.Surface.videoScale = test.mode
		w.refresh()
		r, ok := w.TextCaret()
		if !ok || r.X != test.x || r.Y+r.H/2 != 264 || w.Cursor() != style.CursorText {
			t.Fatal("misplaced caret or cursor", test.mode, r, w.Cursor())
		}
	}
	p.Surface.videoScale = sessionScaleFit
	w.refresh()
	w.MoveTo(ui.Point{X: 10, Y: 210})
	if w.Cursor() != style.CursorDefault {
		t.Fatal("remote pointer in letterbox")
	}
	w.MoveTo(ui.Point{X: 340, Y: 210})
	n.WindowHints = proto.WindowHints{Cursor: proto.AppCursorPointer}
	p.UpdateInputHints(n)
	w.refresh()
	if r, ok := w.TextCaret(); !ok || r.X != 380 || r.Y+r.H/2 != 200 || w.Cursor() != style.CursorPointer {
		t.Fatal("custom field fallback", r, w.Cursor())
	}
	w.SetFocused(false)
	w.SetFocused(true)
	p.UpdateInputHints(n)
	w.refresh()
	if _, ok := w.TextCaret(); ok || w.Cursor() != style.CursorDefault {
		t.Fatal("hints rearmed a blurred surface")
	}
}
