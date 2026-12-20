package main

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func appInputFixture() (*appWorkspace, *appProxy) {
	a := newAppWorkspace(nil, &desktopui.Session{}, newLiveInputQueue(40))
	p := &appProxy{WindowStream: proto.WindowStream{ID: 1, Stream: 2}, video: &appVideo{}}
	a.windows[p.ID] = p
	a.videos.Store(p.WindowStream, p.video)
	s := &p.view.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 6))), 800, 600
	s.OnInput = func(in desktopui.SessionInput) bool { return a.appInput(p, in) }
	s.OnInputReset = func() { a.blurApp(p) }
	a.receiveList(proto.AppWindowList{Native: true, TextInput: true})
	return a, p
}

func appClick() desktopui.SessionInput {
	return desktopui.SessionInput{Inside: true, X: -1, Y: 70000, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}}
}

func TestAppWindowInputMappingAndPressure(t *testing.T) {
	a, p := appInputFixture()
	in := p.view.Surface.OnInput
	key := func(kind ui.InputKind, code ui.KeyCode, repeat bool) bool {
		return in(desktopui.SessionInput{Event: ui.InputEvent{Kind: kind, Code: code, Repeat: repeat}})
	}
	table, err := keymap.Parse([]string{"W=Up"})
	if err != nil {
		t.Fatal(err)
	}
	a.input.setKeymap(table)
	relative := appClick()
	relative.Rel = true
	if key(ui.InputKeyDown, ui.CodeKeyW, false) || in(relative) || !in(appClick()) || len(a.requests) != 1 {
		t.Fatal("only an absolute left click can arm a proxy")
	}
	click := <-a.requests
	if click.X != 0 || click.Y != 65535 || click.reset == nil || !a.currentAppRequest(click) {
		t.Fatal("unbounded click or missing desktop reset")
	}
	if !key(ui.InputKeyDown, ui.CodeKeyW, false) || !key(ui.InputKeyDown, ui.CodeArrowUp, false) || len(a.requests) != 1 {
		t.Fatal("two physical keys pressed a shared target twice")
	}
	down := proto.InputEvent{Type: proto.InKey, P1: 0x26, P2: 0x48, P3: 1, P4: 1}
	if (<-a.requests).Event != down || len(a.input.heldMapping) != 0 {
		t.Fatal("wrong key mapping or polluted desktop key state")
	}
	a.input.setKeymap(keymap.Table{})
	key(ui.InputKeyUp, ui.CodeArrowUp, false)
	if len(a.requests) != 0 {
		t.Fatal("released a target still held by W")
	}
	for range 500 {
		key(ui.InputKeyDown, ui.CodeKeyW, true)
	}
	key(ui.InputKeyUp, ui.CodeKeyW, false)
	if len(a.requests) < 2 || len(a.requests) > 10 || len(a.overflow) != 0 {
		t.Fatal("lost repeats or starved the final key up")
	}
	for len(a.requests) > 1 {
		if q := <-a.requests; q.Event != down || !a.currentAppRequest(q) {
			t.Fatal("mapping edit changed a held repeat")
		}
	}
	down.P3 = 0
	if (<-a.requests).Event != down || len(p.keys.heldMapping) != 0 {
		t.Fatal("lost mapped release")
	}
}

