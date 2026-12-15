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
	rows                        *ui.Signal[[]string]
	fullscreen, leaveFullscreen func()
	preview                     chan previewState // demo only, one pending UI snapshot
}

func newViewer() *viewer {
	return &viewer{status: ui.NewSignal("正在连接…"), visible: ui.NewSignal(true), rows: ui.NewSignalFunc[[]string](nil, slices.Equal[[]string])}
}

func (v *viewer) toggle() { v.visible.Set(!v.visible.Peek()) }

func (v *viewer) end(message string) {
	v.video.Close()
	v.rows.Set(nil)
	v.status.Set(message)
}

func (v *viewer) view() {
	ui.Shortcut(0, ui.KeyH, v.toggle)
	if v.preview != nil {
		paused := ui.NewSignal(false)
		hidden := ui.Current().WindowHidden()
		ui.Shortcut(0, ui.KeySpace, func() { paused.Set(!paused.Peek()) })
		ui.Effect(func() {
			next := previewState{paused: paused.Get(), hidden: hidden.Get()}
			// The UI is the only sender. Replace a pending snapshot rather
			// than blocking on the producer or losing the final restore.
			select {
			case <-v.preview:
			default:
			}
			v.preview <- next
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

// Only a change in row count alters HUD geometry. Ticking the clock or
// updating RTT rebinds the labels, without remounting the texture.
func (v *viewer) hud() {
	ui.DynamicOn(func() int { return len(v.rows.Get()) }, func(n int) {
		if n == 0 {
			return
		}
		ui.Column().Label("会话统计").IgnoreInput(true).Style(
			s.Position(s.Absolute), s.Right(10), s.Bottom(10), s.Width(streamhud.Width),
			s.Height(2*streamhud.Padding+n*streamhud.RowHeight), s.Padding(streamhud.Padding, 6),
			s.Radius(4), s.Background(s.RGBA(0, 0, 0, streamhud.BackgroundAlpha))).Children(func() {
			for i := range n {
				ui.Text(func() string {
					rows := v.rows.Get()
					if i < len(rows) {
						return rows[i]
					}
					return ""
				}).Style(s.Width(s.Fill), s.Height(streamhud.RowHeight), s.SingleLine(true),
					s.Font(streamhud.Font), s.FontSize(streamhud.FontSize), s.TextColor(s.RGB(255, 255, 255))).TruncateMiddle()
			}
		})
	})
}
