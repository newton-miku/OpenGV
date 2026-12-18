//go:build windows && opengv_input_test

package desktopui

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSessionPassivePointerRebuilds(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	moves := 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == InputPointerMove {
			moves++
		}
		return true
	}
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.SetWindowActive(true)
	for _, hidden := range []bool{false, true} {
		s.ResetInput()
		s.controlBarHidden = hidden
		w.refresh()
		w.MoveTo(ui.Point{X: 300, Y: 301})
		for _, armed := range []bool{false, true} {
			if armed {
				w.ClickAt(ui.Point{X: 300, Y: 301})
			}
			first, before := w.Stats().Made, moves
			for i := 0; i < 100; i++ {
				w.MoveTo(ui.Point{X: float32(351 + i), Y: 303})
			}
			count := w.Stats().Made - first
			t.Logf("hidden=%v armed=%v new nodes=%d / moves=%d", hidden, armed, count, moves-before)
			if count != 0 || (armed && moves-before != 100) || (!armed && moves != before) {
				t.Errorf("motion away from overlays should not rebuild the controls or lose input")
			}
		}
	}
}

func TestSessionPassivePointerTransitions(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	s.controlBarHidden = true
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	s.setVideoScale(sessionScaleStretch)
	presses, releases := 0, 0
	s.OnInput = func(in SessionInput) bool {
		switch in.Event.Kind {
		case ui.InputPointerDown:
			presses++
		case ui.InputPointerUp:
			releases++
		}
		return true
	}
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.SetWindowActive(true)
	w.MoveTo(ui.Point{X: 480, Y: 330})
	w.MoveTo(ui.Point{X: 904, Y: 580})
	if w.HasText("会话统计") {
		t.Fatal("no hover invalidation")
	}
	w.MoveTo(ui.Point{X: 480, Y: 330})
	if !w.HasText("会话统计") {
		t.Fatal("corner not restored")
	}
	w.MoveTo(ui.Point{X: 480, Y: 12})
	w.Advance(titleDwell)
	if !w.HasText("控制中心") {
		t.Fatal("no title invalidation")
	}
	w.MoveTo(ui.Point{X: 480, Y: 330})
	if w.HasText("控制中心") {
		t.Fatal("title remained after leave")
	}
	w.Press(ui.Point{X: 480, Y: 330}, 0)
	w.MoveTo(ui.Point{X: 904, Y: 580})
	if w.HasText("会话统计") {
		t.Fatal("corner obscures remote drag")
	}
	w.MoveTo(ui.Point{X: 480, Y: 12})
	w.Advance(titleDwell * 2)
	if w.HasText("控制中心") {
		t.Fatal("title opened during remote drag")
	}
	w.Release(ui.Point{X: 480, Y: 12})
	w.MoveTo(ui.Point{X: 480, Y: 330})
	w.MoveTo(ui.Point{X: 480, Y: 12})
	w.ClickAt(ui.Point{X: 480, Y: 12})
	if presses != 2 || releases != 2 {
		t.Fatal(presses, releases)
	}
}

// A synthetic bitmap update should only repaint the picture.
// A move can look cheap in isolation but still turn the next video update
// into a full layout, once per frame while the remote user moves a mouse.
func TestSessionPassivePointerVideo(t *testing.T) {
	s := sampleSession()
	s.setVideoScale(sessionScaleStretch)
	bitmap := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	s.Frame, s.FrameWidth, s.FrameHeight = bitmap, 2, 2
	s.ShowStats = true
	moves := 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == InputPointerMove {
			moves++
		}
		return true
	}

	var mods ui.Modifiers
	w := newTestWindow(t, func() {
		ui.Watch(ui.Current().Modifiers, func(v, _ ui.Modifiers) { mods = v })
		s.View()
	}, 640, 400)
	w.SetFocused(true)
	w.SetWindowActive(true)
	w.ClickAt(ui.Point{X: 200, Y: 220})
	paint := func(white bool) {
		frame := image.NewRGBA(image.Rect(0, 0, 2, 2))
		for i := 0; i < len(frame.Pix); i += 4 {
			v := byte(0)
			if white {
				v = 255
			}
			frame.Pix[i], frame.Pix[i+1], frame.Pix[i+2], frame.Pix[i+3] = v, v, v, 255
		}
		bitmap.Update(frame)
	}
	tick := func(white bool) {
		paint(white)
		w.Frame()
		if (w.Image().RGBAAt(210, 210).R > 200) != white {
			t.Fatal("stale video frame")
		}
	}
	tick(false)
	first, before := w.Stats().Made, moves
	for i := 0; i < 60; i++ {
		w.MoveTo(ui.Point{X: float32(240 + i), Y: 205})
		tick(i%2 == 0)
	}
	t.Logf("60 frames with pointer motion: %d new nodes, %d moves", w.Stats().Made-first, moves-before)
	if first != w.Stats().Made || moves-before != 60 {
		t.Errorf("mixed video and pointer motion rebuilt the controls or lost input")
	}
	// A repaint queued *before* a passive move must also stay paint-only.
	paint(true)
	w.MoveTo(ui.Point{X: 308, Y: 205})
	if w.Stats().Made != first || moves-before != 61 {
		t.Errorf("pending paint with input: new nodes=%d moves=%d", w.Stats().Made-first, moves-before)
	}
	// HoldModifiers runs a frame of its own in v1. Queue the repaint
	// first and check that bindings still see the key-state change.
	paint(false)
	w.HoldModifiers(ui.Shift)
	w.MoveTo(ui.Point{X: 334, Y: 214})
	tick(true)
	if mods != ui.Shift {
		t.Error("pending key-state change masked by video")
	}
	s.DisplayNotice = "测试切换"
	w.ctx.Post(Refresh)
	paint(false)
	w.MoveTo(ui.Point{X: 340, Y: 215})
	tick(false)
	if !w.HasText(s.DisplayNotice) {
		t.Error("pending UI change masked by video")
	}
}

