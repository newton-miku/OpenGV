package desktopui

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSettingsTabAppearance(t *testing.T) {
	labels := []string{"常规", "安全", "高级设置", "键盘"}
	for _, scale := range []float32{1, 1.5} {
		t.Run(fmt.Sprintf("scale%g", scale), func(t *testing.T) {
			a := &App{}
			w := basicSettingsWindow(t, a, 920, 680, scale)
			// A dark Windows accent must never paint over the app-owned light tab strip.
			w.SetPreferences(ui.Preferences{Accent: s.RGB(0, 0, 0)})
			w.Frame()
			checkPixel := func(name, part string, x, y float32, want s.Color) {
				t.Helper()
				got := w.Image().RGBAAt(int(x*scale), int(y*scale))
				if got.R != want.R || got.G != want.G || got.B != want.B || got.A != want.A {
					t.Errorf("%s %s: painted #%02x%02x%02x, want #%02x%02x%02x", name, part, got.R, got.G, got.B, want.R, want.G, want.B)
				}
			}
			for active, label := range labels {
				clickQuality(t, w, label)
				w.MoveTo(ui.Point{X: 1, Y: 1})
				w.Frame()
				for i, name := range labels {
					n := qualityNode(t, w, ui.RoleButton, name)
					if n.Checked != (i == active) || n.Disabled || a.SettingsTab != active {
						t.Fatalf("select %q: %q checked=%v, settings tab=%d", label, name, n.Checked, a.SettingsTab)
					}
					r := n.Bounds
					x := r.X + r.W/2
					checkPixel(name, "background", x, r.Y+5, colPage)
					line := colTxt3
					if i == active {
						line = colBlue
					}
					checkPixel(name, "underline", x, r.Y+r.H-1.5, line)
					// Sample solid glyph ink, not colored anti-aliased edges, underline or focus ring.
					ink := colTxt2
					if i == active {
						ink = colBlue
					}
					img, found := w.Image(), false
					for py := int((r.Y + 3) * scale); !found && py < int((r.Y+r.H-6)*scale); py++ {
						for px := int((r.X + 5) * scale); px < int((r.X+r.W-5)*scale); px++ {
							p := img.RGBAAt(px, py)
							if p.R == ink.R && p.G == ink.G && p.B == ink.B && p.A == ink.A {
								found = true
								break
							}
						}
					}
					if !found {
						t.Errorf("%s label: no #%02x%02x%02x glyph ink (selected=%v)", name, ink.R, ink.G, ink.B, i == active)
					}
				}
				r := qualityNode(t, w, ui.RoleButton, label).Bounds
				x, y := r.X+r.W/2, r.Y+5
				w.MoveTo(ui.Point{X: x, Y: y})
				w.Frame()
				checkPixel(label, "hover", x, y, colBluePale)
				w.Press(ui.Point{X: x, Y: y}, 0)
				w.Frame()
				checkPixel(label, "press", x, y, colSel)
				w.Release(ui.Point{X: x, Y: y})
			}
		})
	}
}
