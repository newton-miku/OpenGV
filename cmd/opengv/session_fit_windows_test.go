package main

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
)

func TestSessionInitialBounds(t *testing.T) {
	rect := func(x, y, w, h int) mygo.Rectangle { return mygo.Rectangle{X: x, Y: y, Width: w, Height: h} }
	// 1366 x 768 at 150%, with a 72 px taskbar and a 1944 x 1093 px
	// outer frame. The centered pixel X (-289) rounds to -193, not -192.
	scaled := rect(0, 0, 911, 464)
	initial, client := rect(-193, -132, 1296, 729), rect(-185, -131, 1280, 720)
	for _, tc := range []struct {
		name                 string
		outer, content, work mygo.Rectangle
		bar                  bool
		want                 mygo.Rectangle
	}{
		{"150 percent", initial, client, scaled, true, rect(82, 2, 747, 460)},
		{"hidden bar", initial, client, scaled, false, rect(46, 2, 818, 460)},
		{"native size capped", rect(-193, -132, 927, 528), rect(-185, -131, 911, 519), scaled, true, rect(82, 2, 747, 460)},
		{"capped to work size but still offscreen", rect(-193, -132, 911, 464), rect(-185, -131, 895, 455), scaled, true, rect(82, 2, 747, 460)},
		{"only bottom border overflows", rect(35, 0, 1296, 729), client, rect(0, 0, 1366, 728), true, rect(75, 2, 1216, 724)},
		{"no native top border", rect(-120, 20, 1296, 728), rect(-112, 20, 1280, 720), rect(16, 24, 1024, 720), true, rect(18, 77, 1020, 613)},
		{"width limited on left display", rect(-1416, 109, 1296, 729), client, rect(-1280, 24, 1024, 900), true, rect(-1278, 167, 1020, 614)},
		{"do not grow height", rect(-8, 85, 1296, 729), client, rect(0, 0, 1280, 900), true, rect(27, 85, 1225, 729)},
		{"minimum outer", rect(-408, -214, 1296, 729), client, rect(0, 0, 480, 300), true, rect(0, 0, 480, 300)},
		{"below minimum", rect(-406, -874, 1296, 729), client, rect(32, -640, 420, 260), true, rect(32, -640, 480, 300)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sessionInitialBounds(tc.outer, tc.content, tc.work, tc.bar)
			if !ok || got != tc.want {
				t.Fatalf("got %+v, ok=%t; want %+v", got, ok, tc.want)
			}
		})
	}
}

// Model MyGo's placeInitially and dipSpace conversions without a monitor.
// A taskbar at the top makes both the work origin and its height round.
func TestSessionInitialBoundsDIPRounding(t *testing.T) {
	for dpi := 96; dpi <= 216; dpi++ {
		px := func(dip int) int { return (dip*dpi + 48) / 96 }
		dip := func(px int) int { return int(math.Floor(float64(px)*96/float64(dpi) + 0.5)) }
		width, height := px(1280)+2*px(8), px(720)+px(8)+1
		client := mygo.Rectangle{Width: dip(px(1280)), Height: dip(px(720))}
		for top := 40; top <= 80; top++ {
			work := mygo.Rectangle{Y: dip(top), Width: dip(1366), Height: dip(768 - top)}
			outer := mygo.Rectangle{
				X: dip((1366 - width) / 2), Y: dip(top + (768-top-height)/2),
				Width: dip(width), Height: dip(height),
			}
			got, ok := sessionInitialBounds(outer, client, work, true)
			if !ok || got.Width < 480 || got.Height < 300 ||
				got.X < 0 || px(got.Y) < top || px(got.X)+px(got.Width) > 1366 || px(got.Y)+px(got.Height) > 768 {
				t.Fatalf("dpi=%d top=%d outer=%+v work=%+v: got %+v, ok=%t", dpi, top, outer, work, got, ok)
			}
		}
	}
}

func TestSessionInitialBoundsPreservePlacement(t *testing.T) {
	rect := func(x, y, w, h int) mygo.Rectangle { return mygo.Rectangle{X: x, Y: y, Width: w, Height: h} }
	client := rect(0, 0, 1280, 720)
	for _, tc := range []struct {
		name                 string
		outer, content, work mygo.Rectangle
	}{
		{"large display", rect(312, 155, 1296, 729), client, rect(0, 0, 1920, 1040)},
		{"exact fit", rect(0, 24, 1296, 729), client, rect(0, 24, 1296, 729)},
		{"restored size and position", rect(44, 32, 800, 400), rect(52, 33, 784, 391), rect(0, 0, 911, 464)},
		{"remembered across displays", rect(-150, -132, 1296, 729), client, rect(0, 0, 911, 464)},
		{"remembered vertical position", rect(-193, 0, 1296, 729), client, rect(0, 0, 911, 464)},
		{"remembered larger size", rect(-193, -132, 1400, 800), rect(-185, -131, 1384, 791), rect(0, 0, 911, 464)},
		{"remembered narrow size", rect(-193, -132, 700, 540), rect(-185, -131, 684, 531), rect(0, 0, 911, 464)},
		{"missing work area", rect(-648, -364, 1296, 729), client, mygo.Rectangle{}},
		{"missing client", rect(-193, -132, 1296, 729), mygo.Rectangle{}, rect(0, 0, 911, 464)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := sessionInitialBounds(tc.outer, tc.content, tc.work, true); ok {
				t.Fatalf("unexpected placement %+v", got)
			}
		})
	}
}

