package media

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func buildNVCodecFixture(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "codec.exe")
	if b, err := exec.Command("g++", "-std=c++17", "-O2", "codec_fixture.cc", "-o", exe, "-ld3d11", "-ldxgi", "-lmfplat", "-lmfuuid", "-lmfreadwrite", "-lole32", "-loleaut32", "-luuid", "-luser32", "-lgdi32").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	return exe
}

func TestNVEncFrameBudget(t *testing.T) {
	exe := buildNVCodecFixture(t)
	for _, mode := range []string{"rate-test", "ring-test"} {
		t.Run(mode, func(t *testing.T) {
			if b, err := exec.Command(exe, mode).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, b)
			}
		})
	}
}

func TestNVCodecStreams(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_CODECS") != "1" {
		t.Skip("requires NVENC, ffmpeg and ffprobe")
	}
	exe := buildNVCodecFixture(t)
	for _, mode := range []string{"hevc", "av1", "hevc-pq", "av1-pq"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			run := func(name string, args ...string) []byte {
				t.Helper()
				cmd := exec.Command(name, args...)
				cmd.Dir = dir
				b, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v %s", err, b)
				}
				return b
			}
			run(exe, mode)
			codec, pq := strings.CutSuffix(mode, "-pq")
			format := codec
			if codec == "av1" {
				format = "obu"
			}
			for i, file := range []string{"first.bin", "restart.bin"} {
				b := run("ffprobe", "-v", "error", "-f", format, "-count_frames", "-show_streams", "-of", "json", file)
				var report struct{ Streams []map[string]any }
				if json.Unmarshal(b, &report) != nil || len(report.Streams) != 1 {
					t.Fatal(string(b))
				}
				s := report.Streams[0]
				pixel := "yuv420p"
				if pq {
					pixel = "yuv420p10le"
					if s["color_space"] != "bt2020nc" || s["color_transfer"] != "smpte2084" || s["color_primaries"] != "bt2020" {
						t.Fatal(s)
					}
				}
				if s["codec_name"] != codec || s["width"] != float64(3840) || s["height"] != float64(2160) || s["pix_fmt"] != pixel || s["nb_read_frames"] != "12" {
					t.Fatal(s)
				}
				raw := run("ffmpeg", "-v", "error", "-f", format, "-i", file, "-frames:v", "1", "-vf", "crop=2:2:0:0", "-pix_fmt", pixel, "-f", "rawvideo", "pipe:1")
				if len(raw) != 6 && !pq || pq && len(raw) != 12 {
					t.Fatal(strconv.Itoa(len(raw)))
				}
				y := int(raw[0])
				want := []int{30, 192}[i]
				if pq {
					y = int(binary.LittleEndian.Uint16(raw))
					want = []int{97, 721}[i]
				}
				if y < want-6 || y > want+6 {
					t.Fatalf("%s luma %d want %d", file, y, want)
				}
			}
		})
	}
}
