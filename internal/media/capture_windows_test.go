package media

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// No COM, DXGI or GPU: only a successful open can arm a size request.
func TestCaptureSetOutputSizeUnopened(t *testing.T) {
	for _, c := range []*Capture{nil, {}} {
		if c.SetOutputSize(1280, 720) {
			t.Fatal("accepted an output size without a capture")
		}
	}
	if last := new(Capture).LastFrame(); last != (Frame{}) {
		t.Fatal("size request produced cached pixels without a capture")
	}
}

// These opt-in checks never save or send pixels. Run Frames on an unlocked
// desktop with a changing picture on each display under test.
func TestDXGINamedCapture(t *testing.T) {
	if os.Getenv("OGV_TEST_DXGI") != "1" {
		t.Skip("set OGV_TEST_DXGI=1 on an interactive Windows desktop")
	}
	t.Run("Open", func(t *testing.T) { checkNamedCaptures(t, false) })
	t.Run("Frames", func(t *testing.T) {
		if os.Getenv("OGV_TEST_DXGI_FRAMES") != "1" {
			t.Skip("set OGV_TEST_DXGI_FRAMES=1 while the desktop is changing")
		}
		checkNamedCaptures(t, true)
	})
}

func checkNamedCaptures(t *testing.T, acquire bool) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer closeCOM()
	displays := Displays()
	if len(displays) == 0 {
		t.Fatal("no attached DXGI outputs")
	}
	t.Logf("attached outputs: %d", len(displays))
	if c, _, _, err := OpenCaptureDevice("OpenGV-test-output-not-present"); err == nil {
		c.Close()
		t.Fatal("missing device unexpectedly fell back to another display")
	}
	order := displays
	if len(displays) > 1 {
		order = append(append([]Display(nil), displays...), displays[0])
	}
	for _, d := range order {
		func() {
			c, w, h, err := OpenCaptureDevice(d.DeviceName)
			if err != nil {
				t.Fatalf("open %s: %v", d.DeviceName, err)
			}
			defer c.Close()
			wantW, wantH := d.Width, d.Height
			if d.Rotation == 90 || d.Rotation == 270 {
				wantW, wantH = wantH, wantW // DXGI duplication surfaces are unrotated
			}
			if uint32(w) != wantW || uint32(h) != wantH {
				t.Fatalf("%s capture %d × %d, physical surface %d × %d", d.DeviceName, w, h, wantW, wantH)
			}
			if last := c.LastFrame(); last.P != nil || last.Len != 0 {
				t.Fatal("a newly opened capture returned stale pixels")
			}
			t.Logf("%s: opened at %d × %d, empty frame cache", d.DeviceName, w, h)
			if !acquire {
				return
			}
			var fr Frame
			deadline := time.Now().Add(4 * time.Second)
			for fr.Len == 0 && time.Now().Before(deadline) {
				fr = c.NextFrame(150)
				if fr.Lost {
					t.Fatalf("%s lost capture while waiting for a frame", d.DeviceName)
				}
			}
			want := w * h * 4
			if fr.NV12 {
				want = w * h * 3 / 2
			}
			if fr.P == nil || fr.Len != want {
				t.Fatalf("%s returned %d frame bytes, want %d (timeout=%v, acquire=0x%08x)", d.DeviceName, fr.Len, want, fr.Timeout, c.lastAcquire())
			}
			last := c.LastFrame()
			if last.P != fr.P || last.Len != fr.Len || last.NV12 != fr.NV12 {
				t.Fatal("cached frame does not belong to the active capture")
			}
			t.Logf("%s: %d × %d, NV12=%v, cached layout verified", d.DeviceName, w, h, fr.NV12)
		}()
	}
}
