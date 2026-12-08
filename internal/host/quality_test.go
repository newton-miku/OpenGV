package host

import (
	"net"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestQualityEncoderResult(t *testing.T) {
	for _, apply := range []bool{true, false} {
		t.Run(map[bool]string{true: "applied", false: "encoder-failure"}[apply], func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = client.SetDeadline(time.Now().Add(time.Second))
			h := &Host{}
			h.bitrate.Store(8000)
			h.maxBitrate.Store(8000)
			h.fps.Store(120)
			s := &session{h: h, c: server}
			s.requestedRate.Store(6000)
			req := proto.QualityChange{ID: 7, Kbps: 30000}
			if err := s.queueQuality(req.Marshal()); err != nil {
				t.Fatal(err)
			}
			if h.maxBitrate.Load() != 8000 {
				t.Fatal("changed before encoder applied")
			}
			done := make(chan bool, 1)
			go func() {
				done <- s.applyPendingQuality(func(p videoProfile) bool {
					return p == (videoProfile{120, 30000}) && apply
				}, noProfileRestart)
			}()
			typ, err := proto.ReadType(client)
			if err != nil || typ != proto.CtrlQualityResult {
				t.Fatalf("message %d: %v", typ, err)
			}
			body, err := proto.ReadN(client, proto.QualityMessageSize)
			if err != nil {
				t.Fatal(err)
			}
			got, err := proto.ParseQualityChange(body)
			want, limit := req, int32(30000)
			if !apply {
				want.Kbps = 0
				limit = 8000
			}
			if err != nil || got != want || !<-done {
				t.Fatalf("reply %+v: %v; want %+v", got, err, want)
			}
			if h.maxBitrate.Load() != limit || h.bitrate.Load() != limit || h.fps.Load() != 120 || s.requestedRate.Load() != 0 || s.qualityRequest.Load() != nil {
				t.Fatal("incorrect encoder state after quality change")
			}
		})
	}
}

func TestClampFPSBoundsRequests(t *testing.T) {
	for _, tc := range []struct {
		name string
		hz   uint32
		in   int32
		want int32
	}{
		{"unknown display mode keeps the protocol ceiling", 0, 240, 240},
		{"above the protocol ceiling", 0, 1000, proto.MaxQualityFPS},
		{"60 Hz panel cannot run 240", 60, 240, 60},
		{"59.94 Hz panel still accepts 60", 59, 60, 60},
		{"144 Hz panel keeps an explicit 144", 144, 144, 144},
		{"keep-current request stays zero", 60, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{displayRefreshHz: tc.hz}
			if got := s.clampFPS(tc.in); got != tc.want {
				t.Fatalf("clampFPS(%d) on %d Hz = %d, want %d", tc.in, tc.hz, got, tc.want)
			}
		})
	}
}

// A 4K240 request on a 60 Hz panel must be answered with the cadence that will
// actually run, so the controller can show it instead of the requested one.
func TestQualityReplyCarriesClampedCadence(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(time.Second))
	h := &Host{}
	h.bitrate.Store(8000)
	h.maxBitrate.Store(8000)
	h.fps.Store(30)
	s := &session{h: h, c: server, displayRefreshHz: 60}
	if err := s.queueQualitySettings((proto.QualitySettings{ID: 9, FPS: 240, Kbps: 80000}).Marshal()); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		done <- s.applyPendingQuality(func(p videoProfile) bool { return p == (videoProfile{60, 80000}) }, noProfileRestart)
	}()
	typ, err := proto.ReadType(client)
	if err != nil || typ != proto.CtrlQualityApplied {
		t.Fatalf("message %d: %v", typ, err)
	}
	body, err := proto.ReadN(client, proto.QualitySettingsSize)
	if err != nil {
		t.Fatal(err)
	}
	got, err := proto.ParseQualitySettings(body)
	if err != nil || got.ID != 9 || got.FPS != 60 || got.Kbps != 80000 {
		t.Fatalf("reply %+v: %v; want id 9 at 60 fps / 80000 kbps", got, err)
	}
	if !<-done || h.fps.Load() != 60 {
		t.Fatalf("applied=%v fps=%d, want 60", <-done, h.fps.Load())
	}
}
func TestQualityReadOnly(t *testing.T) {
	s := &session{watchOnly: true}
	if err := s.queueQuality((proto.QualityChange{ID: 1, Kbps: 14000}).Marshal()); err == nil || s.qualityRequest.Load() != nil {
		t.Fatal("watch session queued a bitrate change")
	}
}
