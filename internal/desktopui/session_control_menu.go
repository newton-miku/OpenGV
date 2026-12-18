package desktopui

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (l sessionControlLayout) branch(m *ui.Menu, label string, build func(*ui.Menu)) *ui.MenuItem {
	item := m.Submenu(label, func(sub *ui.Menu) {
		sub.MaxWidth(l.branchWidth).Style(style.Width(l.branchWidth))
		build(sub)
	})
	return l.withAim(item, label, l.width, sessionControlIcon+2*l.gap, l.maxHeight, true)
}

func (l sessionControlLayout) choices(m *ui.Menu, label string, rows int, mark bool, build func(*ui.Menu)) *ui.MenuItem {
	item := m.Submenu(label, func(sub *ui.Menu) {
		sub.MaxWidth(l.choiceWidth).Style(style.Width(l.choiceWidth))
		build(sub)
	})
	start := l.gap
	if mark {
		start += 12 + l.gap // MyGo's radio column
	}
	// A short list such as the policies must not shield a distant
	// sibling such as frame rate. Allow for upward placement too.
	reach := float32(rows) * l.rowHeight
	return l.withAim(item, label, l.branchWidth, start, reach, l.choiceWidth > l.width)
}

// MyGo checks the triangle to the child from the preceding mouse sample.
// Measure progress from the opener instead. Follow the furthest point so
// a little jitter is harmless but several small steps back release the row.
const (
	controlAimPause = 150 * time.Millisecond
	controlAimSlop  = 8 // DIPs
)

func (l sessionControlLayout) withAim(it *ui.MenuItem, label string, width, start, reach float32, left bool) *ui.MenuItem {
	return it.Content(func(content ui.MenuItemContent) {
		ctx := ui.Current()
		direction := float32(1)
		if left {
			direction = -1
		}
		var origin, peak float32 // increasing towards the child
		pass := ui.NewSignal(true)
		var cancel func()
		stop := func() {
			if cancel != nil {
				cancel()
				cancel = nil
			}
		}
		release := func() {
			stop()
			pass.Set(true)
		}
		ui.OnCleanup(stop)
		ui.Watch(content.Highlighted.Get, func(on, _ bool) {
			if !on {
				release()
			}
		})

		// Content starts after the icon/mark. Center the label in the
		// full row height and track moves across both margins as well.
		ui.Column().Style(style.Height(l.rowHeight), style.Justify(style.Center)).Children(func() {
			ui.Text(label).Style(style.SingleLine(true))
		})
		track := ui.Box().Style(style.Position(style.Absolute), style.Left(-start),
			style.Width(width-2*(1+sessionControlPad)), style.Height(l.rowHeight))
		track.OnHover(func(on bool) {
			if !on {
				release()
			}
		}).OnPointerMove(func(x, _ float32) {
			if !content.Highlighted.Get() {
				return
			}
			stop()
			x *= direction
			if pass.Peek() || x < peak-controlAimSlop {
				origin, peak = x, x
			}
			peak = max(peak, x)
			pass.Set(false)
		})

		// Extend only the hovered row. Its panel clips the extra hit
		// region, scrolls it with the row and stays below child popups.
		track.Children(func() {
			ui.Box().Style(style.Position(style.Absolute), style.Top(-reach), style.Left(0),
				style.Width(style.Fill), style.Height(2*reach+l.rowHeight)).
				PassThrough(pass).
				HitTest(func(x, y float32, r ui.Rect) bool {
					if top := r.Y + reach; y >= top && y < top+l.rowHeight {
						return false // The opener itself tracks the pointer.
					}
					x = (x - r.X) * direction
					dx, dy := x-origin, y-r.Center().Y
					dy = max(dy, -dy)
					return dx > 2 && x >= peak-controlAimSlop && dy <= 2*l.rowHeight+3*dx
				}).
				OnPointerMove(func(x, _ float32) {
					x *= direction
					if cancel == nil || x > peak {
						stop()
						cancel = ctx.After(controlAimPause, release)
					}
					peak = max(peak, x)
				}).
				ObserveInput(func(ev ui.InputEvent) {
					// A press is explicit. Drop the guard in capture so
					// MyGo hit-tests the real item for the press.
					if ev.Kind == ui.InputPointerDown {
						release()
					}
				})
		})
	})
}
