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
	var pool Pool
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
		first(true)
		first(true)
		second(true)
		if presented.Load() != 2 {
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
