package wallpaper

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
)

const (
	maxSourceBytes  = 32 << 20
	maxSourceEdge   = 8192
	maxSourcePixels = 16 << 20
	// Keep the raw JPEG below the deployed proxy's 32 KiB request limit.
	// The decoder still accepts larger previews from other client versions.
	maxUploadBytes = 30 << 10
)

func validSourceSize(w, h int) bool {
	// Bound each axis before multiplying, including on 32-bit builds.
	return w > 0 && h > 0 && w <= maxSourceEdge && h <= maxSourceEdge && w*h <= maxSourcePixels
}

func thumbnailJPEG(src io.ReaderAt, size int64) ([]byte, error) {
	if size < 2 || size > maxSourceBytes {
		return nil, errUnavailable
	}
	// Windows' TranscodedWallpaper and Transcoded_000 often have no extension.
	// Use only these three decoders, independent of global image registrations.
	var magic [2]byte
	if _, err := src.ReadAt(magic[:], 0); err != nil {
		return nil, errUnavailable
	}
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch string(magic[:]) {
	case "\xff\xd8":
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	case "\x89P":
		config, decode = png.DecodeConfig, png.Decode
	case "BM":
		config, decode = bmp.DecodeConfig, bmp.Decode
	default:
		return nil, errUnavailable
	}
	cfg, err := config(io.NewSectionReader(src, 0, size))
	if err != nil || !validSourceSize(cfg.Width, cfg.Height) {
		return nil, errUnavailable
	}
	img, err := decode(io.NewSectionReader(src, 0, size))
	if err != nil || img.Bounds().Size() != image.Pt(cfg.Width, cfg.Height) {
		return nil, errUnavailable
	}

	// Always re-encode the pixels, even for small JPEGs with EXIF or comments.
	// Very detailed wallpapers may need fewer pixels as well as lower quality.
	var out bytes.Buffer
	// Keep a 16:9 bounding box even after multiple reductions. Separately
	// rounding both axes at each step can slowly change the aspect ratio.
	for _, w := range []int{maxWidth, 480, 384, 320, 256, 192, 128} {
		img = resize(img, w, w*maxHeight/maxWidth)
		for _, quality := range []int{82, 65, 48} {
			out.Reset()
			if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
				return nil, errUnavailable
			}
			if out.Len() <= maxUploadBytes {
				return bytes.Clone(out.Bytes()), nil
			}
		}
	}
	return nil, errUnavailable
}

func resize(src image.Image, width, height int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w > width || h > height {
		if w*height >= h*width {
			w, h = width, max(1, (h*width+w/2)/w)
		} else {
			w, h = max(1, (w*height+h/2)/h), height
		}
	}
	// Flatten transparency onto a light background before discarding alpha.
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	return dst
}
