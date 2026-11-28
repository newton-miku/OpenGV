package host

import (
	"bytes"
	"slices"
	"sync"
	"testing"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

func TestWebInviteGeometry(t *testing.T) {
	for _, tc := range []struct {
		w, h, outW, outH int
		rotation         uint32
	}{
		{1920, 1080, 1280, 720, 0}, {3840, 2160, 1280, 720, 0},
		{3440, 1440, 1280, 534, 0}, {5120, 1440, 1280, 360, 0},
		{1080, 1920, 404, 720, 0}, {1920, 1080, 404, 720, 90}, {1920, 1080, 404, 720, 270},
		{320, 180, 320, 180, 0}, {321, 181, 320, 180, 0}, {2, 2, 2, 2, 180},
	} {
		d := media.Display{Width: uint32(tc.w), Height: uint32(tc.h), Rotation: tc.rotation}
		if d.Rotation == 90 || d.Rotation == 270 {
			d.Width, d.Height = d.Height, d.Width
		}
		f, err := newWebInviteFrames(tc.w, tc.h, d)
		if err != nil || f.sourceW != tc.w || f.sourceH != tc.h || f.width != tc.outW || f.height != tc.outH || len(f.scratch) > webInviteWidth*webInviteHeight*4 {
			t.Fatalf("fit %dx%d/%d: want %dx%d with bounded storage: %v", tc.w, tc.h, tc.rotation, tc.outW, tc.outH, err)
		}
	}
	for _, tc := range []struct{ w, h, displayW, displayH, rot int }{
		{1, 1, 1, 1, 0}, {8193, 2, 8193, 2, 0}, {8000, 8000, 8000, 8000, 0},
		{8192, 2, 8192, 2, 0}, {720, 1280, 1280, 720, 0}, {2, 2, 2, 2, 45},
	} {
		f, err := newWebInviteFrames(tc.w, tc.h, media.Display{Width: uint32(tc.displayW), Height: uint32(tc.displayH), Rotation: uint32(tc.rot)})
		if err == nil || f != nil {
			t.Fatalf("accepted out-of-bounds or inconsistent geometry: %+v", tc)
		}
	}
}

func TestWebInviteFramePlanesAndRotation(t *testing.T) {
	// Raw pixels are numbered row-major, UV pairs have different U/V values.
	const w, h = 4, 2
	src := []byte{1, 2, 3, 4, 5, 6, 7, 8, 21, 41, 22, 42}
	bgra := make([]byte, w*h*4)
	for i, v := range src[:w*h] {
		copy(bgra[4*i:], []byte{v, v + 10, v + 20, 255})
	}
	for _, tc := range []struct {
		rotation uint32
		y, uv    []byte
	}{
		{0, []byte{1, 2, 3, 4, 5, 6, 7, 8}, []byte{21, 41, 22, 42}},
		{90, []byte{5, 1, 6, 2, 7, 3, 8, 4}, []byte{21, 41, 22, 42}},
		{180, []byte{8, 7, 6, 5, 4, 3, 2, 1}, []byte{22, 42, 21, 41}},
		{270, []byte{4, 8, 3, 7, 2, 6, 1, 5}, []byte{22, 42, 21, 41}},
	} {
		d := media.Display{Width: w, Height: h, Rotation: tc.rotation}
		if tc.rotation == 90 || tc.rotation == 270 {
			d.Width, d.Height = h, w
		}
		f, err := newWebInviteFrames(w, h, d)
		if err != nil {
			t.Fatal(err)
		}
		for _, nv12 := range []bool{false, true} {
			b := bgra
			var want []byte
			if nv12 {
				b, want = src, slices.Concat(tc.y, tc.uv)
			} else {
				for _, v := range tc.y {
					want = append(want, v, v+10, v+20, 255)
				}
			}
			fr := media.Frame{P: unsafe.Pointer(unsafe.SliceData(b)), Len: len(b), NV12: nv12}
			var got media.Frame
			if n := testing.AllocsPerRun(10, func() { got = f.fit(fr) }); n != 0 {
				t.Fatalf("%v allocations per frame", n)
			}
			if got.NV12 != nv12 || got.P == nil || got.Len != len(want) || !bytes.Equal(unsafe.Slice((*byte)(got.P), got.Len), want) {
				t.Fatalf("rotation=%d NV12=%t: bad output pixels or length", tc.rotation, nv12)
			}
			if (got.P == fr.P) != (tc.rotation == 0) {
				t.Fatal("direct sample used outside the unchanged tight layout")
			}
		}
	}
}

func TestWebInviteDownscaleCentersAndMalformed(t *testing.T) {
	// Odd BGRA 5x3 fits 4x2. Both axes interpolate between pixel centers.
	f, err := newWebInviteFrames(5, 3, media.Display{Width: 5, Height: 3})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 5*3*4)
	for i := range len(b) / 4 {
		b[4*i] = byte(i + 1)
	}
	fr := media.Frame{P: unsafe.Pointer(unsafe.SliceData(b)), Len: len(b)}
	out := f.fit(fr)
	if out.P == nil || out.Len != 4*2*4 {
		t.Fatal("odd BGRA did not fit the even encoder layout")
	}
	for i, want := range []byte{2, 4, 5, 6, 10, 11, 12, 14} {
		if got := f.scratch[4*i]; got != want {
			t.Fatalf("pixel %d = %d, want %d", i, got, want)
		}
	}
	for _, bad := range []media.Frame{
		{}, {P: fr.P, Len: fr.Len - 1}, {P: fr.P, Len: fr.Len + 1},
		{P: fr.P, Len: 1 << 30}, {P: fr.P, Len: fr.Len, Lost: true},
		{P: fr.P, Len: fr.Len, Timeout: true}, {P: fr.P, Len: 5 * 3 * 3 / 2, NV12: true},
	} {
		f.fit(fr) // put nonzero old pixels back before each rejected frame
		if got := f.fit(bad); got != (media.Frame{}) || !bytes.Equal(f.scratch, make([]byte, len(f.scratch))) {
			t.Fatal("invalid capture returned/stored stale pixels")
		}
	}
}

