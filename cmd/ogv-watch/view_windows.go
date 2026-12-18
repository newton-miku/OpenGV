//go:build windows && mygo_retained

package main

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"opengv/internal/nativevideo"
	"opengv/internal/streamhud"
)

// MyGo owns the controls and HUD. The producer submits directly to the
// native renderer, independently of MyGo's repaint clock.
type videoSurface interface {
	Submit(nativevideo.Frame) bool
	SetLayout(int, nativevideo.Scale, float32)
	SetMinimized(bool)
	Redraw()
	Clear()
	Close()
}

type viewer struct {
	video                       videoSurface
	minimized                   bool    // UI thread, including before the renderer is attached
	source                      ui.Size // fixed for this session, UI thread only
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

func (v *viewer) attach(video videoSurface) {
	v.video = video
	video.SetLayout(0, nativevideo.Contain, 1)
	// NativeHandle may run the first view before New returns a renderer.
	video.SetMinimized(v.minimized)
}

func (v *viewer) start(width, height int) {
	v.source = ui.Size{Width: float32(width), Height: float32(height)}
	v.status.Set("")
}

func (v *viewer) toggle() { v.visible.Set(!v.visible.Peek()) }

func (v *viewer) end(message string) {
	v.video.Clear()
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
	window := ui.Current()
	// Transparent window chrome alone still leaves MyGo's theme behind the HUD.
	window.Root().Style(s.Background(s.Transparent))
	hidden, size, scale := window.WindowHidden(), window.Size(), window.Scale()
	ui.Effect(func() {
		v.minimized = hidden.Get()
		if v.video != nil {
			v.video.SetMinimized(v.minimized)
		}
		if v.preview == nil {
			sendLatest(v.hidden, v.minimized)
		}
	})
	// Resize the native picture even when the HUD is hidden or the stream
	// is paused. The renderer reads physical client bounds from the HWND.
	ui.Effect(func() {
		if !hidden.Get() && v.status.Get() == "" && v.video != nil {
			_ = size.Get()
			_ = scale.Get()
			v.video.Redraw()
		}
	})
	if v.preview != nil {
		paused := ui.NewSignal(false)
		ui.Shortcut(0, ui.KeySpace, func() { paused.Set(!paused.Peek()) })
		ui.Effect(func() {
			sendLatest(v.preview, previewState{paused: paused.Get(), hidden: hidden.Get()})
		})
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
	ui.Box().Style(fill).Label("观看画面").OnClick(v.toggle).Children(func() {
		ui.Show(func() bool { return v.status.Get() == "" }, func() {
			ui.Show(v.visible, v.hud)
		}, func() {
			ui.Column().Style(fill, s.Background(s.RGB(8, 9, 11)), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).IgnoreInput(true).Children(func() {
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
		extent := size.Get()
		return streamhud.Fit(extent.Width, extent.Height, v.source.Width, v.source.Height)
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
	// A clock or RTT update only rebinds the labels.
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
