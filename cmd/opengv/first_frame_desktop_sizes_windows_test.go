package main

import (
	"fmt"
	"opengv/internal/media"
	"runtime"
	"testing"
	"time"
)

// Encode generated pixels, never the local desktop. Check what the Windows MFT hands to MyGo.
func TestDesktopFirstFrameNativeSizes(t *testing.T) {
	for _, dim := range [][2]int{{640, 480}, {1920, 1080}, {1366, 768}} {
		t.Run(fmt.Sprintf("%dx%d", dim[0], dim[1]), func(t *testing.T) {
			w, h := dim[0], dim[1]
			idr := encodeMyGoFixture(t, w, h)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			if err := media.Init(); err != nil {
				t.Fatal(err)
			}
			defer media.Shutdown()
			d, err := media.OpenDecoder(w, h, fixtureFPS)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
				d.Feed(idr)
				_, ow, oh, n, ok := d.NextRawSized()
				if ok {
					d.Pop()
					if ow != w || oh != h || n != w*h*3/2 {
						t.Fatalf("first frame %dx%d / %d bytes; want %dx%d / %d bytes", ow, oh, n, w, h, w*h*3/2)
					}
					return
				}
			}
			t.Fatal("no decodable first frame")
		})
	}
}