func TestAppWindowIMEFocusAndRetirement(t *testing.T) {
	a, p := appInputFixture()
	w := newControllerWindow(t, p.view.View, 800, 600)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 300, Y: 200})
	w.Compose("ni", 2)
	w.CodeDown(0, ui.CodeSpace)
	w.CodeUp(0, ui.CodeSpace)
	w.Type("你🙂")
	w.Compose("", 0)
	var commit appRequest
	for len(a.requests) > 0 {
		q := <-a.requests
		if q.Op == proto.WindowText {
			if commit.Op != 0 {
				t.Fatal("duplicate commit")
			}
			commit = q
		} else if q.Op != proto.WindowInput || q.Event.Type == proto.InKey {
			t.Fatal("composition leaked as physical keys")
		}
	}
	if commit.Text != "你🙂" || !a.currentAppRequest(commit) || a.input.count != 0 {
		t.Fatal("commit routed outside clicked proxy")
	}
	w.SetFocused(false)
	w.SetFocused(true)
	w.Type("late")
	if len(a.requests) != 1 || (<-a.requests).Op != proto.WindowBlur || a.currentAppRequest(commit) {
		t.Fatal("lost blur or forwarded a stale composition")
	}
	w.ClickAt(ui.Point{X: 300, Y: 200})
	if a.currentAppRequest(commit) {
		t.Fatal("refocus revived a queued commit")
	}
	for len(a.requests) > 0 {
		<-a.requests
	}
	p.timer = time.NewTimer(time.Hour)
	a.view.Opened = []desktopui.AppWindowPreview{{WindowStream: p.WindowStream, Frame: p.view.Surface.Frame}}
	a.view.Tiled = true
	send := p.view.OnText
	send("cancel")
	if len(a.requests) != 1 {
		t.Fatal("refocus did not accept a fresh commit")
	}
	last := <-a.requests
	a.receiveList(proto.AppWindowList{Denied: true})
	a.endApp(p, "")
	a.wakeAppNow(p)
	send("revoked")
	if !p.view.Surface.Ended || p.view.Surface.Frame != nil || p.video.active() || p.timer != nil ||
		p.focus != nil || a.textInput || a.native || a.view.Tiled || len(a.view.Opened)+len(a.windows) != 0 ||
		a.currentAppRequest(last) || len(a.requests) != 1 || (<-a.requests).Op != proto.WindowClose {
		t.Fatal("retirement kept a stream alive or failed to close exactly once")
	}
}

// Use the actual two control writers, but no network or OS input.
type appInputWire struct {
	nat.DesktopLink
	writes chan nat.DesktopMessage
}

func (w *appInputWire) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	select {
	case w.writes <- nat.DesktopMessage{Type: typ, Payload: body}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestAppWindowDesktopReleaseBeforeClick(t *testing.T) {
	a, p := appInputFixture()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	wire := &appInputWire{writes: make(chan nat.DesktopMessage, 8)}
	link := &liveLink{desktop: wire, desktopCtx: ctx, presenter: &livePresenter{apps: a}, input: a.input}
	done := make(chan error, 2)
	go func() { done <- link.runAppWindows(ctx) }()
	go func() { done <- a.input.run(ctx, link) }()
	defer func() { cancel(); <-done; <-done }()
	read := func(typ uint32) []byte {
		t.Helper()
		select {
		case m := <-wire.writes:
			if m.Type != typ {
				t.Fatalf("unexpected control message %d, want %d", m.Type, typ)
			}
			return m.Payload
		case <-ctx.Done():
			t.Fatal("control writer stalled")
			return nil
		}
	}
	readKey := func(down int32) {
		t.Helper()
		if ev, err := proto.ParseInputEvent(read(proto.CtrlInputEvent)); err != nil || ev.P1 != 'W' || ev.P3 != down {
			t.Fatalf("desktop key: %+v, %v", ev, err)
		}
	}
	readApp := func(op byte) proto.AppWindowRequest {
		t.Helper()
		q, err := proto.ParseAppWindowRequest(read(proto.CtrlAppWindowRequest)[4:])
		if err != nil || q.Op != op || q.WindowStream != p.WindowStream {
			t.Fatalf("window event: %+v, want op %d: %v", q, op, err)
		}
		return q
	}
	a.input.handle(desktopui.SessionInput{Event: ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeKeyW}})
	readKey(1)
	a.appInput(p, appClick())
	readKey(0)
	readApp(proto.WindowInput)
	// Revoke a commit while the writer is blocked; a second click on the
	// same stream must not be able to restore the first focus interval.
	link.writeMu.Lock()
	p.view.OnText("stale")
	a.blurApp(p)
	a.appInput(p, appClick())
	p.view.OnText("fresh")
	link.writeMu.Unlock()
	readApp(proto.WindowBlur)
	readApp(proto.WindowInput)
	if readApp(proto.WindowText).Text != "fresh" {
		t.Fatal("sent a stale commit")
	}
	a.endApp(p, "")
	readApp(proto.WindowClose)
}
