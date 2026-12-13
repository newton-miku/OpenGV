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

// Pool bounds open handles even when GPU-only frames create little Go heap pressure.
type Pool struct{ cached [4]*scene.Surface }

func (pool *Pool) New(w, h int, handle uintptr, id uint64, drawn, presented *atomic.Uint64, fallback func()) *Video {
	slot := id % 4
	owner := pool.cached[slot]
	if owner == nil || owner.NativeID != id {
		owner = &scene.Surface{NativeID: id, Native: handle}
		pool.cached[slot] = owner
		runtime.AddCleanup(owner, func(h uintptr) { syscall.CloseHandle(syscall.Handle(h)) }, handle)
	} else {
		syscall.CloseHandle(syscall.Handle(handle))
	}
	handle = owner.Native
	s := &scene.Surface{Format: scene.SurfaceBGRA, Native: handle, NativeID: id}
	runtime.AddCleanup(s, func(o *scene.Surface) { runtime.KeepAlive(o) }, owner)
	img := scene.NewImageRGBA(w, h, nil)
	img.Surface = s
	attach(s, presented, fallback)
	img.Restore = func() []byte { fallback(); return make([]byte, w*h*4) }
	return &Video{img: img, drawn: drawn}
}

func attach(s *scene.Surface, presented *atomic.Uint64, fallback func()) {
	var once atomic.Bool
	callback := func(ok bool) {
		if !ok {
			fallback()
			return
		}
		if once.CompareAndSwap(false, true) {
			if presented.Add(1) == 1 {
				log.Print("OpenGV DXGI video presented")
			}
		}
	}
	_ = callback
	// Present callback
}
func NV12(w, h int, pix []byte, drawn, presented *atomic.Uint64) *Video {
	matrix := scene.BT709
	if w < 1280 && h <= 576 {
		matrix = scene.BT601
	}
	y := w * h
	s := &scene.Surface{Format: scene.SurfaceNV12, Matrix: matrix, Planes: [2]scene.Plane{{Pix: pix[:y:y], Stride: w}, {Pix: pix[y:], Stride: w}}}
	attach(s, presented, func() {})
	img := scene.NewImageRGBA(w, h, nil)
	img.Surface = s
	img.Restore = func() []byte { return s.RGBA(nil, w, h) }
	return &Video{img: img, drawn: drawn}
}
