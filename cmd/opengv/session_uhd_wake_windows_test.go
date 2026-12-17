//go:build windows && ogv_traffic_test

package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

// Replay TestRecordNVENCWake on loopback. The stream contains the first
// 109 source ticks, then a single dependent picture at 12 seconds. A
// request for a fresh IDR cannot conceal a missing picture in this test.
type wakePicture struct {
	tick    uint32
	id      uint16
	packets [][]byte
	size    int
}

func readWakeRecording(t *testing.T, name string, codec byte) []wakePicture {
	t.Helper()
	f, err := os.Open(filepath.Join(os.Getenv("OGV_TEST_NV_WAKE_DIR"), name+".wake"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const maxRecording = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxRecording+1))
	if err != nil || len(raw) > maxRecording {
		t.Fatal("missing or oversized recording", err)
	}
	var count uint16
	var frames []wakePicture
	var whole []byte
	for len(raw) > 0 {
		if len(raw) < 8 {
			t.Fatal("short record")
		}
		tick, n := binary.LittleEndian.Uint32(raw), binary.LittleEndian.Uint32(raw[4:])
		if n > proto.VideoMTU+10 || n < 11 || int(n)+8 > len(raw) {
			t.Fatal("bad record size")
		}
		d := raw[8 : 8+n]
		raw = raw[8+n:]
		h, ok := proto.ParseVideoFrag(d)
		if !ok || int(h.PayloadLen)+10 != len(d) || h.FragCount > sessionMaxFragments || h.FragIdx >= h.FragCount {
			t.Fatal("bad video packet")
		}
		if h.FragIdx == 0 {
			want := uint32(len(frames))
			if want == 109 {
				want = 12 * 144
			}
			if len(frames) >= 110 || tick != want {
				t.Fatal("unexpected wake tick", tick)
			}
			count = h.FragCount
			if len(whole) > 0 || int(h.FrameID) != len(frames) {
				t.Fatal("bad frame order")
			}
			frames = append(frames, wakePicture{tick: tick, id: h.FrameID})
		}
		if len(frames) == 0 {
			t.Fatal("missing first packet")
		}
		fr := &frames[len(frames)-1]
		if count != h.FragCount || fr.tick != tick || fr.id != h.FrameID || len(fr.packets) != int(h.FragIdx) {
			t.Fatal("bad picture data")
		}
		fr.size += len(d)
		fr.packets = append(fr.packets, d)
		whole = append(whole, d[10:]...)
		if h.FragIdx+1 == h.FragCount {
			typ, key, pic := proto.UnpackVideo(whole)
			if typ != codec || key != (tick == 0) || len(pic) == 0 {
				t.Fatal("incorrect picture at", tick, typ, key)
			}
			whole = whole[:0]
		}
	}
	if len(whole) != 0 || len(frames) != 110 {
		t.Fatalf("wrong wake timing: %d frames", len(frames))
	}
	return frames
}

func TestMyGoUHDWake(t *testing.T) {
	runUHDWake(t, false, false)
}

// Repeat the very same start in isolation for investigating sporadic cold
// decoder pressure. Never treat this shorter test as wake verification.
func TestMyGoUHDColdStart(t *testing.T) {
	runUHDWake(t, true, false)
}

// A pressure run must actually enter automatic readback. Do not accept a
// mixed path in either of the ordinary DXGI checks above.
func TestMyGoUHDPressureWake(t *testing.T) {
	mode := os.Getenv("OGV_TEST_PRESSURE_WAKE")
	if mode != "cold" && mode != "wake" {
		t.Skip("requires a saturated GPU and the private wake recording")
	}
	if os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1" {
		t.Fatal("pressure recovery requires sharing at session start")
	}
	runUHDWake(t, mode == "cold", true)
}

