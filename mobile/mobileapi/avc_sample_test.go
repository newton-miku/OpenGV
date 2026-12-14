package mobileapi

import (
	"bytes"
	"testing"
)

func TestNativeAVCSample(t *testing.T) {
	f := &Frame{sps: []byte{0, 0, 0, 1, 103, 42}, pps: []byte{0, 0, 0, 1, 104, 43},
		data: []byte{0, 0, 0, 1, 103, 42, 0, 0, 1, 104, 43, 0, 0, 1, 6, 9, 0, 0, 0, 1, 101, 0, 0, 3, 1, 0, 0, 1, 101, 33, 0}}
	want := []byte{0, 0, 0, 2, 6, 9, 0, 0, 0, 5, 101, 0, 0, 3, 1, 0, 0, 0, 2, 101, 33}
	if !bytes.Equal(f.AVCSample(), want) || !bytes.Equal(f.RawSPS(), []byte{103, 42}) || !bytes.Equal(f.RawPPS(), []byte{104, 43}) {
		t.Fatal("incorrect native AVC conversion")
	}
	f.AVCSample()[4] = 0
	f.RawSPS()[0] = 0
	f.RawPPS()[0] = 0
	if !bytes.Equal(f.AVCSample(), want) || f.SPS()[4] != 103 || f.PPS()[4] != 104 {
		t.Fatal("aliased frame")
	}
	delta := []byte{0, 0, 1, 65, 123}
	if !bytes.Equal((&Frame{data: delta}).AVCSample(), []byte{0, 0, 0, 2, 65, 123}) {
		t.Fatal("delta")
	}
	for i, b := range [][]byte{nil, {1, 0, 0, 1, 65, 1}, {0, 0, 1, 65}, {0, 0, 1, 193, 1}, {0, 0, 1, 103, 1}, append(delta, 0, 0, 1), bytes.Repeat(delta, 257)} {
		if (&Frame{data: b}).AVCSample() != nil {
			t.Fatalf("invalid input %d", i)
		}
	}
}
