package proto

import "testing"

// The wire accepts an explicit cadence up to 240 FPS; 0 stays "keep current".
func TestValidQualityFPSBounds(t *testing.T) {
	for _, tc := range []struct {
		fps  uint32
		want bool
	}{
		{0, true},
		{14, false},
		{15, true},
		{30, true},
		{60, true},
		{90, true},
		{120, true},
		{144, true},
		{240, true},
		{241, false},
		{1000, false},
	} {
		if got := ValidQualityFPS(tc.fps); got != tc.want {
			t.Fatalf("ValidQualityFPS(%d) = %v, want %v", tc.fps, got, tc.want)
		}
	}
}

func TestQualitySettingsRoundTripsHighRefreshCadence(t *testing.T) {
	want := QualitySettings{ID: 3, Kbps: 80000, FPS: 240, Color: QualityColorStandard}
	got, err := ParseQualitySettings(want.Marshal())
	if err != nil || got != want {
		t.Fatalf("round trip %+v: %v; want %+v", got, err, want)
	}
	bad := want
	bad.FPS = 241
	if _, err := ParseQualitySettings(bad.Marshal()); err == nil {
		t.Fatal("ParseQualitySettings accepted 241 fps")
	}
}