func runUHDWake(t *testing.T, startOnly, pressure bool) {
	t.Helper()
	exe := os.Getenv("OGV_MYGO_TEST_CLIENT")
	dir := os.Getenv("OGV_TEST_NV_WAKE_DIR")
	if dir == "" {
		t.Skip("requires the private NVENC wake recording")
	}
	if !filepath.IsAbs(exe) || !filepath.IsAbs(dir) {
		t.Fatal("set absolute paths to OGV_MYGO_TEST_CLIENT and OGV_TEST_NV_WAKE_DIR")
	}
	t.Chdir(t.TempDir())
	for _, item := range []struct {
		name  string
		codec byte
	}{{"h264", 0}, {"hevc", proto.HEVC}, {"av1", proto.AV1}} {
		t.Run(item.name, func(t *testing.T) {
			frames := readWakeRecording(t, item.name, item.codec)
			var tail, beacons, keys atomic.Uint32
			hooks := &mygoFixtureSwitch{
				profile: &proto.ServerInfo{Width: uhdWidth, Height: uhdHeight, FPS: 144, BitrateKbps: 60000},
				onHeartbeat: func(ctrl net.Conn) error {
					p, e := json.Marshal(ident.PeerInfo{VideoRepairV1: true, LimitedAssist: true, VideoTailV1: tail.Load()})
					if e != nil {
						return e
					}
					beacons.Add(1)
					return proto.WriteMsg(ctrl, proto.CtrlPeerInfo, proto.Blob(p))
				},
				onKeyframe: func() { keys.Add(1) },
			}
			s := startMinimizeSession(t, exe, hooks)
			if s.dst == nil || !s.dst.IP.IsLoopback() {
				t.Fatal("must be loopback")
			}
			send := func(fr wakePicture) {
				t.Helper()
				s.checkRunning(t, "live private stream")
				if err := s.video.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				for ix, d := range fr.packets {
					if len(fr.packets) > 32 && ix > 0 && ix%16 == 0 {
						time.Sleep(time.Millisecond)
					}
					if n, err := s.video.WriteToUDP(d, s.dst); err != nil || n != len(d) {
						t.Fatalf("short send: %d %v", n, err)
					}
				}
				tail.Store(uint32(fr.id) + 1)
			}
			start := time.Now()
			for _, fr := range frames[:109] {
				time.Sleep(time.Until(start.Add(time.Duration(fr.tick) * time.Second / 144)))
				send(fr)
			}
			before := s.wait(t, "before wake", func(a, b loopbackReading) bool {
				return b.Received == 109 && b.Presented > 0 && sameMinimizeFrames(a, b)
			})
			key0 := keys.Load()
			beacons0 := beacons.Load()
			if !startOnly {
				time.Sleep(time.Until(start.Add(12 * time.Second)))
				s.checkRunning(t, "after idle")
			}
			_, seq := s.samples()
			last := seq[len(seq)-1]
			var merged, dropped uint64
			for _, a := range seq {
				merged += a.ReadbackMerged
				dropped += a.QueueDrops
				if p := a.Pipeline; p != nil && (p.Feed.N > 0 || p.FirstEviction != nil) {
					t.Logf("NV_BOOT_STAGES %s first_us=%d feed=%s worker=%s map=%s handoff=%s held_us=%d pressure=%d first_drop=%+v", item.name, p.FirstFeedUS, p.Feed, p.Worker, p.MapWait, p.Handoff, a.QueueMaxUS, p.PressureDrops, p.FirstEviction)
				}
			}
			t.Logf("NV_BOOT %s first recv/dec/merge/drop=%d/%d/%d/%d keys=%d", item.name, before.Received, before.Decoded, merged, dropped, key0)
			checkPath := func(r loopbackReading) bool {
				if !pressure {
					return checkUHDPath(t, r)
				}
				p := r.Pipeline
				if p == nil || !p.PressureReadback || p.NV12Presents <= p.BootNV12Presents ||
					p.NV12Presents+p.SharedPresents != r.Presented {
					t.Fatalf("missing automatic NV12 presentation: %+v", p)
				}
				t.Logf("NV_PRESSURE %s shared=%d NV12=%d boot=%d", item.name, p.SharedPresents, p.NV12Presents, p.BootNV12Presents)
				return false
			}
			if before.Decoded+merged != 109 || dropped != 0 || key0 != 0 || merged > 4 ||
				merged != 0 && (item.codec == proto.HEVC || !pressure && os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1") {
				t.Fatal("lost reference before idle")
			}
			if pressure || startOnly {
				checkPath(before)
			}
			if startOnly {
				s.close(t)
				return
			}
			if elapsed := time.Since(start); elapsed < 12*time.Second || elapsed > 13*time.Second {
				t.Fatal("invalid fixture time", elapsed)
			}
			if !sameMinimizeFrames(before, last) || keys.Load() != key0 || beacons.Load() <= beacons0 {
				t.Fatalf("not quiet; keys %d->%d; beacons %d->%d", key0, keys.Load(), beacons0, beacons.Load())
			}
			send(frames[109])
			after := s.wait(t, "after wake", func(a, b loopbackReading) bool {
				return b.Received == 110 && b.Presented > before.Presented && sameMinimizeFrames(a, b)
			})
			shared := checkPath(after)
			if pressure && after.Pipeline.NV12Presents != before.Pipeline.NV12Presents+1 {
				t.Fatal("expected exactly one new NV12 picture on wake")
			}
			t.Logf("NV_WAKE_VIEW %s initial recv/dec/present=%d/%d/%d bytes_final=%d wake recv/dec/present=%d/%d/%d requests startup=%d later=%d beacons=%d shared=%t", item.name, before.Received, before.Decoded, before.Presented, frames[109].size, after.Received-before.Received, after.Decoded-before.Decoded, after.Presented-before.Presented, key0, keys.Load()-key0, beacons.Load(), shared)
			if after.Decoded != before.Decoded+1 || after.Presented != before.Presented+1 || keys.Load() != key0 {
				t.Fatal("bad wake output")
			}
			s.close(t)
		})
	}
}
