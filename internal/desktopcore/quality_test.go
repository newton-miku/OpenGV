package desktopcore

import (
	"testing"

	"opengv/internal/proto"
)

func TestQualityFPSLimits(t *testing.T) {
	for _, tc := range []struct {
		declared int32
		hz       uint32
		in, want int32
	}{
		{0, 0, 145, LegacyQualityFPS},
		{0, 240, 146, LegacyQualityFPS},
		{164, 165, 165, 164},
		{165, 164, 165, 165},
		{59, 59, 60, 59},
		{240, 59, 60, 60},
		{240, 59, 144, 59},
		{240, 60, 0, 0},
		{240, ^uint32(0), 165, 165},
		{1000, 360, 241, proto.MaxQualityFPS},
	} {
		if got := ClampQualityFPS(tc.in, tc.declared, tc.hz); got != tc.want {
			t.Errorf("ClampQualityFPS(%d, %d, %d) = %d, want %d", tc.in, tc.declared, tc.hz, got, tc.want)
		}
	}
}
