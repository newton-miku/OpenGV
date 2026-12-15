package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestAppPlacementDisplayChanges(t *testing.T) {
	rect := func(x, y, w, h int) mygo.Rectangle { return mygo.Rectangle{X: x, Y: y, Width: w, Height: h} }
	old := mygo.Display{ID: 2, WorkArea: rect(-1800, 0, 1800, 1000)}
	fallback := mygo.Display{ID: 1, WorkArea: rect(0, 40, 1200, 800)}
	moved := mygo.Display{ID: 2, WorkArea: rect(1200, -80, 1500, 900)}
	saved := appPlacement{display: old, bounds: rect(-800, 200, 800, 600)}
	for _, tc := range []struct {
		name    string
		monitor mygo.Display
		want    mygo.Rectangle
	}{
		{"unchanged", old, saved.bounds},
		{"reordered and resized", moved, rect(1900, 70, 800, 600)},
		{"removed", fallback, rect(400, 140, 800, 600)},
		{"smaller", mygo.Display{ID: 2, WorkArea: rect(-600, 20, 600, 480)}, rect(-600, 20, 600, 480)},
	} {
		if got := saved.restoreBounds([]mygo.Display{fallback, tc.monitor}, fallback); got != tc.want {
			t.Errorf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
	}
}
