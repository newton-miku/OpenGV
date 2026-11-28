package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"testing"
)

// encodeMyGoFixture emits neutral chroma and luma 64/192. Test decoded
// values with tolerance across Media Foundation implementations.
func assertFixturePreview(t *testing.T, img *image.RGBA) {
	t.Helper()
	if img == nil || img.Rect != image.Rect(0, 0, 160, 120) {
		t.Fatal("missing 160x120 fixture preview")
	}
	l, r := img.RGBAAt(24, 60), img.RGBAAt(136, 60)
	for _, p := range [][2]uint8{{l.R, r.R}, {l.G, r.G}, {l.B, r.B}} {
		if p[0] < 32 || p[0] > 78 || p[1] < 180 || p[1] > 228 {
			t.Fatalf("unexpected generated frame pixels: %v %v", l, r)
		}
	}
}

func TestDetailPreviewFirstFrame(t *testing.T) {
	const w, h = 640, 480
	pic := bytes.Repeat([]byte{128}, w*h*3/2)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				pic[y*w+x] = 16
			} else {
				pic[y*w+x] = 235
			}
		}
	}
	record := makeDetailPreview(pic, w, h)
	clear(pic)
	img := decodeDetailPreview(record)
	if img == nil || img.Rect.Dx() != 160 || img.Rect.Dy() != 120 {
		t.Fatal("missing or distorted thumbnail")
	}
	clear(record)
	l, r := img.RGBAAt(30, 60), img.RGBAAt(130, 60)
	if l.R != 0 || l.G != 0 || l.B != 0 || l.A != 255 || r.R != 255 || r.G != 255 || r.B != 255 || r.A != 255 {
		t.Fatalf("wrong fixture halves: %v %v", l, r)
	}
}
func TestDetailPreviewRejectsMalformed(t *testing.T) {
	for _, v := range []struct{ w, h, n int }{{0, 4, 6}, {3, 4, 18}, {2, 2, 5}, {16386, 2, 1}, {2, 2, 7}} {
		if makeDetailPreview(make([]byte, v.n), v.w, v.h) != nil {
			t.Fatalf("accepted input %v", v)
		}
	}
	for _, dims := range [][3]int{{0, 1, 0}, {161, 1, 483}, {1, 161, 483}, {160, 160, 1}, {2, 2, 13}, {65535, 65535, 1}} {
		b := make([]byte, 4+dims[2])
		binary.LittleEndian.PutUint16(b, uint16(dims[0]))
		binary.LittleEndian.PutUint16(b[2:], uint16(dims[1]))
		if decodeDetailPreview(b) != nil {
			t.Fatalf("accepted record %v", dims)
		}
	}
}