func TestWebInviteDownscaleTightNV12(t *testing.T) {
	// 2:1 reduction averages the four source centers. Each interleaved
	// U/V pair is independently filtered on its own half-resolution lattice.
	const w, h = 2560, 8
	f, err := newWebInviteFrames(w, h, media.Display{Width: w, Height: h})
	if err != nil || f.width != 1280 || f.height != 4 {
		t.Fatalf("downscale setup: %v", err)
	}
	b := make([]byte, w*h*3/2)
	for y := range h {
		for x := range w {
			b[y*w+x] = byte(17*y + 3*x)
		}
	}
	for y := range h / 2 {
		for x := range w / 2 {
			u := byte(13*y + 5*x)
			i := w*h + y*w + x*2
			b[i], b[i+1] = u, 255-u
		}
	}
	fr := media.Frame{P: unsafe.Pointer(unsafe.SliceData(b)), Len: len(b), NV12: true}
	var got media.Frame
	if n := testing.AllocsPerRun(5, func() { got = f.fit(fr) }); n != 0 || got.P == nil || got.Len != 1280*4*3/2 || !got.NV12 {
		t.Fatalf("tight NV12 result len=%d, NV12=%t, allocs=%v", got.Len, got.NV12, n)
	}
	out := unsafe.Slice((*byte)(got.P), got.Len)
	for y := range f.height {
		for x := range f.width {
			p := 2*y*w + 2*x
			want := byte((int(b[p]) + int(b[p+1]) + int(b[p+w]) + int(b[p+w+1]) + 2) / 4)
			if out[y*f.width+x] != want {
				t.Fatalf("wrong luma at %d,%d", x, y)
			}
		}
	}
	for y := range f.height / 2 {
		for x := range f.width / 2 {
			dst := f.width*f.height + y*f.width + 2*x
			src := w*h + 2*y*w + 4*x
			avg := func(k int) byte {
				i := src + k
				return byte((int(b[i]) + int(b[i+2]) + int(b[i+w]) + int(b[i+w+2]) + 2) / 4)
			}
			if out[dst] != avg(0) || out[dst+1] != avg(1) {
				t.Fatalf("wrong interleaved chroma at %d,%d", x, y)
			}
		}
	}
}

func TestWebInvitePreservesPhysicalInputRect(t *testing.T) {
	s, effects := newShutdownSession(false)
	d := media.Display{DeviceName: "generated", Width: 1080, Height: 1920, X: -1080, Y: 42, Rotation: 90}
	f, err := newWebInviteFrames(1920, 1080, d)
	if err != nil {
		t.Fatal(err)
	}
	s.inviteFrames, s.capW, s.capH = f, f.width, f.height
	s.setActiveDisplay(0, d) // injected test spy, never touches system input
	if s.capW != 404 || s.capH != 720 || s.inputDisplay != d || !slices.Equal(effects.snapshot(), []string{"rect -1080 42 0 1962"}) {
		t.Fatalf("input rect incorrectly based on fitted output: %v", effects.snapshot())
	}
}

func TestWebInviteQualityCeilings(t *testing.T) {
	s, l := remoteProfile(t) // in-memory control writer, no capture or real transport
	s.desktop.relayMaxKbps = 0
	s.h.webInvite = true
	s.publishProfile(videoProfile{30, 4000})
	s.h.maxBitrate.Store(4000)
	for _, tc := range []struct{ fps, kbps, wantFPS, wantKbps uint32 }{
		{144, 200000, 30, 4000}, {15, 1200, 15, 1200}, {0, 8000, 15, 4000},
	} {
		q := proto.QualitySettings{ID: 3, FPS: tc.fps, Kbps: tc.kbps}
		if err := s.queueQualitySettings(q.Marshal()); err != nil {
			t.Fatal(err)
		}
		want := videoProfile{int32(tc.wantFPS), int32(tc.wantKbps)}
		if !s.applyPendingQuality(func(p videoProfile) bool { return p == want }, noProfileRestart) || s.activeProfile() != want || s.h.maxBitrate.Load() != want.kbps {
			t.Fatalf("request %d/%d exceeded application ceiling or was misreported", tc.fps, tc.kbps)
		}
		got, err := proto.ParseQualitySettings(l.messages[len(l.messages)-1].Payload)
		if err != nil || got.FPS != tc.wantFPS || got.Kbps != tc.wantKbps || got.ID != q.ID {
			t.Fatalf("incorrect applied reply: %+v, %v", got, err)
		}
	}
}

func TestWebInviteNoAudioWorker(t *testing.T) {
	for _, tc := range []struct {
		host *Host
		want int
	}{
		{&Host{localAssistance: true, webInvite: true}, 0},
		{&Host{localAssistance: true}, 1}, {&Host{}, 1},
	} {
		var wg sync.WaitGroup
		calls := 0
		tc.host.startSessionAudio(&wg, func() { calls++ })
		wg.Wait()
		if calls != tc.want {
			t.Fatalf("web=%t LAN=%t audio worker started %d times; want %d", tc.host.webInvite, tc.host.localAssistance, calls, tc.want)
		}
	}
}

func TestWebInviteCannotStartWithoutRole(t *testing.T) {
	if h, err := StartWebInviteAssistance(nil); h != nil || err == nil {
		t.Fatal("missing role callback must fail before starting a listener or native services")
	}
}
