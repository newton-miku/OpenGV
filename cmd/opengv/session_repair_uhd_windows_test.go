package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

// The ordinary playback and recovery fixtures remain legacy hosts, even
// when all three opt-ins are present in the same go test invocation.
func TestMyGoUHDRepair(t *testing.T) {
	if os.Getenv("OGV_TEST_UHD_REPAIR") != "1" || os.Getenv("OGV_TEST_UHD_PLAYBACK") != "1" || os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Skip("requires OGV_TEST_UHD_REPAIR=1, OGV_TEST_UHD_PLAYBACK=1 and OGV_MYGO_TEST_CLIENT")
	}
	t.Setenv("OGV_TEST_UHD_FPS", "144")
	src := newUHDSource(t)
	src.repair = &uhdRepair{miss: os.Getenv("OGV_TEST_UHD_REPAIR_MISS") == "1"}
	runMyGoSource(t, false, false, false, true, nil, src)
	src.repair.check(t, src.requests.Load()) // feed and control reader have both joined
}

const uhdRepairWatch = 200 * time.Millisecond

type uhdRepair struct {
	miss      bool
	samples   atomic.Uint32 // completed client reporting intervals
	rttMS     atomic.Uint32 // last measured RTT in CtrlStats (zero means unknown)
	pending   atomic.Pointer[uhdRepairGap]
	gaps      [2]uhdRepairGap
	readings  []loopbackReading // presentation sampler only
	lastFrame time.Time         // video sender only
}

type uhdRepairGap struct {
	sample          int
	rttMS, baseline uint32
	want            proto.VideoRepair
	packets         [][]byte
	lost, idr       time.Time // sender: first omitted packet, then any requested restart

	// Only the existing control reader writes these after claiming pending.
	requested, replied time.Time
	sent               int
}

func (s *uhdSource) planRepairGap(n int, id uint16, count int, au []byte, next int) *uhdRepairGap {
	r := s.repair
	sample, rtt := int(r.samples.Load()), r.rttMS.Load()
	// Use separate post-warmup DXGI intervals so each hold maximum is
	// independent. Keep at least one fragment of the reference on the wire.
	if sample < 4 || n > 0 && sample <= r.gaps[n-1].sample ||
		rtt == 0 || time.Duration(rtt)*time.Millisecond >= lanReorderGrace ||
		count < n+2 || count > proto.MaxRepairFragments ||
		sessionHasIDR(au) || !sessionHasNonIDRSlice(au) || !sessionHasNonIDRSlice(s.gop[next]) {
		return nil
	}
	// The intact dependent triggers the hold. A periodic IDR must not
	// conceal a broken reference chain during the observation period.
	for j := range s.fps / 4 {
		if sessionHasIDR(s.gop[(next+j)%len(s.gop)]) {
			return nil
		}
	}
	last := uint16(count - 1)
	g := &r.gaps[n]
	g.sample, g.rttMS, g.baseline = sample, rtt, s.requests.Load()
	g.want = proto.VideoRepair{FrameID: id, FragCount: uint16(count), First: last, Last: last}
	if n == 1 {
		g.want.First = 0 // two nonadjacent indices, never the intervening fragments
	}
	return g
}

func (g *uhdRepairGap) withhold(index uint16, packet []byte) bool {
	if index != g.want.First && index != g.want.Last {
		return false
	}
	if len(g.packets) == 0 {
		g.lost = time.Now()
	}
	g.packets = append(g.packets, bytes.Clone(packet)) // play reuses the header and payload buffer
	return true
}

