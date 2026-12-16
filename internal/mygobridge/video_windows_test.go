package bridge

import (
	"os"
	"reflect"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestPoolSharedSurfaceLifetime(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	var observed atomic.Uint64
	pool := Pool{OnPresented: func() { observed.Add(1) }}
	var drawn, presented atomic.Uint64
	frame := func(id uint64) (*Video, syscall.Handle) {
		var h syscall.Handle
		if err := syscall.DuplicateHandle(p, syscall.Handle(f.Fd()), p, &h, 0, false, syscall.DUPLICATE_SAME_ACCESS); err != nil {
			t.Fatal(err)
		}
		return pool.New(16, 16, uintptr(h), id, &drawn, &presented, func() {}), h
	}
	a, h := frame(1)
	b, dup := frame(1)
	if _, err := syscall.GetFileType(dup); err == nil {
		t.Fatal("duplicate still open")
	}
	old := a.Frame(nil, nil)
	if old == b.Frame(nil, nil) || old.Surface != b.img.Surface {
		t.Fatal("expected distinct frames sharing one texture descriptor")
	}
	if a.Frame(nil, nil) != old || drawn.Load() != 2 {
		t.Fatal("draw accounting must be per frame")
	}
	// The build overlay adds per-image DXGI callbacks. A shared Surface
	// must never merge the presentation counters of distinct frames.
	if field := reflect.ValueOf(old).Elem().FieldByName("VideoPresent"); field.IsValid() {
		first := field.Interface().(func(bool))
		second := reflect.ValueOf(b.img).Elem().FieldByName("VideoPresent").Interface().(func(bool))
		first(false)
		if observed.Load() != 0 {
			t.Fatal("failed presentation sampled")
		}
		first(true)
		first(true)
		second(true)
		if presented.Load() != 2 || observed.Load() != 2 {
			t.Fatal("present callbacks were shared or double counted")
		}
	}
	c, _ := frame(5)
	if c.img.Surface == old.Surface || old.Surface.NativeID != 1 || old.Surface.Native != uintptr(h) {
		t.Fatal("slot replacement changed previous frame")
	}
	runtime.GC()
	if _, err := syscall.GetFileType(h); err != nil {
		t.Fatal("evicted handle closed while image live:", err)
	}
	runtime.KeepAlive(old)
}

func TestPoolNV12TextureLifetime(t *testing.T) {
	var a, b Pool
	var observed atomic.Uint64
	a.OnPresented = func() { observed.Add(1) }
	var drawn, presented atomic.Uint64
	next := func(pool *Pool, w int, y byte) *Video {
		pix := make([]byte, w*3)
		for i := range w * 2 {
			pix[i] = y
		}
		for i := w * 2; i < len(pix); i++ {
			pix[i] = 128
		}
		return pool.NV12(w, 2, pix, &drawn, &presented)
	}
	first := next(&a, 2, 16).Frame(nil, nil)
	firstVersion := first.Version()
	previous := first
	var last = first
	for i := 0; i < 500; i++ {
		width := 2
		if i >= 250 {
			width = 4
		}
		last = next(&a, width, 235).Frame(nil, nil)
		if last == previous || last.ID() != first.ID() || last.Version() != previous.Version()+1 || last.W != width {
			t.Fatalf("frame %d lost texture identity/version", i)
		}
		previous = last
	}
	if first.Version() != firstVersion || first.W != 2 || first.Restore()[0] > 20 || last.Restore()[0] < 220 || drawn.Load() != 501 {
		t.Fatal("previous frame or callback overwritten")
	}
	if next(&b, 2, 16).img.ID() == first.ID() {
		t.Fatal("aliased separate viewers")
	}
	if present := reflect.ValueOf(first).Elem().FieldByName("VideoPresent"); present.IsValid() {
		present.Interface().(func(bool))(true)
		reflect.ValueOf(last).Elem().FieldByName("VideoPresent").Interface().(func(bool))(true)
		present.Interface().(func(bool))(true)
		if presented.Load() != 2 || observed.Load() != 2 {
			t.Fatal("per-frame presents lost")
		}
	}
}
