package bridge

import (
	"github.com/egoist/mygo/internal/imagesrc"
	"github.com/egoist/mygo/internal/scene"
	"log"
	"runtime"
	"sync/atomic"
	"syscall"
)

// Video is consumed on the MyGo paint thread. An NT handle must outlive
// the scene that references it, even after a decoder or display switch.
type Video struct {
	imagesrc.Mark
	img     *scene.Image
	drawn   *atomic.Uint64
	counted bool
}

func (v *Video) Size() (float32, float32) { return float32(v.img.W), float32(v.img.H) }
func (v *Video) Frame(any, func()) *scene.Image {
	if !v.counted {
		v.drawn.Add(1)
		v.counted = true
	}
	return v.img
}

// Pool belongs to a single producer and video element. It bounds open
// handles even when GPU-only frames create little Go heap pressure.
type Pool struct {
	// Optional, sampled once per frame after a successful DXGI Present, not
	// per redraw. Set before publishing; the callback must not call the UI.
	OnPresented func()
	cached      [4]*scene.Surface
	planes      *scene.Image // pristine texture identity, never handed to a renderer
}

func (pool *Pool) New(w, h int, handle uintptr, id uint64, drawn, presented *atomic.Uint64, fallback func()) *Video {
	slot := id % uint64(len(pool.cached))
	// Only the immutable texture descriptor is shared. Each image holds it
	// alive across eviction and keeps its own frame identity and Restore.
	s := pool.cached[slot]
	if s == nil || s.NativeID != id {
		s = &scene.Surface{Format: scene.SurfaceBGRA, NativeID: id, Native: handle}
		pool.cached[slot] = s
		runtime.AddCleanup(s, func(h uintptr) { syscall.CloseHandle(syscall.Handle(h)) }, handle)
	} else {
		syscall.CloseHandle(syscall.Handle(handle))
	}
	img := scene.NewImageRGBA(w, h, nil)
	img.Surface = s
	attach(img, presented, fallback, pool.OnPresented)
	img.Restore = func() []byte { fallback(); return make([]byte, w*h*4) }
	return &Video{img: img, drawn: drawn}
}

func attach(img *scene.Image, presented *atomic.Uint64, fallback, onPresented func()) {
	var once atomic.Bool
	callback := func(ok bool) {
		if !ok {
			fallback()
			return
		}
		if once.CompareAndSwap(false, true) {
			if onPresented != nil {
				onPresented()
			}
			if presented.Add(1) == 1 {
				log.Print("OpenGV DXGI video presented")
			}
		}
	}
	_ = callback
	// Present callback
}
func NV12(w, h int, pix []byte, drawn, presented *atomic.Uint64) *Video {
	return new(Pool).NV12(w, h, pix, drawn, presented)
}

// NV12 reuses a single D3D11 luma/chroma cache key across a stream. Each
// version gets a distinct immutable descriptor: a retained scene, a software
// readback and a delayed Present must never see the next frame's callbacks.
// The renderer re-creates the plane textures itself on a dimension change.
func (pool *Pool) NV12(w, h int, pix []byte, drawn, presented *atomic.Uint64) *Video {
	if pool.planes == nil {
		pool.planes = scene.NewImageRGBA(w, h, nil)
	} else {
		pool.planes.W, pool.planes.H = w, h
		pool.planes.Changed()
	}
	frame := *pool.planes
	matrix := scene.BT709
	if w < 1280 && h <= 576 {
		matrix = scene.BT601
	}
	y := w * h
	s := &scene.Surface{Format: scene.SurfaceNV12, Matrix: matrix, Planes: [2]scene.Plane{{Pix: pix[:y:y], Stride: w}, {Pix: pix[y:], Stride: w}}}
	img := &frame
	img.Surface = s
	attach(img, presented, func() {}, pool.OnPresented)
	img.Restore = func() []byte { return s.RGBA(nil, w, h) }
	return &Video{img: img, drawn: drawn}
}
