package main

import (
	"encoding/binary"
	"image"
)

// A thumbnail is a one-shot copy of the first frame actually drawn by the
// account-directory session window. The source is its decoded NV12 buffer,
// never the Windows desktop, another window, or a saved file. The small raw
// RGB record has no codec, path, credentials, or unbounded dimensions.
const detailPreviewSide = 160
const detailPreviewBytes = 4 + 3*detailPreviewSide*detailPreviewSide

func makeDetailPreview(pix []byte, w, h int) []byte {
	if w < 2 || h < 2 || w > 16384 || h > 16384 || w%2 != 0 || h%2 != 0 {
		return nil
	}
	n := w * h
	if len(pix) != n+n/2 {
		return nil
	}
	tw, th := w, h
	if max(w, h) > detailPreviewSide {
		tw = max(1, w*detailPreviewSide/max(w, h))
		th = max(1, h*detailPreviewSide/max(w, h))
	}
	b := make([]byte, 4+3*tw*th)
	binary.LittleEndian.PutUint16(b[:2], uint16(tw))
	binary.LittleEndian.PutUint16(b[2:4], uint16(th))
	// Match the player's limited-range BT.601 (SD) / BT.709 (HD) choice.
	rv, gu, gv, bu := 459, 55, 136, 541
	if w < 1280 && h <= 576 {
		rv, gu, gv, bu = 409, 100, 208, 516
	}
	rgb := func(v int) byte { return byte(min(255, max(0, (v+128)>>8))) }
	for y := 0; y < th; y++ {
		sy := (2*y + 1) * h / (2 * th)
		for x := 0; x < tw; x++ {
			sx := (2*x + 1) * w / (2 * tw)
			uv := n + sy/2*w + sx/2*2
			lum := 298 * (int(pix[sy*w+sx]) - 16)
			cb, cr := int(pix[uv])-128, int(pix[uv+1])-128
			i := 4 + 3*(y*tw+x)
			b[i], b[i+1], b[i+2] = rgb(lum+rv*cr), rgb(lum-gu*cb-gv*cr), rgb(lum+bu*cb)
		}
	}
	return b
}

func decodeDetailPreview(b []byte) *image.RGBA {
	if len(b) < 4 || len(b) > detailPreviewBytes {
		return nil
	}
	w, h := int(binary.LittleEndian.Uint16(b[:2])), int(binary.LittleEndian.Uint16(b[2:4]))
	if w == 0 || h == 0 || w > detailPreviewSide || h > detailPreviewSide || len(b) != 4+3*w*h {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		copy(img.Pix[4*i:4*i+3], b[4+3*i:4+3*i+3])
		img.Pix[4*i+3] = 255
	}
	return img
}
