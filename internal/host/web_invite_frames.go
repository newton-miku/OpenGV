package host

import (
	"fmt"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// Compatibility defaults for callers that have not negotiated a higher tier.
// The wire and pipeline share proto.InviteVideoTier.Settings().
const (
	webInviteWidth  = 1280
	webInviteHeight = 720
	webInviteFPS    = 30
	webInviteKbps   = 4000
)

// One adapter per admitted capture. Capture storage is borrowed from DXGI; only
// the fitted image is owned here (at most 1920*1080*4 bytes, never per frame).
type webInviteFrames struct {
	sourceW, sourceH int
	width, height    int
	pixels, chroma   inviteSamples
	scratch          []byte
}

func newWebInviteFrames(w, h int, d media.Display) (*webInviteFrames, error) {
	return fitWebInviteFrames(w, h, d, proto.Invite720p30)
}

func fitWebInviteFrames(w, h int, d media.Display, tier proto.InviteVideoTier) (*webInviteFrames, error) {
	limit := tier.Settings()
	// Bound source lengths before any pointer arithmetic. BGRA can have odd edges.
	if w < 2 || h < 2 || w > 8192 || h > 8192 || w*h > 8192*4320 {
		return nil, fmt.Errorf("unsupported invitation capture size: %d x %d", w, h)
	}
	uprightW, uprightH := w, h
	switch d.Rotation {
	case 0, 180:
	case 90, 270:
		uprightW, uprightH = h, w
	default:
		return nil, fmt.Errorf("unsupported invitation display rotation: %d", d.Rotation)
	}
	// Never scale a surface using stale display/input geometry.
	if int(d.Width) != uprightW || int(d.Height) != uprightH {
		return nil, fmt.Errorf("invitation capture does not match the selected display geometry")
	}
	dw, dh := uprightW, uprightH
	if dw > limit.Width || dh > limit.Height {
		if dw*limit.Height >= dh*limit.Width {
			dw, dh = limit.Width, dh*limit.Width/dw
		} else {
			dw, dh = dw*limit.Height/dh, limit.Height
		}
	}
	dw, dh = dw&^1, dh&^1
	if dw < 2 || dh < 2 {
		return nil, fmt.Errorf("invitation display cannot fit an even H.264 picture")
	}
	f := &webInviteFrames{sourceW: w, sourceH: h, width: dw, height: dh}
	if d.Rotation == 0 && w == dw && h == dh {
		return f, nil // MFT can consume the validated tight CPU sample directly.
	}
	f.pixels = newInviteSamples(w, h, dw, dh, int(d.Rotation))
	if w%2 == 0 && h%2 == 0 {
		f.chroma = newInviteSamples(w/2, h/2, dw/2, dh/2, int(d.Rotation))
	}
	f.scratch = make([]byte, dw*dh*4)
	return f, nil
}

// A destination pixel center maps to two neighboring source centers per axis.
// Precompute offsets (including reversed/rotated strides) and Q8 weights
// once; never rotate/resample into an intermediate frame. UV has its own grid.
type inviteTap struct{ lo, hi, weight int }
type inviteSamples struct{ cols, rows []inviteTap }

func newInviteSamples(sw, sh, dw, dh, rotation int) inviteSamples {
	axis := func(source, dest, stride int, reverse bool) []inviteTap {
		v := make([]inviteTap, dest)
		for i := range v {
			// ((i+0.5)*source/dest - 0.5), rounded to Q8. Never upscale.
			q := ((2*i+1)*source-dest)*128 + dest/2
			q = min(max(q/dest, 0), (source-1)*256)
			a, b := q/256, min(q/256+1, source-1)
			if reverse {
				a, b = source-1-a, source-1-b
			}
			v[i] = inviteTap{a * stride, b * stride, q % 256}
		}
		return v
	}
	if rotation == 90 || rotation == 270 {
		return inviteSamples{axis(sh, dw, sw, rotation == 90), axis(sw, dh, 1, rotation == 270)}
	}
	return inviteSamples{axis(sw, dw, 1, rotation == 180), axis(sh, dh, sw, rotation == 180)}
}

func sampleInvitePlane[T [1]byte | [2]byte | [4]byte](m inviteSamples, dst, src []T) {
	for y, ry := range m.rows {
		row := dst[y*len(m.cols):][:len(m.cols)]
		for x, cx := range m.cols {
			a := src[ry.lo+cx.lo]
			if cx.weight|ry.weight == 0 { // exact pixel center (including rotations)
				row[x] = a
				continue
			}
			b, c, d := src[ry.lo+cx.hi], src[ry.hi+cx.lo], src[ry.hi+cx.hi]
			var v T
			for k := 0; k < len(v); k++ {
				top := 256*int(a[k]) + cx.weight*(int(b[k])-int(a[k]))
				bottom := 256*int(c[k]) + cx.weight*(int(d[k])-int(c[k]))
				v[k] = byte((top*256 + ry.weight*(bottom-top) + 32768) >> 16)
			}
			row[x] = v
		}
	}
}

// Consume only the exact native layout. In particular, do not create a slice
// from an oversized/stale length or reuse old pixels after a malformed frame.
func (f *webInviteFrames) fit(fr media.Frame) media.Frame {
	if f == nil {
		return media.Frame{}
	}
	srcPx, dstPx := f.sourceW*f.sourceH, f.width*f.height
	srcLen, dstLen := srcPx*4, dstPx*4
	if fr.NV12 {
		srcLen, dstLen = srcPx*3/2, dstPx*3/2
	}
	if fr.P == nil || fr.Len != srcLen || fr.Timeout || fr.Lost || fr.NV12 && (f.sourceW%2 != 0 || f.sourceH%2 != 0) {
		clear(f.scratch)
		return media.Frame{}
	}
	if f.scratch == nil {
		return fr
	}
	out := unsafe.Pointer(unsafe.SliceData(f.scratch))
	if fr.NV12 {
		sampleInvitePlane(f.pixels, unsafe.Slice((*[1]byte)(out), dstPx), unsafe.Slice((*[1]byte)(fr.P), srcPx))
		// UV pairs are indivisible samples on their own half-resolution lattice.
		sampleInvitePlane(f.chroma, unsafe.Slice((*[2]byte)(unsafe.Add(out, dstPx)), dstPx/4),
			unsafe.Slice((*[2]byte)(unsafe.Add(fr.P, srcPx)), srcPx/4))
	} else {
		sampleInvitePlane(f.pixels, unsafe.Slice((*[4]byte)(out), dstPx), unsafe.Slice((*[4]byte)(fr.P), srcPx))
	}
	return media.Frame{P: out, Len: dstLen, NV12: fr.NV12}
}
