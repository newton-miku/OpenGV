//go:build ogv_traffic_test

package host

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/proto"
)

// Test-only bridge to TestMyGoUHDWake. Record actual packetizer output
// for this synthetic schedule, not a desktop or an application protocol.
// Each entry is a source tick, packet length (both LE uint32), and packet.
func TestRecordNVENCWake(t *testing.T) {
	dir := os.Getenv("OGV_TEST_NV_WAKE_DIR")
	if dir == "" {
		t.Skip("requires an isolated output directory and NVENC")
	}
	if !filepath.IsAbs(dir) || os.Getenv("OGV_TEST_NV_VERIFY") != "1" {
		t.Fatal("need an absolute directory and FFmpeg verification")
	}
	isolateTrafficLog(t)
	for _, codec := range []string{"h264", "hevc", "av1"} {
		t.Run(codec, func(t *testing.T) {
			var spool bytes.Buffer
			run := trafficCase{scene: "wake", codec: codec, uhd: true, seconds: 12, paced: true}
			totals := recordTraffic(t, run, func(tick int, d []byte) {
				if len(d) < 11 || len(d) > 10+proto.VideoMTU {
					t.Fatal("unexpected packet")
				}
				var h [8]byte
				binary.LittleEndian.PutUint32(h[:], uint32(tick))
				binary.LittleEndian.PutUint32(h[4:], uint32(len(d)))
				spool.Write(h[:])
				spool.Write(d)
			})
			if totals.lastFrames != 1 || totals.finalTickBytes == 0 || totals.refreshes != 0 || totals.frames != 109 {
				t.Fatalf("unexpected wake: %+v", totals)
			}
			f, err := os.OpenFile(filepath.Join(dir, codec+".wake"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			n, err := f.Write(spool.Bytes())
			if fail := f.Close(); fail != nil || err != nil || n != spool.Len() {
				t.Fatal("recording failed", err, fail)
			}
			t.Logf("NV_RECORD %s bytes=%d frames=%d last_B=%d", codec, n, totals.frames+1, totals.finalTickBytes)
		})
	}
}