func (r *uhdRepair) respond(c io.Reader, send func([]byte) error) error {
	b, err := proto.ReadN(c, proto.VideoRepairSize)
	if err != nil {
		return err
	}
	req, err := proto.ParseVideoRepair(b)
	if err != nil {
		return err
	}
	g := r.pending.Swap(nil) // one request per gap, including a simulated cache miss
	if g == nil {
		return fmt.Errorf("unsolicited or repeated UHD repair %+v", req)
	}
	if req != g.want {
		return fmt.Errorf("UHD repair %+v, want %+v", req, g.want)
	}
	g.requested = time.Now()
	if r.miss {
		return nil
	}
	for _, packet := range g.packets {
		if err := send(packet); err != nil {
			return err
		}
		g.sent++
	}
	g.replied = time.Now()
	return nil
}

func (r *uhdRepair) check(t *testing.T, requests uint32) {
	t.Helper()
	for i := range r.gaps {
		g := &r.gaps[i]
		if g.lost.IsZero() || g.sample >= len(r.readings) {
			t.Errorf("UHD repair %d: no complete loss interval (samples=%d, last reported RTT=%d ms)", i+1, len(r.readings), r.rttMS.Load())
			continue
		}
		until, total := r.lastFrame, requests
		if i+1 < len(r.gaps) && !r.gaps[i+1].lost.IsZero() {
			until, total = r.gaps[i+1].lost, r.gaps[i+1].baseline
		}
		idrs := total - g.baseline
		cur := r.readings[g.sample]
		hold := time.Duration(cur.HoldMaxUS) * time.Microsecond
		if g.requested.IsZero() {
			t.Errorf("UHD repair %d: missing request %+v; new IDR requests=%d, RTT=%d ms sample=%.2fs hold=%v",
				i+1, g.want, idrs, g.rttMS, float64(cur.ElapsedMS)/1000, hold)
			continue
		}
		// The client's 3 ms clock starts when the complete successor is
		// held, NOT when we omit a packet one 144 Hz frame earlier.
		t.Logf("UHD repair %d: %+v RTT=%d ms loss→request=%v sent=%d new IDRs=%d sample=%.2fs reorder max=%v",
			i+1, g.want, g.rttMS, g.requested.Sub(g.lost), g.sent, idrs, float64(cur.ElapsedMS)/1000, hold)
		observed := g.replied
		if r.miss {
			observed = g.idr
			if g.sent != 0 || idrs != 1 || !g.idr.After(g.requested) || g.idr.Sub(g.requested) > uhdRepairWatch {
				t.Errorf("UHD repair %d: expected exactly one prompt IDR fallback after refusal", i+1)
			} else {
				t.Logf("cache miss: request→IDR request=%v", g.idr.Sub(g.requested))
			}
		} else {
			t.Logf("cache hit: request→last UDP write=%v", g.replied.Sub(g.requested))
			if g.sent != i+1 || idrs != 0 || hold <= 0 || hold >= lanReorderGrace {
				t.Errorf("UHD repair %d: expected %d originals, measured hold below %v and no new IDR", i+1, i+1, lanReorderGrace)
			}
		}
		if until.Sub(observed) < uhdRepairWatch || cur.Decoded <= r.readings[g.sample-1].Decoded {
			t.Errorf("UHD repair %d: insufficient observation or no decoder progress", i+1)
		}
	}
}

