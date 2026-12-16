package proto

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDiscardBlob(t *testing.T) {
	for _, size := range []int{0, 1, 73, 32<<10 + 1} {
		r := bytes.NewReader(append(Blob(make([]byte, size)), Blob([]byte("next"))...))
		if err := DiscardBlob(r, size); err != nil {
			t.Fatal(size, err)
		}
		if b, err := ReadBlob(r, 4); err != nil || string(b) != "next" || r.Len() != 0 {
			t.Fatal("lost framing", size, err)
		}
	}
	for _, b := range [][]byte{nil, {0, 0, 0}, {1, 0, 0, 0}, {2, 0, 0, 0, 1},
		binary.LittleEndian.AppendUint32(nil, ^uint32(0))} {
		if DiscardBlob(bytes.NewReader(b), 10) == nil {
			t.Fatal("truncated or oversized payload accepted")
		}
	}
	r := bytes.NewReader(Blob([]byte{1, 2}))
	if DiscardBlob(r, 1) == nil || r.Len() != 2 {
		t.Fatal("read a rejected payload")
	}
}
