package media

import "testing"

// The package test process has not opened a decoder. No COM, MFT or GPU.
func TestReadbackPairUnopened(t *testing.T) {
	d := new(Decoder)
	for _, au := range [][]byte{nil, {}, {0, 0, 1, 0x41}} {
		for _, timed := range []bool{false, true} {
			if got, timing := d.FeedInto(au, make([]byte, 24), 4, 4, timed); got || timing != (ReadbackTiming{}) {
				t.Fatalf("direct output from unopened decoder: %v, %+v", got, timing)
			}
		}
		for _, deferCurrent := range []bool{true, false} {
			if got, timing := d.FeedTimed(au, true, deferCurrent); got != ReadbackPlain || timing != (ReadbackTiming{}) {
				t.Fatalf("unexpected readback on closed decoder: %v, %+v", got, timing)
			}
			if got := d.FeedReadbackPair(au, deferCurrent); got != ReadbackPlain {
				t.Fatalf("len=%d defer=%v: result %d, want plain", len(au), deferCurrent, got)
			}
		}
	}
	if d.Pending() != 0 || d.InCount() != 0 || d.OutCount() != 0 || d.ErrCount() != 0 || d.Path() != "pending" {
		t.Fatal("feed without an open decoder changed decoder state")
	}
}
