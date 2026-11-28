package host

import (
	"encoding/json"
	"testing"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

func TestSelectedRefreshNeedsMatchingAdmittedOutput(t *testing.T) {
	for _, tc := range []struct {
		name, device     string
		w, h, mw, mh, hz int
		ok, queried      bool
		want             uint32
	}{
		{"named-144", "fixture-display", 1920, 1080, 1920, 1080, 144, true, true, 144},
		{"rounded-mode", "fixture-display", 1920, 1080, 1920, 1080, 59, true, true, 59},
		{"blank", "", 1920, 1080, 1920, 1080, 144, true, false, 0},
		{"nul", "name\x00other", 1920, 1080, 1920, 1080, 144, true, false, 0},
		{"no-frame", "fixture-display", 0, 1080, 1920, 1080, 144, true, false, 0},
		{"rotated", "fixture-display", 1080, 1920, 1920, 1080, 144, true, true, 0},
		{"unplugged", "fixture-display", 1920, 1080, 1920, 1080, 144, false, true, 0},
		{"default-rate", "fixture-display", 1920, 1080, 1920, 1080, 1, true, true, 0},
		{"invalid-high", "fixture-display", 1920, 1080, 1920, 1080, 65535, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			got := selectedRefreshHint(tc.device, tc.w, tc.h, func(d string) (int, int, int, bool) {
				if called || d != tc.device {
					t.Fatalf("unexpected mode query %q", d)
				}
				called = true
				return tc.mw, tc.mh, tc.hz, tc.ok
			})
			if got != tc.want || called != tc.queried {
				t.Fatalf("got %d queried %t; want %d %t", got, called, tc.want, tc.queried)
			}
		})
	}
}

func TestPeerRefreshReportIsOptionalAndNotEncoderFPS(t *testing.T) {
	s, link := remoteProfile(t)
	s.publishProfile(videoProfile{30, 5000})
	for _, hz := range []uint32{0, 144, 0} {
		s.displayRefreshHz = hz
		s.reportEncoder("fixture")
		m := link.messages[len(link.messages)-1]
		var fields map[string]json.RawMessage
		var pi ident.PeerInfo
		if m.Type != proto.CtrlPeerInfo || len(m.Payload) < 4 || json.Unmarshal(m.Payload[4:], &fields) != nil || json.Unmarshal(m.Payload[4:], &pi) != nil {
			t.Fatal("missing peer info")
		}
		_, present := fields["displayRefreshHz"]
		if pi.DisplayRefreshHz != hz || present != (hz != 0) || pi.ActiveVideoFPS != 30 {
			t.Fatalf("mode %d: present=%v, active fps=%d, hint=%d", hz, present, pi.ActiveVideoFPS, pi.DisplayRefreshHz)
		}
	}
}
