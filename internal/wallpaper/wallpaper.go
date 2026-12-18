// Package wallpaper produces and validates small, metadata-free wallpaper previews.
package wallpaper

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
)

const (
	maxWidth     = 640
	maxHeight    = 360
	maxJPEGBytes = 48 << 10
)

var (
	errUnavailable = errors.New("wallpaper unavailable")
	errInvalidJPEG = errors.New("invalid wallpaper JPEG")
)

// DecodeJPEG accepts a single JPEG of at most 48 KiB and 640 by 360 pixels.
// Check both axes before allocating pixels, even for very small payloads.
func DecodeJPEG(data []byte) (image.Image, error) {
	if len(data) < 4 || len(data) > maxJPEGBytes || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return nil, errInvalidJPEG
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxWidth || cfg.Height > maxHeight {
		return nil, errInvalidJPEG
	}

	// jpeg.Decode buffers input and stops at the first end-of-image marker.
	// Isolate the final marker so a second image cannot hide in read-ahead.
	n := len(data) - 2
	end := bytes.NewReader(data[n:])
	img, err := jpeg.Decode(io.MultiReader(bytes.NewReader(data[:n]), end))
	if err != nil || end.Len() != 0 || img.Bounds().Size() != image.Pt(cfg.Width, cfg.Height) {
		return nil, errInvalidJPEG
	}
	return img, nil
}
