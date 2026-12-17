package streamhud

import "testing"

func TestHUDLetterboxThresholds(t *testing.T) {
	// At 800 DIP wide, a fitted 16:9 image is 450 DIP tall. These
	// viewports are all large enough for the full corner HUD.
	for _, tc := range []struct {
		bottom float32
		want   Layout
	}{
		{17, Layout{}},
		{18, Layout{Compact: true, Band: true}},
		{33, Layout{Compact: true, Band: true}},
		{34, Layout{Band: true}},
	} {
		if got := Fit(800, 450+2*tc.bottom, 16, 9); got != tc.want {
			t.Errorf("bottom %g DIP: got %+v, want %+v", tc.bottom, got, tc.want)
		}
	}
}

func TestHUDSingleRowClearance(t *testing.T) {
	// Four cells plus the two insets must fit, even in a small viewport.
	const minWidth = Columns*BandCell + 2*BandInset
	if got := Placed(minWidth-1, 240, minWidth-1, 200); got != (Layout{Compact: true}) {
		t.Errorf("too narrow for a row: %+v", got)
	}
	if got := Placed(minWidth, 240, minWidth, 200); got != (Layout{Compact: true, Band: true}) {
		t.Errorf("exact row width: %+v", got)
	}
	// A complete corner HUD in the right margin still takes priority.
	if got := Placed(800, 490, 800-2*(Width+Inset), 450); got != (Layout{}) {
		t.Errorf("full right margin: %+v", got)
	}
}

func TestHUDPlacement(t *testing.T) {
	for _, tc := range []struct {
		width, height float32
		want          Layout
	}{
		{360, 240, Layout{true, true}},
		{400, 300, Layout{false, true}},
		{640, 240, Layout{}},
		{344, 201, Layout{true, false}},
		{480, 270, Layout{true, false}},
		{960, 540, Layout{}},
		{1200, 800, Layout{false, true}},
	} {
		if got := Fit(tc.width, tc.height, 16, 9); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for n := 1; n <= 8; n++ {
		cols, lines := BandGrid(n)
		if cols*lines < n || cols > 4 || lines > 2 || cols*lines-n > 1 {
			t.Fatal(n, cols, lines)
		}
	}
}
