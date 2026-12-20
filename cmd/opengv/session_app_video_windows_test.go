package main

import (
	"image"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/nativevideo"
	"opengv/internal/proto"
)

func TestPresenterEarlyVideoLayout(t *testing.T) {
	var s desktopui.Session
	layout := bindVideoLayout(&s)
	s.OnVideoLayout(35, ui.Cover, 1.25)
	s.OnVideoLayout(35, ui.NaturalSize, 1.5)
	var top int
	var fit nativevideo.Scale
	var dpi float32
	layout.attach(func(t int, f nativevideo.Scale, d float32) { top, fit, dpi = t, f, d })
	if !s.NativeVideo || top != 53 || fit != nativevideo.Original || dpi != 1.5 {
		t.Fatalf("lost initial layout %d %d %v", top, fit, dpi)
	}
	s.OnVideoLayout(0, ui.FillBox, 2)
	if top != 0 || fit != nativevideo.Stretch || dpi != 2 {
		t.Fatal("application inset or DPI drifted")
	}
	s.OnVideoLayout(0, ui.Contain, 1)
	if fit != nativevideo.Contain {
		t.Fatal("bad default scale")
	}
}

func TestAppWindowVideoIndependentPulls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		stream := proto.WindowStream{ID: 4, Stream: 8}
		q := proto.AppWindowRequest{WindowStream: stream, Op: proto.WindowPullNative}
		frame := proto.AppWindowFrame{WindowStream: stream, Status: proto.WindowImage}
		pic := image.NewRGBA(image.Rect(0, 0, 320, 240))
		var draws, confirmed, posts int
		video := &appVideo{
			presented: func() { confirmed++ },
			submit: func(f nativevideo.Frame) bool {
				if f.Width != 320 || f.Height != 240 || &f.RGBA[0] != &pic.Pix[0] {
					t.Fatal("renderer did not receive the original picture")
				}
				draws++
				f.OnPresented()
				return true
			},
		}
		a.videos.Store(stream, video)
		video.configure(pic.Rect.Size(), false, 40*time.Millisecond, time.Time{}, func() { a.enqueue(q) })
		// Never run a UI callback during sustained playback.
		post := func(func()) { posts++ }
		for i := range 12 {
			a.deliverApp(frame, pic, post)
			time.Sleep(39 * time.Millisecond)
			if len(a.requests) != 0 {
				t.Fatal("early pull")
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if len(a.requests) != 1 || (<-a.requests).WindowStream != stream || draws != i+1 || confirmed != draws || posts != 0 {
				t.Fatal("blocked UI interrupted presentation or polling")
			}
		}
		idle := proto.AppWindowFrame{WindowStream: stream, Status: proto.WindowIdle}
		a.deliverApp(idle, nil, post)
		// Blur, minimize and repeated WM_SIZING can all land between
		// the last reply and the only scheduled pull.
		for range 3 {
			video.interrupt()
		}
		time.Sleep(40 * time.Millisecond)
		synctest.Wait()
		if len(a.requests) != 1 || (<-a.requests).AppWindowRequest != q || posts != 0 || draws != 12 {
			t.Fatal("interrupt lost or duplicated the only scheduled pull")
		}
		a.deliverApp(idle, nil, post)
		time.Sleep(time.Second)
		synctest.Wait()
		if posts != 1 || len(a.requests) != 0 {
			t.Fatal("the next idle reply did not return polling to the UI")
		}
		video.configure(pic.Rect.Size(), false, 40*time.Millisecond, time.Time{}, func() { a.enqueue(q) })
		a.deliverApp(frame, pic, post)
		if !video.cancel(true) || video.cancel(true) {
			t.Fatal("timer not retired exactly once")
		}
		a.deliverApp(frame, pic, post)
		time.Sleep(time.Second)
		synctest.Wait()
		if draws != 13 || len(a.requests) != 0 {
			t.Fatal("late submit or poll after closing")
		}
	})
}

func TestAppWindowVideoSubmitReentry(t *testing.T) {
	a := newAppWorkspace(nil, &desktopui.Session{}, nil)
	frame := proto.AppWindowFrame{WindowStream: proto.WindowStream{ID: 2, Stream: 3}, Status: proto.WindowImage}
	pic := image.NewRGBA(image.Rect(0, 0, 8, 8))
	v := &appVideo{}
	var shown, failed int
	v.presented = func() {
		if v.notePresented() {
			shown++
		}
	}
	v.failed = func(error) { failed++; v.cancel(true) }
	v.submit = func(f nativevideo.Frame) bool {
		// Fail without hanging the test if a synchronous renderer would
		// deadlock in notePresented or cancel.
		if !v.mu.TryLock() {
			t.Fatal("submit called with the video lock held")
		}
		v.mu.Unlock()
		if shown == 0 {
			f.OnPresented()
		} else {
			f.OnFailure(nativevideo.ErrShared)
		}
		return true
	}
	a.videos.Store(frame.WindowStream, v)
	for range 3 {
		a.deliverApp(frame, pic, func(func()) {})
	}
	if shown != 1 || failed != 1 || v.wasPresented() {
		t.Fatalf("render callbacks after synchronous close: shown=%d failed=%d", shown, failed)
	}
}

