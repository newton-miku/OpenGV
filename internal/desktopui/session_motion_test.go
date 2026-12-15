//go:build windows && opengv_input_test

package desktopui

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSessionPassivePointerRebuilds(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	builds, moves := 0, 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputPointerMove {
			moves++
		}
		return true
	}
	w := ui.NewTester(func(c *ui.Context) { builds++; s.View(c) }, 960, 640)
	w.SetFocused(true)
	w.SetWindowActive(true)
	for _, hidden := range []bool{false, true} {
		s.ResetInput()
		s.controlBarHidden = hidden
		w.MoveOnDemand(300, 301)
		w.Frame()
		for _, armed := range []bool{false, true} {
			if armed {
				w.ClickAt(300, 301)
			}
			first, before := builds, moves
			for i := 0; i < 100; i++ {
				w.MoveOnDemand(float32(351+i), 303)
			}
			count := builds - first
			t.Logf("hidden=%v armed=%v view builds=%d / moves=%d", hidden, armed, count, moves-before)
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
	w := ui.NewTester(s.View, 960, 640)
	w.SetFocused(true)
	w.SetWindowActive(true)
	w.MoveOnDemand(480, 330)
	w.MoveOnDemand(904, 580)
	if w.HasText("会话统计") {
		t.Fatal("no hover invalidation")
	}
	w.MoveOnDemand(480, 330)
	if !w.HasText("会话统计") {
		t.Fatal("corner not restored")
	}
	w.MoveOnDemand(480, 12)
	w.Advance(titleDwell)
	if !w.HasText("控制中心") {
		t.Fatal("no title invalidation")
	}
	w.MoveOnDemand(480, 330)
	if w.HasText("控制中心") {
		t.Fatal("title remained after leave")
	}
	w.Press(480, 330)
	w.MoveOnDemand(904, 580)
	if w.HasText("会话统计") {
		t.Fatal("corner obscures remote drag")
	}
	w.MoveOnDemand(480, 12)
	w.Advance(titleDwell * 2)
	if w.HasText("控制中心") {
		t.Fatal("title opened during remote drag")
	}
	w.Release(480, 12)
	w.MoveOnDemand(480, 330)
	w.MoveOnDemand(480, 12)
	w.ClickAt(480, 12)
	if presses != 2 || releases != 2 {
		t.Fatal(presses, releases)
	}
}

// Drive the normal surface tick, not Tester.Frame, which always rebuilds.
// A move can look cheap in isolation but still turn the next video update
// into a full layout, once per frame while the remote user moves a mouse.
func TestSessionPassivePointerVideo(t *testing.T) {
	s := sampleSession()
	s.setVideoScale(sessionScaleStretch)
	frame := image.NewRGBA(image.Rect(0, 0, 2, 2))
	bitmap := ui.NewBitmap(frame)
	s.Frame, s.FrameWidth, s.FrameHeight = bitmap, 2, 2
	s.ShowStats = true
	moves, builds := 0, 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputPointerMove {
			moves++
		}
		return true
	}
	var services ui.Services
	w := ui.NewTester(func(c *ui.Context) {
		builds++
		services = c.Services()
		s.View(c)
	}, 640, 400)
	w.SetFocused(true)
	w.SetWindowActive(true)
	w.ClickAt(200, 220)
	tick := func(white bool) {
		for i := 0; i < len(frame.Pix); i += 4 {
			v := byte(0)
			if white {
				v = 255
			}
			frame.Pix[i], frame.Pix[i+1], frame.Pix[i+2], frame.Pix[i+3] = v, v, v, 255
		}
		bitmap.Update(frame)
		services.VideoChanged(true)
		w.Advance(17 * time.Millisecond)
		if (w.Image().RGBAAt(210, 210).R > 200) != white {
			t.Fatal("stale video frame")
		}
	}
	tick(false)
	first, before := builds, moves
	for i := 0; i < 60; i++ {
		w.MoveOnDemand(float32(240+i), 205)
		tick(i%2 == 0)
	}
	t.Logf("60 frames with pointer motion: %d builds, %d moves", builds-first, moves-before)
	if first != builds || moves-before != 60 {
		t.Errorf("mixed video and pointer motion rebuilt the controls or lost input")
	}
	// A repaint queued *before* a passive move must also stay paint-only.
	services.VideoChanged(true)
	w.MoveOnDemand(308, 205)
	if builds != first || moves-before != 61 {
		t.Errorf("pending paint with input: builds=%d moves=%d", builds-first, moves-before)
	}
	// A non-motion input in the same batch must never be discarded.
	first = builds
	w.ModifiersBeforeMove()
	tick(true)
	if builds == first {
		t.Error("pending key-state change masked by video")
	}
	first = builds
	services.VideoChanged(false)
	w.MoveOnDemand(340, 215)
	tick(false)
	if builds == first {
		t.Error("pending UI change masked by video")
	}
}

