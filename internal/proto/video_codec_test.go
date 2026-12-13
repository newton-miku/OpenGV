package proto

import (
	"bytes"
	"testing"
)

func TestDesktopVideoFormat(t *testing.T) {
	for _, codec := range []byte{0, HEVC, AV1} {
		for _, key := range []bool{false, true} {
			data := []byte{0, 0, 1, 0x41}
			if key {
				data[3] = 0x65
			}
			wire := PackVideo(codec, key, data)
			c, k, p := UnpackVideo(wire)
			if c != codec || k != key || !bytes.Equal(data, p) || codec == 0 && !bytes.Equal(data, wire) {
				t.Fatal(codec, key)
			}
		}
	}
	for _, bad := range []string{"OGV", "OGV\x01\x02", "OGV\x02\x81x", "OGV\x01\xffx"} {
		if _, _, b := UnpackVideo([]byte(bad)); b != nil {
			t.Fatal(bad)
		}
	}
}
