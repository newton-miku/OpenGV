//go:build windows && mygo_retained

package main

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	bridge "github.com/egoist/mygo/opengvbridge"
	"github.com/egoist/mygo/ui"
	"opengv/internal/streamhud"
)

func TestDemoWindowHiddenPreservesPause(t *testing.T) {
	v := newViewer()
	v.preview = make(chan previewState, 1)
	win := ui.NewTester(v.view, 400, 300)
	defer win.Close()
	check := func(want previewState) {
		t.Helper()
		select {
		case got := <-v.preview:
			if got != want {
				t.Fatalf("preview state = %+v, want %+v", got, want)
			}
		default:
			t.Fatal("missing visibility update")
		}
	}
	check(previewState{})
	win.SetWindowHidden(true)
	check(previewState{hidden: true})
	win.SetWindowHidden(false)
	win.Key(0, ui.KeySpace)
	check(previewState{paused: true})
	// The worker may be busy while both notifications arrive.
	win.SetWindowHidden(true)
	win.SetWindowHidden(false)
	check(previewState{paused: true})
	win.Key(0, ui.KeySpace)
	check(previewState{})
	if len(win.Untracked()) != 0 || len(win.StaticEffects()) != 0 {
		t.Errorf("untracked=%v static=%v", win.Untracked(), win.StaticEffects())
	}
}

func TestDemoParksClocksAndBoundsPendingFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		changes := make(chan previewState, 1)
		var ready, reports int
		var rows []string
		f := &feed{video: new(bridge.RetainedVideo), ready: func() { ready++ },
			report: func(next streamhud.Sample) { reports++; rows = next.Rows() }}
		defer f.video.Close()
		done := make(chan struct{})
		go func() { defer close(done); f.preview(ctx, changes) }()
		set := func(s previewState) {
			changes <- s
			synctest.Wait()
		}
		quiet := func() {
			t.Helper()
			frames, updates := f.decoded.Load(), reports
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if f.decoded.Load() != frames || reports != updates {
				t.Fatal("idle preview kept producing frames or HUD updates")
			}
		}
		set(previewState{hidden: true})
		quiet()
		if ready != 0 || reports != 0 || f.video.Frame(nil, nil) != nil {
			t.Fatal("generated the backdrop while initially hidden")
		}
		set(previewState{paused: true})
		still := f.video.Frame(nil, nil)
		if still == nil || !slices.Contains(rows, "预览已暂停") || !slices.Contains(rows, "0 fps") {
			t.Fatal("missing initial still or pause indicator", rows)
		}
		quiet()
		set(previewState{})
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if f.decoded.Load() != 2 || f.video.Dropped() != 0 || f.video.Frame(nil, nil) == still {
			t.Fatal("expected one fresh frame awaiting paint, not a backlog")
		}
		set(previewState{hidden: true})
		quiet()
		set(previewState{})
		time.Sleep(time.Second)
		synctest.Wait()
		if ready != 1 || f.decoded.Load() != 3 || !slices.Contains(rows, "1 fps") {
			t.Fatal("restore should resume without averaging over the idle period", rows)
		}
		f.video.Frame(nil, nil)
		set(previewState{paused: true})
		quiet()
		cancel()
		<-done
	})
}
