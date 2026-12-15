package streamhud

import "testing"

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