func TestAppWindowVideoMetadataAndRetirement(t *testing.T) {
	stream := proto.WindowStream{ID: 3, Stream: 6}
	a := newAppWorkspace(nil, &desktopui.Session{}, nil)
	pic := image.NewRGBA(image.Rect(0, 0, 320, 240))
	size := pic.Rect.Size()
	v := &appVideo{submit: func(nativevideo.Frame) bool { t.Fatal("late video submission"); return false }}
	v.configure(size, false, time.Hour, time.Time{}, func() {})
	defer v.cancel(true)
	for _, f := range []proto.AppWindowFrame{
		{Status: proto.WindowImage, Native: &proto.NativeWindowInfo{}},
		{Status: proto.WindowIdle, InputBlocked: true},
		{Status: proto.WindowResizing}, {Status: proto.WindowUnavailable},
		{Status: proto.WindowMinimized}, {Status: proto.WindowGone},
	} {
		if v.steady(f, size) {
			t.Fatal("elided UI change", f.Status)
		}
	}
	frame := proto.AppWindowFrame{WindowStream: stream, Status: proto.WindowImage}
	if v.steady(frame, image.Pt(320, 238)) {
		t.Fatal("size change elided")
	}
	v.configure(size, false, time.Hour, time.Now().Add(-time.Second), func() {})
	if v.steady(frame, size) {
		t.Fatal("missed picker refresh")
	}
	a.videos.Store(stream, v)
	a.deliverApp(frame, pic, func(func()) { v.cancel(true) })
	newer := &appProxy{WindowStream: proto.WindowStream{ID: 3, Stream: 7}}
	a.windows[3] = newer
	old := &appProxy{WindowStream: stream}
	a.firstAppFrame(old)
	a.failAppVideo(old)
	if newer.presented || old.presented || newer.view.Surface.Ended || len(a.requests) != 0 {
		t.Fatal("old presentation or failure reached replacement window")
	}
	thumb := appThumbnail(pic)
	if thumb.Rect.Dx() > 192 || thumb.Rect.Dy() > 108 || &thumb.Pix[0] == &pic.Pix[0] {
		t.Fatal("picker retained a full-sized picture")
	}
}

type appTestActivity struct{ focused, minimized bool }

func (w appTestActivity) IsFocused() bool   { return w.focused }
func (w appTestActivity) IsMinimized() bool { return w.minimized }

func TestFirstAppFrameWaitsForAppliedSizeAndFocus(t *testing.T) {
	focused := appTestActivity{focused: true}
	for _, presentFirst := range []bool{false, true} {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		p := &appProxy{WindowStream: proto.WindowStream{ID: 9, Stream: 1}, video: &appVideo{}}
		a.windows[p.ID] = p
		s := &p.view.Surface
		apply := func() { s.FrameWidth, s.FrameHeight = 320, 240 }
		present := func() {
			if !p.video.notePresented() || p.video.notePresented() {
				t.Fatal("expected exactly one first Present per stream")
			}
		}
		first, second := apply, present
		if presentFirst {
			first, second = present, apply
		}
		first()
		// No real window. Even a focus event must stop before querying it
		// when only one half of the first-frame handshake has arrived.
		a.wakeAppNow(p)
		if p.presented || a.desktopParked || p.canParkDesktop(focused) {
			t.Fatalf("premature desktop parking, Present first=%t", presentFirst)
		}
		second()
		if !p.canParkDesktop(focused) || p.canParkDesktop(appTestActivity{}) ||
			p.canParkDesktop(appTestActivity{focused: true, minimized: true}) {
			t.Fatal("only a focused, restored window can park the desktop")
		}
		s.DisplayBusy = true
		if p.canParkDesktop(focused) {
			t.Fatal("resizing proxy parked the desktop")
		}
		s.DisplayBusy = false
		p.presented = true
		if p.canParkDesktop(focused) {
			t.Fatal("repeated focus could park the desktop again")
		}
		p.presented = false
		a.retireAppVideo(p)
		if p.video.notePresented() || p.canParkDesktop(focused) {
			t.Fatal("retired render callback parked the desktop")
		}
	}
}

func TestAppWindowVideoPollingCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		post := func(func()) { t.Fatal("steady polling needed the UI") }
		idle := func(p *appProxy) {
			a.deliverApp(proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowIdle}, nil, post)
		}
		for i, activity := range []appTestActivity{{focused: true}, {}, {minimized: true}} {
			p := &appProxy{WindowStream: proto.WindowStream{ID: uint64(i + 1), Stream: 7}, video: &appVideo{}}
			a.windows[p.ID] = p
			a.videos.Store(p.WindowStream, p.video)
			q := proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPullNative}
			p.view.Surface.FrameWidth, p.view.Surface.FrameHeight = 320, 240
			p.video.notePresented()
			a.configureAppPoll(p, q, activity)
			idle(p)
		}
		// No UI callbacks, immediate idle replies. Each tick is a common
		// divisor of the foreground, background and minimized intervals.
		for ms := 20; ms <= 2000; ms += 20 {
			time.Sleep(20 * time.Millisecond)
			synctest.Wait()
			var pulls [3]int
			for len(a.requests) != 0 {
				q := <-a.requests
				p := a.windows[q.ID]
				if p == nil || q.WindowStream != p.WindowStream || q.Op != proto.WindowPullNative || q.Width != 0 || q.Height != 0 {
					t.Fatal("repeat changed stream or replayed a resize")
				}
				pulls[p.ID-1]++
				idle(p)
			}
			for i, interval := range []int{40, 140, 1000} {
				if pulls[i] > 1 || (pulls[i] == 1) != (ms%interval == 0) {
					t.Fatalf("at %dms, stream %d pulled %d times, interval %dms", ms, i+1, pulls[i], interval)
				}
			}
		}
		for _, p := range a.windows {
			a.retireAppVideo(p)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if len(a.requests) != 0 {
			t.Fatal("poll survived stream retirement")
		}
	})
}

func TestAppWindowWakeTakesSteadyTimerOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		p := &appProxy{WindowStream: proto.WindowStream{ID: 11, Stream: 9}, video: &appVideo{}, native: true}
		a.windows[p.ID] = p
		a.videos.Store(p.WindowStream, p.video)
		q := proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPullNative}
		idle := proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowIdle}
		for _, fired := range []bool{false, true} {
			p.video.configure(image.Pt(320, 240), false, time.Second, time.Time{}, func() { a.enqueue(q) })
			posts := 0
			post := func(func()) { posts++ }
			a.deliverApp(idle, nil, post)
			if fired {
				time.Sleep(time.Second)
				synctest.Wait()
			} else {
				p.video.interrupt()
			}
			a.wakeAppNow(p) // restore
			a.wakeAppNow(p) // focus
			if len(a.requests) != 1 || (<-a.requests).AppWindowRequest != q || posts != 0 {
				t.Fatalf("expected exactly one immediate pull, timer fired=%t", fired)
			}
			a.deliverApp(idle, nil, post)
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if len(a.requests) != 0 || posts != 1 {
				t.Fatalf("stale minimized cadence after wake, timer fired=%t", fired)
			}
		}
	})
}

func TestAppWindowPollSurvivesWMSizing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		p := &appProxy{WindowStream: proto.WindowStream{ID: 30, Stream: 1}, video: &appVideo{}, native: true}
		a.windows[p.ID] = p
		a.videos.Store(p.WindowStream, p.video)
		p.view.Surface.FrameWidth, p.view.Surface.FrameHeight = 320, 240
		p.video.notePresented()
		q := proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPullNative}
		idle := proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowIdle}
		focused := appTestActivity{focused: true}
		a.configureAppPoll(p, q, focused)
		p.resizeGesture(false) // WM_EXITSIZEMOVE after a move only
		if p.size.changed || !p.video.steady(idle, image.Point{}) {
			t.Fatal("moving interrupted steady polling")
		}
		for range 3 {
			time.Sleep(10 * time.Millisecond)
			p.resizeGesture(true) // WM_SIZING
		}
		if !p.size.dragging || !p.size.changed || len(a.requests) != 0 {
			t.Fatal("WM_SIZING lost the gesture or issued an extra pull")
		}
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()
		if len(a.requests) != 1 || (<-a.requests).AppWindowRequest != q || p.video.steady(idle, image.Point{}) {
			t.Fatal("resize stalled or failed to hand the next reply to the UI")
		}
		p.size.changed = false // UI sent an intermediate size
		p.resizeGesture(false)
		a.configureAppPoll(p, q, focused)
		if p.size.dragging || !p.size.changed || p.video.steady(idle, image.Point{}) {
			t.Fatal("lost the final resize")
		}
		p.size.changed = false
		resize := q
		resize.Width, resize.Height = 480, 300
		a.configureAppPoll(p, resize, focused)
		if p.video.steady(idle, image.Point{}) {
			t.Fatal("resize hint eligible for automatic repeat")
		}
		a.configureAppPoll(p, q, focused)
		if !p.video.steady(idle, image.Point{}) {
			t.Fatal("plain pulls did not resume after sizing")
		}
		a.retireAppVideo(p)
	})
}

