package codec

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
)

// EncodePNG 把自顶向下 BGRA 像素编码成 PNG（用于剪贴板图片同步）。
func EncodePNG(bgra []byte, w, h int) ([]byte, error) {
	if w <= 0 || h <= 0 || len(bgra) < w*h*4 {
		return nil, image.ErrFormat
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		src := bgra[y*w*4:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			s := src[x*4:]
			d := dst[x*4:]
			d[0] = s[2]
			d[1] = s[1]
			d[2] = s[0]
			d[3] = s[3]
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodePNG 解码 PNG 并返回自顶向下 BGRA 像素。
func DecodePNG(data []byte) ([]byte, int, int, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, image.ErrFormat
	}
	n := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(n, n.Bounds(), img, b.Min, draw.Src)
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		src := n.Pix[y*n.Stride:]
		dst := out[y*w*4:]
		for x := 0; x < w; x++ {
			s := src[x*4:]
			d := dst[x*4:]
			d[0] = s[2]
			d[1] = s[1]
			d[2] = s[0]
			d[3] = s[3]
		}
	}
	return out, w, h, nil
}
