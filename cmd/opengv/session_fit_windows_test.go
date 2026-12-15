package main

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
)

func TestSessionFitBounds(t *testing.T) {
	rect := func(x, y, w, h int) mygo.Rectangle { return mygo.Rectangle{X: x, Y: y, Width: w, Height: h} }
	work := rect(0, 0, 1920, 1040)
	normal, small := rect(50, 30, 1280, 720), rect(90, 20, 800, 480)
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
		{"grow to avoid bars", small, small, work, 16, 9, false, rect(533, 280, 853, 480)},
		{"minimum includes borders", small, rect(98, 21, 784, 471), work, 2, 1, true, rect(521, 280, 878, 480)},
		{"portrait fits", normal, normal, rect(0, 0, 1200, 1605), 9, 16, true, rect(160, 0, 880, 1604)},
		{"portrait side bars", normal, normal, work, 1080, 1920, true, rect(560, 0, 800, 1040)},
		{"ultrawide top and bottom bars", normal, normal, work, 5120, 1080, true, rect(0, 280, 1920, 480)},
		{"minimum work area", normal, normal, small, 4, 3, true, small},
		{"extremely wide", normal, normal, work, math.MaxInt, 1, false, rect(0, 280, 1920, 480)},
		{"extremely tall", normal, normal, work, 1, math.MaxInt, false, rect(560, 0, 800, 1040)},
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
		{"too narrow", window, window, size(799, 1080), 16, 9},
		{"too short", window, window, size(1920, 479), 16, 9},
		{"invalid screen edge", window, window, mygo.Rectangle{X: math.MaxInt32 - 1, Width: 1920, Height: 1080}, 16, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := sessionFitBounds(tc.outer, tc.content, tc.work, tc.frameW, tc.frameH, true); ok || got != (mygo.Rectangle{}) {
				t.Fatalf("unexpected placement %+v, ok=%t", got, ok)
			}
		})
	}
}
