//go:build ogv_readback_test

package media

import (
	"bytes"
	"testing"
)

func TestReadbackTargetBounds(t *testing.T) {
	for _, cropped := range []bool{false, true} {
		want := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
		if cropped {
			want = []byte{22, 23, 24, 25, 32, 33, 34, 35, 72, 73, 74, 75}
		}
		for _, dim := range [][3]int{{4, 2, 12}, {4, 2, 0}, {4, 2, 11}, {4, 2, 13}, {2, 4, 12}} {
			buf := bytes.Repeat([]byte{0xff}, 20)
			expect := bytes.Clone(buf)
			ok := dim == [3]int{4, 2, 12}
			if ok {
				copy(expect[2:], want)
			}
			if got := readbackCopy(buf[2:2+dim[2]], dim[0], dim[1], cropped); got != ok || !bytes.Equal(buf, expect) {
				t.Fatalf("cropped=%v target=%v result=%t pixels=%v want=%v", cropped, dim, got, buf, expect)
			}
		}
	}
}

// go test -tags ogv_readback_test -run '^TestReadback' ./internal/media
func TestReadbackNativeVerdict(t *testing.T) {
	// Cross the 32-bit boundary; unit spacing would hide a nonadjacent AU.
	const start, duration = 1<<32 - 1, 333333
	head := readbackCase{previous: -1, input: start, duration: duration, output: start, samples: 1}
	next := readbackCase{previous: start, input: start + duration, duration: duration, output: start + duration, samples: 1}
	for _, tc := range []struct {
		name   string
		base   readbackCase
		change func(*readbackCase)
		want   ReadbackResult
	}{
		{"private-copy", head, nil, ReadbackHeld},
		{"no-texture", head, func(c *readbackCase) { c.noTexture = true }, ReadbackPlain},
		{"no-head-output", head, func(c *readbackCase) { c.samples = 0 }, ReadbackPlain},
		{"head-retried", head, func(c *readbackCase) { c.retry = true }, ReadbackPlain},
		{"head-late", head, func(c *readbackCase) { c.output-- }, ReadbackPlain},
		{"head-untimed", head, func(c *readbackCase) { c.input, c.output = -1, -1 }, ReadbackPlain},
		{"head-extra-output", head, func(c *readbackCase) { c.samples++ }, ReadbackBoth},
		{"exact-successor", next, nil, ReadbackReplaced},
		{"buffered", next, func(c *readbackCase) { c.samples = 0 }, ReadbackTail},
		{"no-timestamp", next, func(c *readbackCase) { c.output = -1 }, ReadbackBoth},
		{"old-output", next, func(c *readbackCase) { c.output = start }, ReadbackBoth},
		{"future-output", next, func(c *readbackCase) { c.output++ }, ReadbackBoth},
		{"truncated-timestamp", next, func(c *readbackCase) { c.output &= 1<<32 - 1 }, ReadbackBoth},
		{"input-gap", next, func(c *readbackCase) { c.previous -= duration }, ReadbackBoth},
		{"discontinuity", next, func(c *readbackCase) { c.flagged = true }, ReadbackBoth},
		{"retried-even-with-match", next, func(c *readbackCase) { c.retry = true }, ReadbackBoth},
		{"retried-buffered", next, func(c *readbackCase) { c.retry, c.samples = true, 0 }, ReadbackTail},
		{"retry-refused", next, func(c *readbackCase) { c.retry, c.failed = true, true }, ReadbackAborted},
		{"duplicate-timestamp", next, func(c *readbackCase) { c.samples++ }, ReadbackBoth},
		{"lost-slot", next, func(c *readbackCase) { c.noTexture = true }, ReadbackAborted},
		{"stream-change", next, func(c *readbackCase) { c.change = true }, ReadbackAborted},
		{"map-timeout", next, func(c *readbackCase) { c.failed = true }, ReadbackAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.base
			if tc.change != nil {
				tc.change(&c)
			}
			if got := c.result(); got != tc.want {
				t.Fatalf("%+v: result %d, want %d", c, got, tc.want)
			}
		})
	}
}

func TestReadbackGuards(t *testing.T) {
	if !readbackGuardsOK() {
		t.Fatal("unexpected pair admission for feed mode, sharing, crop or texture geometry")
	}
}

func TestReadbackQueueAndRelease(t *testing.T) {
	for _, newer := range []int{0, 1, 3} {
		if !readbackQueueOK(newer) {
			t.Fatalf("incorrect order, counters, geometry or release (newer=%v)", newer)
		}
	}
}
