package wallpaper

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math/rand/v2"
	"testing"
)

func preview(t *testing.T, source []byte) ([]byte, image.Image) {
	t.Helper()
	data, err := thumbnailJPEG(bytes.NewReader(source), int64(len(source)))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || len(data) > 30<<10 {
		t.Fatalf("invalid thumbnail length %d", len(data))
	}
	img, err := DecodeJPEG(data)
	if err != nil {
		t.Fatal(err)
	}
	return data, img
}

func TestThumbnailAspectRatio(t *testing.T) {
	for _, tc := range []struct {
		format string
		w, h   int
		want   image.Point
	}{
		{"jpeg", 1920, 1080, image.Pt(640, 360)},
		{"png", 900, 1600, image.Pt(203, 360)},
		{"bmp", 2000, 500, image.Pt(640, 160)},
		{"jpeg", 301, 201, image.Pt(301, 201)},
		{"png", 1, 8192, image.Pt(1, 360)},
		{"bmp", 8192, 1, image.Pt(640, 1)},
	} {
		src := fixture(t, tc.format, image.NewGray(image.Rect(0, 0, tc.w, tc.h)))
		_, img := preview(t, src)
		if got := img.Bounds().Size(); got != tc.want {
			t.Errorf("%s %dx%d: got %v, want %v", tc.format, tc.w, tc.h, got, tc.want)
		}
	}
}

func TestThumbnailLightMatteAndMetadata(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 16))
	for y := range 16 {
		for x := range 32 {
			src.SetNRGBA(x, y, color.NRGBA{R: 240, G: 32, B: 20, A: 255})
		}
	}
	_, img := preview(t, fixture(t, "png", src))
	r, g, b, _ := img.At(8, 8).RGBA()
	if r < 220*257 || g > 50*257 || b > 50*257 {
		t.Fatal("lost opaque color")
	}
	r, g, b, _ = img.At(48, 8).RGBA()
	if min(r, g, b) < 250*257 {
		t.Fatal("transparent region should be light")
	}
	comment := []byte("synthetic-source-metadata")
	data, _ := preview(t, withComment(fixture(t, "jpeg", img), comment))
	if bytes.Contains(data, comment) {
		t.Fatal("source JPEG metadata was copied")
	}
}

func TestThumbnailNoisyImage(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 640, 360))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(src.Pix); i += 4 {
		binary.LittleEndian.PutUint32(src.Pix[i:], rng.Uint32()|0xff000000)
	}
	if len(fixture(t, "jpeg", src)) <= 48<<10 {
		t.Fatal("fixture should require adaptive compression")
	}
	data, img := preview(t, fixture(t, "bmp", src))
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w < 320 || h < 180 || w*9 != h*16 {
		t.Fatalf("unexpected noisy thumbnail dimensions %dx%d", w, h)
	}
	t.Logf("noise thumbnail: %dx%d, %d bytes", w, h, len(data))
}

func TestSourcePixelBudget(t *testing.T) {
	if !validSourceSize(7680, 2160) || !validSourceSize(8192, 2048) {
		t.Fatal("dual 4K and exactly 16 Mi pixels should fit")
	}
	for _, size := range []image.Point{{0, 1}, {1, 0}, {8192, 2049}, {4097, 4096}, {65536, 65536}} {
		if validSourceSize(size.X, size.Y) {
			t.Errorf("accepted source dimensions %v", size)
		}
	}
}

func TestThumbnailRejectsUnsafeSource(t *testing.T) {
	small := image.NewGray(image.Rect(0, 0, 16, 16))
	src := fixture(t, "jpeg", small)
	for _, size := range []int64{-1, 0, 1, int64(len(src) - 2), (32 << 20) + 1} {
		if data, err := thumbnailJPEG(bytes.NewReader(src), size); err != errUnavailable || data != nil {
			t.Errorf("accepted file size %d", size)
		}
	}
	for _, src := range [][]byte{
		[]byte("GIF89a"), []byte("BM"), {0x89, 'P'}, {0xff, 0xd8},
		fixture(t, "png", image.NewGray(image.Rect(0, 0, 8193, 1))),
		fixture(t, "bmp", image.NewGray(image.Rect(0, 0, 1, 8193))),
	} {
		if data, err := thumbnailJPEG(bytes.NewReader(src), int64(len(src))); err != errUnavailable || data != nil {
			t.Errorf("accepted invalid source starting with %x", src[:2])
		}
	}
}