func TestSessionFitBounds(t *testing.T) {
	rect := func(x, y, w, h int) mygo.Rectangle { return mygo.Rectangle{X: x, Y: y, Width: w, Height: h} }
	work := rect(0, 0, 1920, 1040)
	normal, small := rect(50, 30, 1280, 720), rect(90, 20, 480, 300)
	// A 1280-DIP client on a scaled display above and to the left of primary.
	framed, client := rect(-2472, -1045, 1296, 729), rect(-2464, -1044, 1280, 720)
	left := rect(-2560, -1080, 1921, 1040)
	for _, tc := range []struct {
		name                 string
		outer, content, work mygo.Rectangle
		frameW, frameH       int
		bar                  bool
		want                 mygo.Rectangle
	}{
		{"docked title", normal, normal, work, 1920, 1080, true, rect(320, 140, 1280, 760)},
		{"hidden title", normal, normal, work, 1920, 1080, false, rect(320, 160, 1280, 720)},
		{"4K frame in DIPs", framed, client, left, 3840, 2160, true, rect(-2248, -945, 1296, 769)},
		{"hidden with borders", framed, client, left, 1920, 1080, false, rect(-2248, -925, 1296, 729)},
		{"height limited", framed, client, rect(-2560, -1080, 1280, 700), 16, 9, true, rect(-2507, -1080, 1173, 700)},
		{"width limited", normal, normal, rect(40, 24, 1024, 900), 16, 9, true, rect(40, 166, 1024, 616)},
		{"grow to avoid bars", small, small, work, 16, 9, false, rect(693, 370, 533, 300)},
		{"minimum includes borders", small, rect(98, 21, 464, 291), work, 2, 1, true, rect(701, 370, 518, 300)},
		{"portrait fits", normal, normal, rect(0, 0, 1200, 1605), 9, 16, true, rect(160, 0, 880, 1604)},
		{"portrait now fits", normal, normal, work, 1080, 1920, true, rect(678, 0, 563, 1040)},
		{"small screen", normal, normal, rect(0, 0, 640, 360), 16, 9, true, rect(35, 0, 569, 360)},
		{"ultrawide at current width", normal, normal, work, 5120, 1080, true, rect(320, 365, 1280, 310)},
		{"minimum work area", normal, normal, small, 4, 3, true, small},
		{"extremely wide", normal, normal, work, math.MaxInt, 1, false, rect(0, 370, 1920, 300)},
		{"extremely tall", normal, normal, work, 1, math.MaxInt, false, rect(720, 0, 480, 1040)},
		{"large square", normal, normal, work, math.MaxInt, math.MaxInt, true, rect(460, 0, 1000, 1040)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sessionFitBounds(tc.outer, tc.content, tc.work, tc.frameW, tc.frameH, tc.bar)
			if !ok || got != tc.want {
				t.Fatalf("got %+v, ok=%t; want %+v", got, ok, tc.want)
			}
			// A second click with the same frame and native insets must be a no-op.
			next := tc.content
			next.X += got.X - tc.outer.X
			next.Y += got.Y - tc.outer.Y
			next.Width += got.Width - tc.outer.Width
			next.Height += got.Height - tc.outer.Height
			if again, ok := sessionFitBounds(got, next, tc.work, tc.frameW, tc.frameH, tc.bar); !ok || again != got {
				t.Fatalf("second fit changed %+v to %+v, ok=%t", got, again, ok)
			}
		})
	}
}

func TestSessionFitBoundsRejectsInvalidInput(t *testing.T) {
	size := func(w, h int) mygo.Rectangle { return mygo.Rectangle{Width: w, Height: h} }
	window, work := size(1280, 720), size(1920, 1040)
	for _, tc := range []struct {
		name                 string
		outer, content, work mygo.Rectangle
		frameW, frameH       int
	}{
		{"no frame", window, window, work, 0, 1080},
		{"negative frame", window, window, work, 1920, -1},
		{"no outer bounds", size(0, 0), window, work, 16, 9},
		{"empty client", window, size(0, 720), work, 16, 9},
		{"bar only", window, size(1280, 40), work, 16, 9},
		{"client wider", window, size(1281, 720), work, 16, 9},
		{"client taller", window, size(1280, 721), work, 16, 9},
		{"invalid insets", window, size(200, 100), work, 16, 9},
		{"missing work area", window, window, size(0, 0), 16, 9},
		{"too narrow", window, window, size(479, 1080), 16, 9},
		{"too short", window, window, size(1920, 299), 16, 9},
		{"invalid screen edge", window, window, mygo.Rectangle{X: math.MaxInt32 - 1, Width: 1920, Height: 1080}, 16, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := sessionFitBounds(tc.outer, tc.content, tc.work, tc.frameW, tc.frameH, true); ok || got != (mygo.Rectangle{}) {
				t.Fatalf("unexpected placement %+v, ok=%t", got, ok)
			}
		})
	}
}