func TestSessionPassivePointerChord(t *testing.T) {
	for _, game := range []bool{false, true} {
		for _, order := range [][3]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}, {2, 0, 1}, {1, 2, 0}, {0, 2, 1}} {
			f := newMouseFixture(t)
			f.controlBarHidden = true
			f.setVideoScale(sessionScaleStretch)
			w := f.w
			w.SetWindowActive(true)
			f.scene(game)
			w.ClickAt(ui.Point{X: 480, Y: 310})
			f.events = nil
			for _, b := range []int{1, 0, 2} {
				w.PressButton(ui.Point{X: 480, Y: 310}, b, 1)
			}
			w.ReleaseButton(ui.Point{X: 480, Y: 310}, order[0])
			w.ReleaseButton(ui.Point{X: 480, Y: 310}, order[1])
			w.MoveTo(ui.Point{X: 480, Y: 12})
			w.Advance(titleDwell * 2)
			if f.peekTitle {
				t.Errorf("recalled with a button held: %v", order)
			}
			w.ReleaseButton(ui.Point{X: 1002, Y: -23}, order[2])
			keys := []int{}
			for _, in := range f.events {
				switch in.Event.Kind {
				case ui.InputPointerDown:
					keys = append(keys, 1+in.Event.Button)
				case ui.InputPointerUp:
					keys = append(keys, -1-in.Event.Button)
				default:
					continue
				}
				if in.Rel != game {
					t.Fatalf("changed mode: %+v", in)
				}
			}
			if !slices.Equal(keys, []int{2, 1, 3, -1 - order[0], -1 - order[1], -1 - order[2]}) || f.mouse.gameButtons != 0 {
				t.Errorf("game=%v release %v: unbalanced mouse buttons %v", game, order, keys)
			}
			if !game {
				w.MoveTo(ui.Point{X: 400, Y: 312})
				w.MoveTo(ui.Point{X: 480, Y: 12})
				w.Advance(titleDwell * 2)
				if !f.peekTitle {
					t.Fatal("press remained active after last up")
				}
			}
		}
	}
}

func TestSessionPassivePointerCancelChord(t *testing.T) {
	for _, game := range []bool{false, true} {
		for _, blur := range []bool{false, true} {
			f := newMouseFixture(t)
			w := f.w
			w.SetWindowActive(true)
			f.scene(game)
			w.ClickAt(ui.Point{X: 480, Y: 320})
			w.PressButton(ui.Point{X: 480, Y: 320}, 1, 1)
			w.Press(ui.Point{X: 480, Y: 320}, 0)
			w.PressButton(ui.Point{X: 480, Y: 320}, 2, 1)
			f.events = nil
			if blur {
				w.SetFocused(false)
				w.SetFocused(true)
			} else {
				w.CancelPress()
			}
			w.Release(ui.Point{X: 480, Y: 320})
			w.ReleaseButton(ui.Point{X: 480, Y: 320}, 2)
			w.ReleaseButton(ui.Point{X: 480, Y: 320}, 1)
			if f.resets != 1 || f.inputArmed || f.mouse.gameButtons != 0 || f.mouse.captured || len(f.events) != 0 {
				t.Fatalf("game=%v blur=%v: input remained after cancel: resets=%d armed=%v buttons=%d capture=%v events=%+v", game, blur, f.resets, f.inputArmed, f.mouse.gameButtons, f.mouse.captured, f.events)
			}
			f.scene(false)
			w.ClickAt(ui.Point{X: 480, Y: 320})
			if len(f.events) != 2 || f.events[0].Event.Kind != ui.InputPointerDown || f.events[1].Event.Kind != ui.InputPointerUp {
				t.Fatalf("first click after cancel lost: %+v", f.events)
			}
		}
	}
}

