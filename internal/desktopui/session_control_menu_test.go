package desktopui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func controlMenuRow(t *testing.T, w *testWindow, name string) ui.Rect {
	t.Helper()
	r, ok := w.Find(name)
	if !ok || r.Empty() {
		t.Fatalf("missing control menu row %q", name)
	}
	return r
}

func openControlPolicy(t *testing.T, w *testWindow) {
	t.Helper()
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	w.MoveTo(controlMenuRow(t, w, "画质").Center())
	w.MoveTo(controlMenuRow(t, w, "适应策略").Center())
}

func TestSessionControlMenuCrossing(t *testing.T) {
	for _, size := range [][2]int{
		{1280, 720}, {784, 462}, {641, 360}, {640, 360}, {568, 320}, {512, 288},
		{480, 270}, {479, 270}, {418, 240}, {417, 240}, {320, 240}, {280, 240},
	} {
		width, height := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
			s := fixtureQualitySession()
			var selected string
			s.OnAutomaticQuality = func(p string) bool { selected += p; return true }
			w := newTestWindow(t, s.View, width, height)
			w.SetScale(1.25)
			if err := w.Click("控制中心"); err != nil {
				t.Fatal(err)
			}
			opener := controlMenuRow(t, w, "画质")
			w.MoveTo(opener.Center())
			policy := controlMenuRow(t, w, "适应策略")
			// Cross the next row, including a sample slightly backwards.
			// On short windows the submenu has shifted upwards.
			cross := func(from, to ui.Rect, keep string) {
				t.Helper()
				p := from.Center()
				d := (to.Center().X - p.X) / 10
				h := from.H
				if to.Center().Y < p.Y {
					h = -h
				}
				for _, pt := range []ui.Point{
					{X: p.X + d, Y: p.Y + h*.46},
					{X: p.X + d*.97, Y: p.Y + h*.85},
					{X: p.X + 2*d, Y: p.Y + h*1.1},
					{X: p.X + 4*d, Y: p.Y + h*1.4},
					to.Center(),
				} {
					w.MoveTo(pt)
					w.Advance(10 * time.Millisecond)
					if _, ok := w.Find(keep); !ok {
						t.Fatalf("%s lost at %v on the way from %v to %v", keep, pt, from, to)
					}
				}
			}
			cross(opener, policy, "适应策略")
			target := controlMenuRow(t, w, "画质优先")
			for label, row := range map[string]ui.Rect{"画质": opener, "适应策略": policy, "画质优先": target} {
				checkControlRow(t, label, row, width, height)
			}
			if policy.X+policy.W > opener.X || (width >= 418 && target.X+target.W > policy.X) || (width < 418 && target.X < policy.X+policy.W) {
				t.Fatalf("unexpected columns: %v %v %v", opener, policy, target)
			}
			cross(policy, target, "画质优先")
			w.Advance(500 * time.Millisecond)
			w.ClickAt(target.Center())
			if selected != "Quality" || s.menuOpen {
				t.Fatalf("selected %q open %t", selected, s.menuOpen)
			}
		})
	}
}

func TestSessionControlMenuSwitch(t *testing.T) {
	for _, width := range []int{960, 320} {
		for _, mode := range []string{"click", "pause", "reverse", "vertical", "change submenu"} {
			t.Run(fmt.Sprintf("%d/%s", width, mode), func(t *testing.T) {
				s := fixtureQualitySession()
				s.OnAutomaticQuality = func(string) bool { t.Fatal("unexpected policy change"); return false }
				var rate int32
				s.OnQualitySettings = func(k, _ int32, _ uint32) { rate += k }
				w := newTestWindow(t, s.View, width, 360)
				openControlPolicy(t, w)
				preset := controlMenuRow(t, w, "原画").Center()
				target := controlMenuRow(t, w, "画质优先").Center()
				p := preset
				if mode != "vertical" {
					p.X += (target.X - preset.X) / 4
					w.MoveTo(p)
					controlMenuRow(t, w, "画质优先")
				}
				switch mode {
				case "pause":
					w.Advance(500 * time.Millisecond)
				case "reverse":
					// Several small samples add up to a deliberate turn.
					for range 3 {
						p.X -= (target.X - preset.X) / 40
						w.MoveTo(p)
					}
				case "vertical":
					w.MoveTo(preset)
				case "change submenu":
					p.Y = controlMenuRow(t, w, "帧率").Center().Y
					w.MoveTo(p)
					controlMenuRow(t, w, "60 fps")
					return
				}
				if mode != "click" {
					if _, ok := w.Find("画质优先"); ok {
						t.Fatal("policy still open after switching rows")
					}
				}
				w.ClickAt(p)
				if rate != 30000 || s.menuOpen {
					t.Fatalf("preset click: rate %d menu %v", rate, s.menuOpen)
				}
			})
		}
	}
}