// Check only the fixture's datagrams and framing in memory. The window
// and IDR assertions above require measurements from the real viewer.
func TestUHDRepairFixturePackets(t *testing.T) {
	p := []byte{0, 0, 1, 0x41, 3}
	for _, miss := range []bool{false, true} {
		r := &uhdRepair{miss: miss}
		s := &uhdSource{fps: 144, gop: [][]byte{p}, repair: r}
		r.rttMS.Store(1)
		for i := range r.gaps {
			r.samples.Store(uint32(4 + i))
			id := uint16(i)
			g := s.planRepairGap(i, id, len(p), p, 0)
			if g == nil {
				t.Fatal("no eligible P picture")
			}
			var recv desktopcore.Receiver
			q := make(chan desktopcore.AccessUnit, 2)
			for j := range p {
				packet := liveTestFragment(id, uint16(j), uint16(len(p)), p[j:j+1])
				if !g.withhold(uint16(j), packet) {
					recv.Push(packet, q)
				}
				clear(packet) // the sender immediately reuses this storage
			}
			r.pending.Store(g)
			recv.Push(liveTestFragment(id+1, 0, 1, p), q)
			req, ok := recv.MissingReference()
			if !ok || req.Last != 4 || (i == 0 && req.First != 4) || (i == 1 && req.First != 0) {
				t.Fatalf("gap %d: receiver missing %+v, ok=%t", i+1, req, ok)
			}
			writes := 0
			send := func(packet []byte) error {
				writes++
				recv.Push(packet, q)
				return nil
			}
			wire := bytes.NewReader(append(req.Marshal(), 42))
			if err := r.respond(wire, send); err != nil || wire.Len() != 1 {
				t.Fatalf("control framing: err=%v trailing=%d", err, wire.Len())
			}
			if err := r.respond(bytes.NewReader(req.Marshal()), send); err == nil {
				t.Fatal("accepted repeated repair")
			}
			if miss {
				if writes != 0 || len(q) != 0 {
					t.Fatal("refusal replayed data")
				}
			} else if writes != i+1 || len(q) != 2 || !bytes.Equal((<-q).Data, p) || !bytes.Equal((<-q).Data, p) {
				t.Fatalf("gap %d: originals did not restore the reference and dependent, writes=%d", i+1, writes)
			}
		}
	}
}

// A refused request and the following IDR share the same control reader.
// Exercise the handoff under -race using only an in-memory pipe.
func TestUHDRepairFixtureControlHandoff(t *testing.T) {
	r := &uhdRepair{miss: true}
	s := &uhdSource{repair: r, restart: make(chan time.Time, 1)}
	hooks := &mygoFixtureSwitch{repair: r, onKeyframe: s.keyframe}
	host, client := net.Pipe()
	done := make(chan error, 1)
	go func() {
		err := serveMyGoFixtureControl(host, nil, hooks, false, nil, nil)
		_ = host.Close()
		done <- err
	}()
	write := func(kind uint32, data []byte) {
		if err := proto.WriteMsg(client, kind, data); err != nil {
			t.Errorf("write control %d: %v", kind, err)
		}
	}
	write(proto.CtrlStats, proto.StatsReport{RTTMs: 1}.Marshal())
	g := &r.gaps[0]
	g.want = proto.VideoRepair{FrameID: 9, FragCount: 2, First: 1, Last: 1}
	r.pending.Store(g)
	write(proto.CtrlVideoRepair, g.want.Marshal())
	write(proto.CtrlKeyframe, nil)
	_ = client.Close()
	if err := <-done; err != io.EOF {
		t.Fatal("control reader:", err)
	}
	if r.rttMS.Load() != 1 || g.requested.IsZero() || r.pending.Load() != nil || s.requests.Load() != 1 || len(s.restart) != 1 {
		t.Fatal("lost control message or unclaimed repair")
	}
}

func TestUHDRepairFixtureRejectsMismatches(t *testing.T) {
	want := proto.VideoRepair{FrameID: 7, FragCount: 5, First: 1, Last: 4}
	for _, req := range []proto.VideoRepair{
		{FrameID: 8, FragCount: 5, First: 1, Last: 4},
		{FrameID: 7, FragCount: 6, First: 1, Last: 4},
		{FrameID: 7, FragCount: 5, First: 0, Last: 4},
		{FrameID: 7, FragCount: 5, First: 1, Last: 3},
	} {
		var r uhdRepair
		r.pending.Store(&uhdRepairGap{want: want, packets: [][]byte{{1}, {4}}})
		if err := r.respond(bytes.NewReader(req.Marshal()), func([]byte) error {
			t.Fatal("replayed a mismatched request")
			return nil
		}); err == nil {
			t.Fatalf("accepted %+v, want %+v", req, want)
		}
	}
}
