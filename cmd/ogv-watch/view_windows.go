//go:build windows && mygo_retained

package main

import (
	"slices"

	bridge "github.com/egoist/mygo/opengvbridge"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/streamhud"
)

// Signals are owned by the main thread. The video source is the only
// component the producer touches directly, even when the HUD is hidden.
type viewer struct {
	video                       bridge.RetainedVideo
	status                      *ui.Signal[string]
	visible                     *ui.Signal[bool]
	stats                       *ui.Signal[streamhud.Sample]
	fullscreen, leaveFullscreen func()
	preview                     chan previewState // demo only, one pending UI snapshot
	hidden                      chan bool         // watch only, latest window visibility
}

func newViewer() *viewer {
	return &viewer{status: ui.NewSignal("正在连接…"), visible: ui.NewSignal(true),
		stats: ui.NewSignal(streamhud.Sample{}), hidden: make(chan bool, 1)}
}

func (v *viewer) toggle() { v.visible.Set(!v.visible.Peek()) }

func (v *viewer) end(message string) {
	v.video.Close()
	v.stats.Set(streamhud.Sample{})
	v.status.Set(message)
}

// The UI is the only sender. Replace a pending snapshot rather than
// blocking on the producer or losing the final restore.
func sendLatest[T any](ch chan T, next T) {
	select {
	case <-ch:
	default:
	}
	ch <- next
}

func (v *viewer) view() {
	ui.Shortcut(0, ui.KeyH, v.toggle)
	hidden := ui.Current().WindowHidden()
	if v.preview != nil {
		paused := ui.NewSignal(false)
		ui.Shortcut(0, ui.KeySpace, func() { paused.Set(!paused.Peek()) })
		ui.Effect(func() {
			sendLatest(v.preview, previewState{paused: paused.Get(), hidden: hidden.Get()})
		})
	} else {
		ui.Effect(func() { sendLatest(v.hidden, hidden.Get()) })
	}
	ui.Shortcut(0, ui.KeyF11, func() {
		if v.fullscreen != nil {
			v.fullscreen()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if v.leaveFullscreen != nil {
			v.leaveFullscreen()
		}
	})
	fill := s.Of(s.Width(s.Fill), s.Height(s.Fill))
	ui.Box().Style(fill, s.Background(s.RGB(8, 9, 11))).Label("观看画面").OnClick(v.toggle).Children(func() {
		ui.Show(func() bool { return v.status.Get() == "" }, func() {
			ui.Image(func() ui.ImageSource { return &v.video }).Fit(ui.Contain).Style(fill).PassThrough(true)
			ui.Show(v.visible, v.hud)
		}, func() {
			ui.Column().Style(fill, s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).IgnoreInput(true).Children(func() {
				ui.Text("OpenGV   /   仅观看").Style(s.FontSize(13), s.TextColor(s.RGB(145, 187, 246)))
				ui.Text(v.status).Style(s.FontSize(15), s.TextColor(s.RGB(234, 238, 246)))
			})
		})
	})
}

// A band is just the same passive text laid out across the letterbox.
// Balance partial rows, e.g. five metrics on a still desktop become 3+2.
func hudPanel(n int, band bool) (ui.Element, s.Attr) {
	if !band {
		panel := ui.Column().Style(s.Right(streamhud.Inset), s.Bottom(streamhud.Inset), s.Width(streamhud.Width),
			s.Height(2*streamhud.Padding+n*streamhud.RowHeight), s.Padding(streamhud.Padding, streamhud.PadX))
		return panel, s.Width(s.Fill)
	}
	cols, lines := streamhud.BandGrid(n)
	panel := ui.Row().Style(s.Right(streamhud.BandInset), s.Bottom(1), s.Wrap(true), s.Justify(s.Center),
		s.Width(cols*streamhud.BandCell), s.Height(lines*streamhud.RowHeight))
	return panel, s.Of(s.Width(streamhud.BandCell), s.TextAlign(s.Center))
}

func (v *viewer) hud() {
	size := ui.Current().Size()
	mode := ui.NewMemo(func() streamhud.Layout {
		// The decoder enforces one frame size for the lifetime of this view.
		w, h := v.video.Size()
		extent := size.Get()
		return streamhud.Fit(extent.Width, extent.Height, w, h)
	})
	rows := ui.NewMemoFunc(func() []string {
		sample := v.stats.Get()
		if mode.Get().Compact {
			// Select by metric, not row index: unavailable measurements are
			// omitted, but a measured zero and the local pause label matter.
			sample.Duration, sample.Interval = "", ""
			if v.preview == nil && !sample.Preview {
				sample.Transport, sample.Resolution = "", ""
			}
		}
		return sample.Rows()
	}, slices.Equal[[]string])
	// A clock or RTT update only rebinds the labels, not the texture.
	type shape struct {
		n    int
		band bool
	}
	ui.DynamicOn(func() shape { return shape{len(rows.Get()), mode.Get().Band} }, func(k shape) {
		if k.n == 0 {
			return
		}
		panel, cell := hudPanel(k.n, k.band)
		panel.Label("会话统计").IgnoreInput(true).Style(s.Position(s.Absolute),
			s.Radius(4), s.Background(s.RGBA(0, 0, 0, streamhud.BackgroundAlpha))).Children(func() {
			for i := range k.n {
				ui.Text(func() string {
					values := rows.Get()
					if i < len(values) {
						return values[i]
					}
					return ""
				}).Style(cell, s.Height(streamhud.RowHeight), s.SingleLine(true),
					s.Font(streamhud.Font), s.FontSize(streamhud.FontSize), s.TextColor(s.RGB(255, 255, 255))).TruncateMiddle()
			}
		})
	})
}
