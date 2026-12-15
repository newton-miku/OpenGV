package desktopui

import (
	"strings"
	"testing"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

func TestHostFPSLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  int32
		hz   uint32
		want int32
	}{
		{"peer that never declared a ceiling keeps 144", 0, 0, desktopcore.LegacyQualityFPS},
		{"declared ceiling", 240, 0, 240},
		{"protocol ceiling wins", 1000, 0, proto.MaxQualityFPS},
		{"60 Hz panel caps the ceiling", 240, 60, 60},
		{"144 Hz panel keeps its mode", 240, 144, 144},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{HostMaxFPS: tc.max, HostDisplayHz: tc.hz}
			if got := s.clampRequestFPS(proto.MaxQualityFPS); got != tc.want {
				t.Fatalf("max request = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestFPSSupportedToleratesDriverHzRounding(t *testing.T) {
	for _, tc := range []struct {
		hz   uint32
		fps  int32
		want bool
	}{
		{59, 60, true}, // 59.94 Hz panels report 59
		{60, 120, false},
		{60, 240, false},
		{144, 144, true},
		{0, 240, false}, // undeclared peer keeps the legacy 144 ceiling
		{0, 0, true},    // follow-host stays selectable
	} {
		s := &Session{HostDisplayHz: tc.hz}
		if got := s.fpsSupported(tc.fps); got != tc.want {
			t.Fatalf("fpsSupported(%d) on %d Hz = %v, want %v", tc.fps, tc.hz, got, tc.want)
		}
	}
}

func TestModeSupportedNeedsCadenceAndCapture(t *testing.T) {
	fourK := sessionQualityModes[len(sessionQualityModes)-1]
	if fourK.fps != 240 || fourK.minWidth != fourKWidth {
		t.Fatalf("tail preset %+v is not 4K240", fourK)
	}
	low := sessionQualityModes[0]
	if !(&Session{}).modeSupported(low) {
		t.Fatal("the smooth preset must stay available to an undeclared peer")
	}
	if (&Session{HostMaxFPS: 240, HostDisplayHz: 60}).modeSupported(fourK) {
		t.Fatal("a 60 Hz panel must not offer 4K240")
	}
	if !(&Session{HostMaxFPS: 240, HostDisplayHz: 240}).modeSupported(fourK) {
		t.Fatal("a 240 Hz panel with an unknown capture size must keep 4K240 selectable")
	}
	if (&Session{HostMaxFPS: 240, HostDisplayHz: 240, HostWidth: 1920, HostHeight: 1080}).modeSupported(fourK) {
		t.Fatal("a 1080p capture must not offer 4K")
	}
	if (&Session{HostDisplayHz: 30}).modeSupported(sessionQualityModes[1]) {
		t.Fatal("a 30 Hz panel must not offer the 60 fps preset")
	}
}

func TestQualityCeilingNoteExplainsDisabledTiers(t *testing.T) {
	if got := (&Session{}).qualityCeilingNote(); !strings.Contains(got, "144 fps") {
		t.Fatalf("undeclared peer note %q must name the legacy 144 ceiling", got)
	}
	for _, maxFPS := range []int32{0, 144} {
		s := &Session{HostMaxFPS: maxFPS, HostDisplayHz: 240}
		if got := s.qualityCeilingNote(); !strings.Contains(got, "144 fps") || strings.Contains(got, "240 Hz") || s.fpsSupported(145) {
			t.Fatalf("wire limit mistaken for display rounding: %q", got)
		}
	}
	got := (&Session{HostMaxFPS: 240, HostDisplayHz: 60, HostWidth: 1920, HostHeight: 1080}).qualityCeilingNote()
	if !strings.Contains(got, "60 Hz") || !strings.Contains(got, "1920×1080") {
		t.Fatalf("note %q must name both the refresh rate and the capture size", got)
	}
	if got := (&Session{HostMaxFPS: 240, HostDisplayHz: 240, HostWidth: fourKWidth, HostHeight: fourKHeight}).qualityCeilingNote(); got != "" {
		t.Fatalf("a 4K240-capable peer needs no note, got %q", got)
	}
}

func TestClampRequestFPSKeepsHostsAlive(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  int32
		hz   uint32
		in   int32
		want int32
	}{
		{"legacy peer never sees more than 144", 0, 0, 240, desktopcore.LegacyQualityFPS},
		{"60 Hz panel gets its own rate", 240, 60, 240, 60},
		{"59 Hz panel still gets 60", 240, 59, 60, 60},
		{"capable peer keeps 240", 240, 240, 240, 240},
		{"legacy cap cannot round up", 0, 144, 145, 144},
		{"advertised cap cannot round up", 164, 165, 165, 164},
		{"display can round up", 165, 164, 165, 165},
		{"keep current is untouched", 240, 60, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{HostMaxFPS: tc.max, HostDisplayHz: tc.hz}
			if got := s.clampRequestFPS(tc.in); got != tc.want {
				t.Fatalf("clampRequestFPS(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}