func TestSessionPassivePointerChord(t *testing.T) {
	for _, game := range []bool{false, true} {
		for _, order := range [][3]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}, {2, 0, 1}, {1, 2, 0}, {0, 2, 1}} {
			f := newMouseFixture()
			f.controlBarHidden = true
			f.setVideoScale(sessionScaleStretch)
			w := f.w
			w.SetWindowActive(true)
			f.scene(game)
			w.ClickAt(480, 310)
			f.events = nil
			for _, b := range []int{1, 0, 2} {
				w.PressButton(b, 480, 310)
			}
			w.ReleaseButton(order[0], 480, 310)
			w.ReleaseButton(order[1], 480, 310)
			w.Move(480, 12)
			w.Advance(titleDwell * 2)
			if f.peekTitle {
				t.Errorf("recalled with a button held: %v", order)
			}
			w.ReleaseButton(order[2], 1002, -23)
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
				w.Move(400, 312)
				w.Move(480, 12)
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
			f := newMouseFixture()
			w := f.w
			w.SetWindowActive(true)
			f.scene(game)
			w.ClickAt(480, 320)
			w.PressButton(1, 480, 320)
			w.Press(480, 320)
			w.PressButton(2, 480, 320)
			f.events = nil
			if blur {
				w.SetFocused(false)
				w.SetFocused(true)
			} else {
				w.CancelPress()
			}
			w.Release(480, 320)
			w.ReleaseButton(2, 480, 320)
			w.ReleaseButton(1, 480, 320)
			if f.resets != 1 || f.inputArmed || f.mouse.gameButtons != 0 || f.mouse.captured || len(f.events) != 0 {
				t.Fatalf("game=%v blur=%v: input remained after cancel: resets=%d armed=%v buttons=%d capture=%v events=%+v", game, blur, f.resets, f.inputArmed, f.mouse.gameButtons, f.mouse.captured, f.events)
			}
			f.scene(false)
			w.ClickAt(480, 320)
			if len(f.events) != 2 || f.events[0].Event.Kind != ui.InputPointerDown || f.events[1].Event.Kind != ui.InputPointerUp {
				t.Fatalf("first click after cancel lost: %+v", f.events)
			}
		}
	}
}

func TestSessionPassivePointerChordOverTitle(t *testing.T) {
	f := newMouseFixture()
	w := f.w
	closes := 0
	f.Window.Close = func() { closes++ }
	w.SetWindowActive(true)
	w.Frame()
	w.ClickAt(480, 320)
	f.events = nil
	w.PressButton(1, 480, 320)
	// A second press over Close may neither end the session nor be
	// delivered to the peer. Releasing outside must still end the drag.
	w.Move(939, 20)
	w.ClickAt(939, 20)
	w.ReleaseButton(1, 1012, -12)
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
	w.ClickAt(939, 20)
	if closes != 1 {
		t.Fatalf("ordinary close click not restored: %d", closes)
	}
}

func TestSessionPassivePointerBlackBar(t *testing.T) {
	for _, app := range []bool{false, true} {
		f := newMouseFixture()
		w := f.w
		f.controlBarHidden = true
		v := &AppWindowView{Surface: *f.Session}
		if app {
			w = ui.NewTester(v.View, 960, 640)
			w.SetFocused(true)
		}
		w.SetWindowActive(true)
		w.Frame()
		w.Press(480, 320)
		w.Move(5, 320)
		w.PressButton(1, 5, 320)
		w.ReleaseButton(1, 5, 320)
		w.Release(5, 320)
		w.Move(480, 320)
		w.MoveOnDemand(480, 3)
		w.Advance(2 * titleDwell)
		if app && !v.barVisible || !app && !f.peekTitle {
			t.Errorf("stale press suppressed local controls after a rejected press on the black bar, app=%v", app)
		}
	}
}

func TestSessionPassivePointerResetDuringChord(t *testing.T) {
	f := newMouseFixture()
	w := f.w
	w.ClickAt(480, 320)
	w.PressButton(1, 480, 320)
	f.ResetInput()
	w.ClickAt(480, 320)
	f.events = nil
	w.Move(5, 320)
	w.ReleaseButton(1, 5, 320)
	for _, in := range f.events {
		if in.Event.Kind == ui.InputPointerUp || in.Event.Kind == ui.InputPointerMove && in.Event.Button >= 0 {
			t.Fatalf("old gesture resumed after reset: %+v", in)
		}
	}
}

func TestSessionPassivePointerRawFallback(t *testing.T) {
	f := newMouseFixture()
	w := f.w
	f.ShowStats = true
	f.scene(true)
	w.ClickAt(480, 320)
	if w.Cursor() != ui.CursorNone || w.HasText("会话统计") {
		t.Fatal("not captured")
	}
	f.MouseUnavailable() // WM_INPUT, not a normal MyGo click
	w.Advance(34 * time.Millisecond)
	if w.Cursor() == ui.CursorNone || !w.HasText("会话统计") || !w.HasText("已恢复桌面指针") {
		t.Fatal("native capture failure did not restore cursor, HUD and notice", w.Texts())
	}
}
