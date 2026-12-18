package desktopui

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

var (
	keyboardPreviewFile = flag.String("keyboard-settings-preview", "", "write a new PNG of the keyboard list (never overwrite)")
	dialogPreviewFile   = flag.String("keyboard-dialog-preview", "", "write a new PNG of the unassigned shortcut editor (never overwrite)")
)

func writeKeyboardPreview(t *testing.T, path string, img *image.RGBA) {
	t.Helper()
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// Distinguish a caption from an actually painted blue keycap. Use color ranges rather
// than implementation constants so minor theme or font changes remain possible.
func checkKeyboardCapPaint(t *testing.T, img *image.RGBA, r ui.Rect, scale float32, name string) {
	t.Helper()
	ink, fill := 0, 0
	for y := int(r.Y * scale); y < int((r.Y+r.H)*scale); y++ {
		for x := int((r.X - 2) * scale); x < int((r.X+r.W+2)*scale); x++ {
			p := img.RGBAAt(x, y)
			bluer := int(p.B)-int(p.R) > 16 && p.B > p.G && p.A == 255
			if bluer && p.R < 170 {
				ink++
			}
			if bluer && p.R >= 190 {
				fill++
			}
		}
	}
	if ink < 2 || fill < 4 {
		t.Fatalf("key %q in %+v lacks contrasting ink or cap fill (ink=%d, fill=%d)", name, r, ink, fill)
	}
}

// An accessible edit button with no painted pencil is invisible to pointer users.
func checkKeyboardPencilPaint(t *testing.T, img *image.RGBA, r ui.Rect, scale float32) {
	t.Helper()
	ink := 0
	for y := int((r.Y + 4) * scale); y < int((r.Y+r.H-4)*scale); y++ {
		for x := int((r.X + 4) * scale); x < int((r.X+r.W-4)*scale); x++ {
			p := img.RGBAAt(x, y)
			if p.A == 255 && p.R < 130 && p.G < 145 && p.B < 190 {
				ink++
			}
		}
	}
	if ink < 8 {
		t.Fatalf("pencil at %+v has no visible glyph (%d px)", r, ink)
	}
}

// Pick the text in THIS pencil's row: several actions legitimately start with Ctrl.
func checkKeyboardListCaps(t *testing.T, w *testWindow, img *image.RGBA, scale float32, pen ui.Rect, expected []string) {
	t.Helper()
	caps := make([]ui.AccessInfo, 0, len(expected))
	for _, n := range w.AccessAll() {
		r := n.Bounds
		if n.Role != ui.RoleText || n.Offscreen || r.Y+r.H/2 < pen.Y || r.Y+r.H/2 >= pen.Y+pen.H {
			continue
		}
		if len(caps) < len(expected) && n.Name == expected[len(caps)] {
			caps = append(caps, n)
		}
	}
	if len(caps) != len(expected) {
		t.Fatalf("pencil at %+v: wanted separate key labels %q, found %v", pen, expected, caps)
	}
	for i, cap := range caps {
		r := cap.Bounds
		if r.X < 0 || r.X+r.W >= pen.X || r.W <= 0 || r.H <= 0 || r.Y < pen.Y || r.Y+r.H > pen.Y+pen.H+1 {
			t.Fatalf("%q clipped or over pencil: cap=%+v pencil=%+v", cap.Name, r, pen)
		}
		checkKeyboardCapPaint(t, img, r, scale, cap.Name)
		if i == 0 {
			continue
		}
		prev := caps[i-1].Bounds
		// A neutral gap in the actual pixels separates each pair, not one wide bar behind the chord.
		gapY := int((pen.Y + pen.H/2) * scale)
		gap := false
		for x := int((prev.X+prev.W)*scale) + 1; x < int(r.X*scale); x++ {
			p := img.RGBAAt(x, gapY)
			if p.R > 242 && p.G > 242 && p.B > 242 {
				gap = true
				break
			}
		}
		if !gap {
			t.Fatalf("no visible gap between %q and %q at %g DPI scale", caps[i-1].Name, cap.Name, scale)
		}
	}
}

func TestLongestKeyboardLegendStaysInsideRow(t *testing.T) {
	bindings := shortcut.Defaults()
	bindings.Fullscreen = "Ctrl+Alt+Shift+Delete"
	for _, width := range []int{560, 920} {
		for _, scale := range []float32{1, 1.5} {
			t.Run(fmt.Sprintf("%d-%g", width, scale), func(t *testing.T) {
				a := &App{Settings: Settings{Shortcuts: bindings}, OnKeyboardPreferences: func(shortcut.Bindings, bool) error { t.Fatal("render wrote preferences"); return nil }}
				w := basicSettingsWindow(t, a, width, 680, scale)
				clickQuality(t, w, "键盘")
				pen := qualityNode(t, w, ui.RoleButton, "设置快捷键：切换全屏").Bounds
				checkKeyboardListCaps(t, w, w.Image(), scale, pen, []string{"Ctrl", "Alt", "Shift", "Delete"})
			})
		}
	}
}

func TestKeyboardFieldsVisibleAndAligned(t *testing.T) {
	for _, width := range []int{560, 920} {
		for _, scale := range []float32{1, 1.5} {
			t.Run(fmt.Sprintf("%d-%g", width, scale), func(t *testing.T) {
				a := &App{OnKeyboardPreferences: func(shortcut.Bindings, bool) error { t.Fatal("render wrote preferences"); return nil }}
				w := basicSettingsWindow(t, a, width, 680, scale)
				w.SetFocused(true)
				w.SetPreferences(ui.Preferences{Accent: s.RGB(0, 0, 0)})
				clickQuality(t, w, "键盘")
				absentControl(t, w, ui.RoleButton, "保存快捷键")
				w.MoveTo(ui.Point{X: 1, Y: 1})
				w.Frame()
				img := w.Image()
				backdropBefore := img.RGBAAt(8, 8).R
				defaults := shortcut.Defaults()
				var first ui.Rect
				for i, want := range [][]string{{"Ctrl", "Alt", "F"}, {"Ctrl", "Alt", "→"}, {"Ctrl", "Shift", "M"}, {"Ctrl", "Q"}} {
					action := shortcut.Action(i)
					absentControl(t, w, ui.RoleTextField, action.Label()+"快捷键")
					n := qualityNode(t, w, ui.RoleButton, "设置快捷键："+action.Label())
					r := n.Bounds
					if n.Disabled || n.Offscreen || n.Description != "当前快捷键："+defaults.Get(action) || r.W < 22 || r.W > 48 || r.H < 22 || r.X+r.W > float32(width) || r.Y+r.H > 680 {
						t.Fatalf("clipped, wide or inactive pencil for %q: %+v", action.Label(), n)
					}
					if i == 0 {
						first = r
					} else if r.X != first.X || r.W != first.W || r.H != first.H {
						t.Fatalf("pencils do not align: first %+v, now %+v", first, r)
					}
					checkKeyboardListCaps(t, w, img, scale, r, want)
					checkKeyboardPencilPaint(t, img, r, scale)
				}
				preview := width == 920 && scale == 1.5
				if preview {
					writeKeyboardPreview(t, *keyboardPreviewFile, img)
				}
				// An independently seeded preference mimics reopening an explicitly unassigned action.
				defaults.Fullscreen = shortcut.Unbound
				a.Settings.Shortcuts = defaults
				w.refresh()
				openKeyboardEditor(t, w, shortcut.Fullscreen)
				checkKeyboardDraft(t, w, "未设置", false)
				w.MoveTo(ui.Point{X: 1, Y: 1})
				w.Frame()
				checkKeyboardDialogLayout(t, w, width, scale, backdropBefore)
				if preview {
					writeKeyboardPreview(t, *dialogPreviewFile, w.Image())
				}
			})
		}
	}
}

func checkKeyboardDialogLayout(t *testing.T, w *testWindow, width int, scale float32, before uint8) {
	t.Helper()
	panel := qualityNode(t, w, ui.RoleDialog, shortcut.Fullscreen.Label()).Bounds
	field := qualityNode(t, w, ui.RoleButton, "录入快捷键").Bounds
	placeholder, ok := w.Find("请设置快捷键")
	inside := func(p, r ui.Rect) bool {
		return r.W > 0 && r.H > 0 && r.X >= p.X-1 && r.Y >= p.Y-1 && r.X+r.W <= p.X+p.W+1 && r.Y+r.H <= p.Y+p.H+1
	}
	if !inside(ui.Rect{W: float32(width), H: 680}, panel) || !inside(panel, field) || !ok || !inside(field, placeholder) {
		t.Fatalf("editor clips capture or placeholder: dialog=%+v field=%+v prompt=%+v", panel, field, placeholder)
	}
	if dx, dy := 2*panel.X+panel.W-float32(width), 2*panel.Y+panel.H-680; dx < -3 || dx > 3 || dy < -3 || dy > 3 {
		t.Fatalf("editor is not centered: %+v in %dx680", panel, width)
	}
	if after := w.Image().RGBAAt(8, 8).R; int(before)-int(after) < 12 {
		t.Fatalf("modal lacks a dimmed backdrop at scale %g: before=%d after=%d", scale, before, after)
	}
	var right float32
	for _, label := range []string{"保存", "重置", "取消"} {
		b := qualityNode(t, w, ui.RoleButton, label)
		r := b.Bounds
		if b.Offscreen || !inside(panel, r) || r.X < right || r.Y < field.Y+field.H {
			t.Fatalf("%q is clipped or overlaps another control: %+v", label, b)
		}
		right = r.X + r.W
	}
}
