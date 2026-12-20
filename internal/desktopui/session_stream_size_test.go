package desktopui

import (
	"testing"

	"opengv/internal/proto"
)

func TestSessionStreamSizeChoices(t *testing.T) {
	for _, tc := range []struct {
		width, height  int
		tier, selected uint32
		w, h           int
	}{
		{3440, 1440, 1080, 0, 1920, 802},
		{1440, 3440, 1080, 0, 802, 1920},
		{1920, 1200, 1080, 0, 1728, 1080},
		{1920, 1080, 1080, 0, 1920, 1080},
		{2560, 1080, 1440, 0, 2560, 1080},
		{3440, 1440, 2160, 0, 0, 0}, // no "4K" for the native ultrawide
		{1024, 768, 1440, 0, 0, 0},
		{1024, 768, 1440, 1440, 1024, 768}, // selected before changing displays
		{1024, 768, proto.StreamNative, 0, 1024, 768},
		{0, 720, 720, 0, 0, 0},
	} {
		s := Session{StreamSourceWidth: tc.width, StreamSourceHeight: tc.height, StreamTier: tc.selected}
		if w, h := s.streamTierSize(tc.tier); w != tc.w || h != tc.h {
			t.Errorf("%+v: got %dx%d", tc, w, h)
		}
	}
}

func TestSessionStreamSizeAdmission(t *testing.T) {
	s := Session{}
	if s.canSelectStreamSize() {
		t.Fatal("no callback")
	}
	s.OnStreamSize = func(uint32) {}
	for _, block := range []*bool{&s.ViewOnly, &s.Ended, &s.DisplayBusy, &s.StreamChanging, &s.QualityBusy} {
		*block = true
		if s.canSelectStreamSize() {
			t.Fatal("stale menu item still enabled")
		}
		*block = false
	}
	if !s.canSelectStreamSize() {
		t.Fatal("controls not restored")
	}
}