func TestAppWindowPollPostedBeforeRestoreAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		p := &appProxy{WindowStream: proto.WindowStream{ID: 42, Stream: 1}, video: &appVideo{}}
		a.windows[p.ID] = p
		a.videos.Store(p.WindowStream, p.video)
		posted := make(chan func(), 1)
		fire := func() func() {
			a.scheduleAppPoll(p, time.Second, func(fn func()) { posted <- fn })
			time.Sleep(time.Second)
			synctest.Wait()
			return <-posted
		}
		old := fire()
		a.wakeAppNow(p)
		if len(a.requests) != 1 || (<-a.requests).WindowStream != p.WindowStream {
			t.Fatal("restore did not take the posted poll")
		}
		next := fire()
		old()
		if p.timer == nil || len(a.requests) != 0 {
			t.Fatal("old UI callback consumed the new poll")
		}
		a.retireAppVideo(p)
		next()
		a.wakeAppNow(p)
		if p.timer != nil || len(a.requests) != 0 {
			t.Fatal("retired UI timer restarted polling")
		}
	})
}

func TestAppWindowVideoReplacedDuringDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		key := proto.WindowStream{ID: 12, Stream: 5}
		old := &appProxy{WindowStream: key, video: &appVideo{}}
		old.video.submit = func(nativevideo.Frame) bool { t.Fatal("submitted to the old renderer"); return false }
		old.view.Surface.FrameWidth, old.view.Surface.FrameHeight = 8, 8
		old.video.notePresented()
		a.windows[key.ID] = old
		a.videos.Store(key, old.video)
		q := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowPull}
		a.configureAppPoll(old, q, appTestActivity{})
		if !old.video.steady(proto.AppWindowFrame{WindowStream: key, Status: proto.WindowIdle}, image.Point{}) {
			t.Fatal("missing old background timer")
		}

		// Even reusing the entire stream key cannot transfer a pending
		// thumbnail, timer or native callback to a different instance.
		replacement := &appProxy{WindowStream: key, video: &appVideo{}}
		frame := proto.AppWindowFrame{WindowStream: key, Status: proto.WindowImage, InputBlocked: true}
		var queued func()
		a.deliverApp(frame, image.NewRGBA(image.Rect(0, 0, 8, 8)), func(fn func()) {
			queued = fn
			a.windows[key.ID] = replacement
			a.videos.Store(key, replacement.video)
		})
		if queued == nil {
			t.Fatal("missing metadata dispatch")
		}
		queued()
		a.firstAppFrame(old)
		a.failAppVideo(old)
		a.wakeAppNow(old)
		time.Sleep(time.Second)
		synctest.Wait()
		a.retireAppVideo(old)
		if current, _ := a.videos.Load(key); current != replacement.video || replacement.view.InputBlocked ||
			replacement.view.Surface.Ended || replacement.presented || len(a.requests) != 0 {
			t.Fatal("stale delivery, poll or cleanup reached replacement")
		}
		a.pull(replacement)
		if len(a.requests) != 1 || (<-a.requests).AppWindowRequest != q {
			t.Fatal("replacement lost its independent pull")
		}
	})
}

func TestAppWindowVideoCloseDuringSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAppWorkspace(nil, &desktopui.Session{}, nil)
		p := &appProxy{WindowStream: proto.WindowStream{ID: 15, Stream: 4}, video: &appVideo{}}
		a.windows[p.ID] = p
		a.videos.Store(p.WindowStream, p.video)
		pic := image.NewRGBA(image.Rect(0, 0, 8, 8))
		frame := proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowImage}
		started, resume := make(chan struct{}), make(chan struct{})
		v := p.video
		v.presented = func() {
			if v.notePresented() {
				t.Error("retired renderer reported first Present")
			}
		}
		v.submit = func(f nativevideo.Frame) bool {
			close(started)
			<-resume
			f.OnPresented()
			return true
		}
		repeat := func() { t.Error("retired renderer repeated a pull") }
		v.configure(pic.Rect.Size(), false, time.Second, time.Time{}, repeat)
		post := func(func()) { t.Error("unexpected UI work") }
		go a.deliverApp(frame, pic, post)
		<-started
		a.retireAppVideo(p)
		close(resume)
		synctest.Wait()
		v.configure(pic.Rect.Size(), false, time.Second, time.Time{}, repeat)
		a.deliverApp(frame, pic, post)
		a.failAppVideo(p)
		a.wakeAppNow(p)
		a.pull(p)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if v.wasPresented() || v.steady(frame, pic.Rect.Size()) || len(a.requests) != 0 {
			t.Fatal("close did not permanently stop polling")
		}
	})
}