func TestSessionPassivePointerChordOverTitle(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	closes := 0
	f.Window.Close = func() { closes++ }
	w.SetWindowActive(true)
	w.refresh()
	w.ClickAt(ui.Point{X: 480, Y: 320})
	f.events = nil
	w.PressButton(ui.Point{X: 480, Y: 320}, 1, 1)
	// A second press over Close may neither end the session nor be
	// delivered to the peer. Releasing outside must still end the drag.
	w.MoveTo(ui.Point{X: 939, Y: 20})
	w.ClickAt(ui.Point{X: 939, Y: 20})
	w.ReleaseButton(ui.Point{X: 1012, Y: -12}, 1)
	var edges []int
	for _, in := range f.events {
		switch in.Event.Kind {
		case ui.InputPointerDown:
			edges = append(edges, 1+in.Event.Button)
		case ui.InputPointerUp:
			edges = append(edges, -1-in.Event.Button)
		}
	}
	if closes != 0 || f.resets != 0 || !slices.Equal(edges, []int{2, -2}) {
		t.Fatalf("closed=%d resets=%d edges=%v", closes, f.resets, edges)
	}
	w.ClickAt(ui.Point{X: 939, Y: 20})
	if closes != 1 {
		t.Fatalf("ordinary close click not restored: %d", closes)
	}
}

func TestSessionPassivePointerBlackBar(t *testing.T) {
	for _, app := range []bool{false, true} {
		f := newMouseFixture(t)
		w := f.w
		f.controlBarHidden = true
		v := &AppWindowView{Surface: *f.Session}
		if app {
			w = newTestWindow(t, v.View, 960, 640)
			w.SetFocused(true)
		}
		w.SetWindowActive(true)
		w.refresh()
		w.Press(ui.Point{X: 480, Y: 320}, 0)
		w.MoveTo(ui.Point{X: 5, Y: 320})
		w.PressButton(ui.Point{X: 5, Y: 320}, 1, 1)
		w.ReleaseButton(ui.Point{X: 5, Y: 320}, 1)
		w.Release(ui.Point{X: 5, Y: 320})
		w.MoveTo(ui.Point{X: 480, Y: 320})
		w.MoveTo(ui.Point{X: 480, Y: 3})
		w.Advance(2 * titleDwell)
		if app && !v.barVisible || !app && !f.peekTitle {
			t.Errorf("stale press suppressed local controls after a rejected press on the black bar, app=%v", app)
		}
	}
}

func TestSessionPassivePointerResetDuringChord(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	w.ClickAt(ui.Point{X: 480, Y: 320})
	w.PressButton(ui.Point{X: 480, Y: 320}, 1, 1)
	f.ResetInput()
	w.ClickAt(ui.Point{X: 480, Y: 320})
	f.events = nil
	w.MoveTo(ui.Point{X: 5, Y: 320})
	w.ReleaseButton(ui.Point{X: 5, Y: 320}, 1)
	for _, in := range f.events {
		if in.Event.Kind == ui.InputPointerUp || in.Event.Kind == InputPointerMove && in.Event.Button >= 0 {
			t.Fatalf("old gesture resumed after reset: %+v", in)
		}
	}
}

func TestSessionPassivePointerRawFallback(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	f.ShowStats = true
	f.scene(true)
	w.ClickAt(ui.Point{X: 480, Y: 320})
	if w.Cursor() != style.CursorNone || w.HasText("会话统计") {
		t.Fatal("not captured")
	}
	f.MouseUnavailable() // WM_INPUT, outside a MyGo handler, must request the refresh.
	w.Advance(34 * time.Millisecond)
	if w.Cursor() == style.CursorNone || !w.HasText("会话统计") || !w.HasText("已恢复桌面指针") {
		t.Fatal("native capture failure did not restore cursor, HUD and notice", w.Texts())
	}
}
