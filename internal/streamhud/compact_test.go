package streamhud

import (
	"strings"
	"testing"
	"time"
)

func TestMeasuredSample(t *testing.T) {
	h := Sample{
		Duration:  Duration(5*time.Minute + 12*time.Second),
		Transport: "UDP P2P", FPS: "1.86 fps", Bitrate: Bitrate(639.44),
		RTT: "27 ms", Interval: "30.8 ms", Loss: "0.0%", Resolution: "1920 × 1080",
	}
	if rows := strings.Join(h.Rows(), "|"); rows != "00:05:12|UDP P2P|2 fps|639.4 Kbps|27 ms|31 ms frm.|0.0% loss|1080p" {
		t.Fatal(rows)
	}
	if rows := (Sample{RTT: "—", FPS: "0.0 fps"}).Rows(); len(rows) != 1 || rows[0] != "0 fps" {
		t.Fatal(rows)
	}
}
func TestCompactResolution(t *testing.T) {
	for raw, want := range map[string]string{
		"2560x1080": "1080p", "1080 × 2560": "1080p", "3840×1600": "1600p", "2560x1440": "2K", "3840 × 2160": "4K", "4096x2160": "4K", "7680x4320": "4320p", "1080p": "1080p",
	} {
		if got := compactStatResolution(raw); got != want {
			t.Fatalf("%q got %q want %q", raw, got, want)
		}
	}
}
