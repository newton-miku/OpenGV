package desktopui

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

type appKeyProbe struct {
	AppWindowView
	text   []string
	keys   []ui.InputEvent
	resets int
}

func newAppKeyProbe(ime bool) (*appKeyProbe, *ui.Tester) {
	p := &appKeyProbe{}
	s := &p.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	s.OnInput = func(in SessionInput) bool {
		switch in.Event.Kind {
		case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove:
		default:
			p.keys = append(p.keys, in.Event)
		}
		return true
	}
	s.OnInputReset = func() { p.resets++ }
	if ime {
		p.OnText = func(text string) { p.text = append(p.text, text) }
	}
	w := ui.NewTester(p.View, 720, 528)
	w.SetFocused(true)
	return p, w
}

func TestAppWindowLocalComposition(t *testing.T) {
	p, w := newAppKeyProbe(true)
	w.Type("not armed")
	if _, ok := w.TextCaret(); ok || len(p.text) != 0 {
		t.Fatal("IME before click")
	}
	w.ClickAt(328, 245)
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
	w.TypeKey(0, ui.KeyA, "a")
	w.TypeKey(ui.Shift, ui.Key1, "!")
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
	w.ClickAt(715, 525)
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
	w.ClickAt(300, 240)
	w.Compose("test", 3)
	p.Surface.DisplayBusy = true
	w.Frame()
	w.Type("lost")
	if _, ok := w.TextCaret(); ok || len(p.text) != 5 || p.resets != 2 || w.HasText("test") {
		t.Fatal("IME remained active during resize")
	}
}

func TestAppWindowShortcutPairs(t *testing.T) {
	p, w := newAppKeyProbe(true)
	w.ClickAt(300, 230)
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
	w.TypeKey(ui.Super, ui.KeyD, "d")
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
	w.ClickAt(300, 230)
	n := len(p.keys)
	w.CodeUp(0, ui.CodeBackspace)
	w.KeyRepeat(0, ui.KeyA)
	w.Type("a")
	w.KeyUp(ui.KeyA)
	if len(p.keys) != n || len(p.text) != 0 || p.resets != 1 {
		t.Fatal("stale release or repeat after switching back")
	}
}

func TestAppWindowPhysicalFallback(t *testing.T) {
	for _, supported := range []bool{true, false} {
		p, w := newAppKeyProbe(supported)
		w.ClickAt(300, 230)
		if supported {
			w.Compose("draft", 2)
			w.Move(360, 12)
			if err := w.Click("窗口设置"); err != nil {
				t.Fatal(err)
			}
			if err := w.ChooseMenuItem("使用本机输入法"); err != nil {
				t.Fatal(err)
			}
			if p.resets != 1 || p.Surface.inputArmed || p.localIME() || w.HasText("draft") {
				t.Fatal("menu kept input active")
			}
			w.ClickAt(300, 230)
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
	p, w := newAppKeyProbe(true)
	w.SetSize(800, 528)
	w.ClickAt(380, 200)
	n := &proto.NativeWindowInfo{Width: 2160, Height: 1584, DPI: 144, WindowHints: proto.WindowHints{Cursor: proto.AppCursorText, CaretX: 540, CaretY: 780, CaretH: 24}}
	p.UpdateInputHints(n)
	w.Move(350, 200)
	for _, test := range []struct {
		mode sessionScale
		x    float32
	}{
		{sessionScaleFit, 220}, {sessionScaleFill, 200}, {sessionScaleStretch, 200}, {sessionScaleOriginal, 130},
	} {
		p.Surface.videoScale = test.mode
		w.Frame()
		r, ok := w.TextCaret()
		if !ok || r.X != test.x || r.Y+r.H/2 != 264 || w.Cursor() != ui.CursorText {
			t.Fatal("misplaced caret or cursor", test.mode, r, w.Cursor())
		}
	}
	p.Surface.videoScale = sessionScaleFit
	w.Move(10, 210)
	if w.Cursor() != ui.CursorDefault {
		t.Fatal("remote pointer in letterbox")
	}
	w.Move(340, 210)
	n.WindowHints = proto.WindowHints{Cursor: proto.AppCursorPointer}
	p.UpdateInputHints(n)
	w.Frame()
	if r, ok := w.TextCaret(); !ok || r.X != 380 || r.Y+r.H/2 != 200 || w.Cursor() != ui.CursorPointer {
		t.Fatal("custom field fallback", r, w.Cursor())
	}
	w.SetFocused(false)
	w.SetFocused(true)
	p.UpdateInputHints(n)
	w.Frame()
	if _, ok := w.TextCaret(); ok || w.Cursor() != ui.CursorDefault {
		t.Fatal("hints rearmed a blurred surface")
	}
}