func TestSessionControlMenuRouting(t *testing.T) {
	for _, width := range []int{960, 320} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s := fixtureQualitySession()
			var selected string
			s.OnAutomaticQuality = func(p string) bool { selected += p; return true }
			w := newTestWindow(t, s.View, width, 360)
			for _, option := range sessionAdaptationPolicies {
				openControlPolicy(t, w)
				row := controlMenuRow(t, w, option.label)
				main := controlMenuRow(t, w, "安全")
				covered := row.Center().X >= main.X && row.Center().X < main.X+main.W
				if covered != (width == 320) {
					t.Fatalf("bad overlap: %v vs %v", row, main)
				}
				w.MoveTo(row.Center())
				w.Advance(time.Second)
				w.ClickAt(row.Center())
				if selected != option.policy || s.menuOpen {
					t.Fatalf("clicked %s got %q, menu=%v", option.label, selected, s.menuOpen)
				}
				selected = ""
			}
			// An exposed first-level command still owns its original position.
			openControlPolicy(t, w)
			w.MoveTo(controlMenuRow(t, w, "均衡").Center())
			name, child := "安全", "查看连接信息"
			if width == 320 {
				name, child = "工具", "显示网络状态"
			}
			w.MoveTo(controlMenuRow(t, w, name).Center())
			w.ClickAt(controlMenuRow(t, w, child).Center())
			if s.menuOpen || selected != "" || (!s.open && !s.ShowStats) {
				t.Fatal("exposed first column did not handle the command")
			}
		})
	}
}

func TestSessionControlMenuRefresh(t *testing.T) {
	s := fixtureQualitySession()
	s.QualityAutomatic = true
	var selected string
	s.OnAutomaticQuality = func(p string) bool { selected += p; return true }
	w := newTestWindow(t, s.View, 960, 540)
	openControlPolicy(t, w)
	target := controlMenuRow(t, w, "画质优先").Center()
	w.MoveTo(target)
	s.Stats.FPS = "40.5 fps"
	s.Stats.Bitrate = "7.3 Mbps"
	s.QualityAutoReason = "调整传输码率"
	w.refresh()
	controlMenuRow(t, w, "画质优先")
	w.ClickAt(target)
	if selected != "Quality" || s.menuOpen {
		t.Fatalf("after refresh selected %q open %t", selected, s.menuOpen)
	}
}

func TestSessionControlMenuReopen(t *testing.T) {
	s := fixtureQualitySession()
	var selected string
	s.OnAutomaticQuality = func(p string) bool { selected += p; return true }
	w := newTestWindow(t, s.View, 960, 540)
	openControlPolicy(t, w)
	p := controlMenuRow(t, w, "原画").Center()
	p.X -= 50
	w.MoveTo(p)
	controlMenuRow(t, w, "画质优先")
	// Close while the aim timer is pending. Reopen from the title bar,
	// navigate by keyboard and wait past any old hover timers.
	w.Key(0, ui.KeyTab)
	if s.menuOpen {
		t.Fatal("Tab did not close the menu")
	}
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyHome)
	w.Key(0, ui.KeyDown)
	w.Key(0, ui.KeyRight)
	// Windows also focuses the disabled status row.
	if w.Focused("当前画质") {
		w.Key(0, ui.KeyDown)
	}
	w.Key(0, ui.KeyDown)
	w.Key(0, ui.KeyRight)
	w.Key(0, ui.KeyEnd)
	w.Advance(time.Second)
	controlMenuRow(t, w, "画质优先")
	w.Key(0, ui.KeyEnter)
	if selected != "Quality" || s.menuOpen {
		t.Fatalf("after reopening selected %q open %t", selected, s.menuOpen)
	}
}
