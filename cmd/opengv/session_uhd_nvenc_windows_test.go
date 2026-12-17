//go:build windows && ogv_traffic_test

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// Generate a short moving GOP in a private texture. Close the encoder
// before timed playback, so the viewer test doesn't also measure capture,
// concurrent encoding or the effect of waiting for the next GPU input.
func nvencPlaybackSource(t *testing.T, name string, codec byte, seconds, sample int) *uhdSource {
	t.Helper()
	defer openMyGoFixtureMedia(t)()
	c := &media.Capture{}
	defer c.Close()
	fps := uhdFixtureFPS(t)
	movie := &uhdSource{fps: fps, encoder: name + " · NVENC", samples: sample, restart: make(chan time.Time, 1)}
	var size, frags, biggest, keyB, nsplit int
	for i := 0; i < fps*seconds; i++ {
		if _, ok := media.TestRepaint(true, 2, i, false); !ok {
			t.Fatalf("private frame %d missing", i)
		}
		if i == 0 {
			if !media.NvencOpenFormat(fps, fps*uhdBitsPerFrame, codec) {
				t.Fatalf("NVENC %s: %s", name, media.NvencErr())
			}
			defer media.NvencClose()
		}
		tag := uint64(i) + 1 + (1 << 32)
		nal, key, status, out := media.NvencEncodeTracked(i == 0, tag)
		if status != 1 || len(nal) == 0 || out != tag || key != (i == 0) {
			t.Fatalf("encode: %s i=%d got %dB status=%d output=%d want=%d key=%v", name, i, len(nal), status, out, tag, key)
		}
		au := proto.PackVideo(codec, key, nal)
		code, isIDR, body := proto.UnpackVideo(au)
		if code != codec || isIDR != key || !bytes.Equal(nal, body) {
			t.Fatalf("envelope %s frame %d", name, i)
		}
		n := (len(au) + proto.VideoMTU - 1) / proto.VideoMTU
		if n < 1 || n > sessionMaxFragments {
			t.Fatalf("fragment count %d", n)
		}
		if i == 0 {
			keyB = len(au)
		}
		if n > 32 {
			nsplit++
		}
		frags += n
		size += len(au)
		biggest = max(biggest, n)
		movie.gop = append(movie.gop, au)
	}
	t.Logf("NV_MOVIE %s seconds=%d fps=%d keyB=%d dependents=%d bytes=%d frags=%d max_frags=%d paced=%d video_Mbps=%.3f", name, seconds, fps, keyB, len(movie.gop)-1, size, frags, biggest, nsplit, float64((size+frags*10)*8)/float64(seconds)/1e6)
	return movie
}

// TestMyGoUHDNVENC uses the same pacing, queue, DXGI and strict playback
// checks as the MF source. Only the requested codec is available; the
// fixture never supplies AVC to cover a decoder fallback.
func TestMyGoUHDNVENC(t *testing.T) {
	runNVPlayback(t, false)
}

func TestMyGoUHDNVENCPressure(t *testing.T) {
	requireUHDPressure(t)
	runNVPlayback(t, true)
}

func runNVPlayback(t *testing.T, pressure bool) {
	t.Helper()
	if os.Getenv("OGV_TEST_NV_MOVIE") != "1" {
		t.Skip("set OGV_TEST_NV_MOVIE=1 on an interactive desktop with NVENC")
	}
	if os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Fatal("set OGV_MYGO_TEST_CLIENT to a video-enabled build")
	}
	t.Setenv("OGV_TEST_UHD_STRICT", "1")
	exe, err := filepath.Abs(os.Getenv("OGV_MYGO_TEST_CLIENT"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OGV_MYGO_TEST_CLIENT", exe)
	t.Chdir(t.TempDir())
	sample, duration := 15, 1
	if s := os.Getenv("OGV_TEST_UHD_SAMPLES"); s != "" {
		var err error
		sample, err = strconv.Atoi(s)
		if err != nil || sample < uhdMinSamples || sample > 300 {
			t.Fatal("require 7-300 intervals")
		}
	}
	if s := os.Getenv("OGV_TEST_NV_SECONDS"); s != "" {
		var err error
		duration, err = strconv.Atoi(s)
		if err != nil || duration < 1 || duration > 4 {
			t.Fatal("require 1-4 second movie")
		}
	}
	for _, item := range []struct {
		name  string
		codec byte
	}{{"h264", 0}, {"hevc", proto.HEVC}, {"av1", proto.AV1}} {
		t.Run(item.name, func(t *testing.T) {
			movie := nvencPlaybackSource(t, item.name, item.codec, duration, sample)
			movie.pressure = pressure
			defer func() { t.Logf("NV_STREAM %s requests_including_initial=%d", item.name, movie.requests.Load()) }()
			runMyGoSource(t, false, false, false, true, nil, movie)
		})
	}
}
