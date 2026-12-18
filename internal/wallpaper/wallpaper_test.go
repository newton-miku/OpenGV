package wallpaper

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
)

func fixture(t *testing.T, format string, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	var err error
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, img, nil)
	case "png":
		err = png.Encode(&buf, img)
	case "bmp":
		err = bmp.Encode(&buf, img)
	default:
		t.Fatal("unknown test format")
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func withComment(src, comment []byte) []byte {
	out := []byte{0xff, 0xd8, 0xff, 0xfe}
	out = binary.BigEndian.AppendUint16(out, uint16(len(comment)+2))
	out = append(out, comment...)
	return append(out, src[2:]...)
}

func TestDecodeJPEGLimits(t *testing.T) {
	src := fixture(t, "jpeg", image.NewGray(image.Rect(0, 0, 640, 360)))
	for _, n := range []int{48 << 10, (48 << 10) + 1} {
		data := withComment(src, make([]byte, n-len(src)-4))
		img, err := DecodeJPEG(data)
		if n > 48<<10 {
			if err == nil || img != nil {
				t.Fatal("accepted oversized JPEG")
			}
		} else if err != nil || img.Bounds().Size() != image.Pt(640, 360) {
			t.Fatalf("exactly 48 KiB and 640x360 should be accepted, err=%v", err)
		}
	}
}

func TestDecodeJPEGRejectsInvalidData(t *testing.T) {
	small := image.NewGray(image.Rect(0, 0, 32, 32))
	src := fixture(t, "jpeg", small)
	scan := bytes.Index(src, []byte{0xff, 0xda})
	broken := append(bytes.Clone(src[:scan+4]), 0xff, 0xd9)
	if _, err := jpeg.DecodeConfig(bytes.NewReader(broken)); err != nil {
		t.Fatal("fixture needs a valid header and incomplete scan")
	}
	for name, data := range map[string][]byte{
		"empty":        nil,
		"markers":      {0xff, 0xd8, 0xff, 0xd9},
		"png":          fixture(t, "png", small),
		"bmp":          fixture(t, "bmp", small),
		"disguised":    append(fixture(t, "png", small), 0xff, 0xd9),
		"too wide":     fixture(t, "jpeg", image.NewGray(image.Rect(0, 0, 641, 1))),
		"too tall":     fixture(t, "jpeg", image.NewGray(image.Rect(0, 0, 1, 361))),
		"truncated":    src[:len(src)-1],
		"broken scan":  broken,
		"trailing":     append(bytes.Clone(src), 'x'),
		"concatenated": append(bytes.Clone(src), src...),
	} {
		if img, err := DecodeJPEG(data); err == nil || img != nil {
			t.Errorf("accepted %s", name)
		}
	}
}
