package host

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

type repairReader struct {
	net.Conn
	reader *bytes.Reader
}

func (c *repairReader) Read(p []byte) (int, error) { return c.reader.Read(p) }

func TestVideoRepairBoundToOriginalSend(t *testing.T) {
	for _, tc := range []string{"queued on exit", "same ID after reset", "reset between packets", "revoked between packets"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := lanTailSession()
				s.enableRepair(ident.PeerInfo{MediaBindingV1: true, VideoRepairV1: true}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				done := make(chan struct{})
				s.inputLocalDone = done
				req := proto.VideoRepair{FrameID: 7, FragCount: 2, Last: 1}
				nal := make([]byte, proto.VideoMTU+1)
				s.repair.cache.remember(7, nal, time.Now())
				s.c = &repairReader{reader: bytes.NewReader(req.Marshal())}
				if !s.readRepair() {
					t.Fatal("request not accepted")
				}
				want := 1
				switch tc {
				case "queued on exit":
					s.stopRepairs()
					want = 0
				case "same ID after reset":
					s.encoderBoundary()
					nal[0]++
					s.repair.cache.remember(7, nal, time.Now())
					want = 0
				}
				if tc != "queued on exit" {
					close(s.repair.requests)
				}
				n := 0
				s.sendRepairs(func(b []byte, dst *net.UDPAddr) (int, error) {
					n++
					if n == 1 && tc == "revoked between packets" {
						close(done)
					} else {
						s.resetRepair()
					}
					return len(b), nil
				})
				if n != want {
					t.Fatalf("writes = %d, want %d", n, want)
				}
			})
		})
	}
}

func TestVideoRepairScope(t *testing.T) {
	for _, tc := range []string{"lan", "ipv6", "legacy", "unbound", "watch", "web", "desktop", "public", "missing", "unlimited", "not LAN"} {
		t.Run(tc, func(t *testing.T) {
			s := lanTailSession()
			client := ident.PeerInfo{MediaBindingV1: true, VideoRepairV1: true}
			var addr net.Addr = &net.TCPAddr{IP: net.IPv4(192, 168, 50, 42)}
			switch tc {
			case "ipv6":
				addr = &net.TCPAddr{IP: net.IPv6loopback}
			case "legacy":
				client.VideoRepairV1 = false
			case "unbound":
				client.MediaBindingV1 = false
			case "watch":
				s.watchOnly = true
			case "web":
				s.h.webInvite = true
			case "desktop":
				s.desktop = &desktopMediaLink{}
			case "public":
				addr = &net.TCPAddr{IP: net.IPv4(203, 0, 113, 33)}
			case "missing":
				addr = nil
			case "unlimited":
				s.limitedAssist = false
			case "not LAN":
				s.h.localAssistance = false
			}
			s.enableRepair(client, addr)
			want := tc == "lan" || tc == "ipv6"
			payload, _, _ := s.marshalEncoderReport("fixture", ident.PeerInfo{VideoRepairV1: true})
			var info ident.PeerInfo
			if err := json.Unmarshal(payload[4:], &info); err != nil {
				t.Fatal(err)
			}
			if want != (s.repair != nil) || want != info.VideoRepairV1 {
				t.Fatalf("admission: %v; report: %v", s.repair != nil, info.VideoRepairV1)
			}
			if !want && s.readRepair() {
				t.Fatal("read before admission")
			}
		})
	}
}

func TestVideoRepairSealedDestination(t *testing.T) {
	for _, tc := range []string{"one", "two", "duplicate", "mismatch", "bad", "short", "partial", "expired", "reset", "revoked", "shutdown", "write error", "legacy"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := lanTailSession()
				s.enableRepair(ident.PeerInfo{MediaBindingV1: true, VideoRepairV1: true}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				s.frameID = 65535
				nal := make([]byte, proto.VideoMTU*3+51)
				for i := range nal {
					nal[i] = byte(i)
				}
				var packets [][]byte
				if ok := s.sendUDPFragments(nal, func(b []byte, addr *net.UDPAddr) (int, error) {
					packets = append(packets, bytes.Clone(b))
					if tc == "partial" && len(packets) == 4 {
						return 0, io.ErrShortWrite
					}
					return len(b), nil
				}); ok != (tc != "partial") {
					t.Fatal("write error ignored")
				}
				clear(nal)
				req := proto.VideoRepair{FrameID: 65535, FragCount: 4, First: 0, Last: 3}
				want := 0
				switch tc {
				case "one":
					req.First = 3
					want = 1
				case "two", "duplicate":
					want = 2
				case "mismatch":
					req.FragCount = 5
				case "bad":
					req.Last = 4
				case "expired":
					time.Sleep(41 * time.Millisecond)
				case "reset":
					s.resetRepair()
				case "revoked":
					ch := make(chan struct{})
					close(ch)
					s.inputLocalDone = ch
				case "shutdown":
					s.stop.Store(true)
				case "write error":
					want = 1
				case "legacy":
					s.repair = nil
				}
				var stream bytes.Buffer
				b := req.Marshal()
				if tc == "short" {
					b = b[:7]
				}
				if err := proto.WriteMsg(&stream, proto.CtrlVideoRepair, b); err != nil {
					t.Fatal(err)
				}
				if tc == "duplicate" {
					_ = proto.WriteMsg(&stream, proto.CtrlVideoRepair, b)
				}
				if tc != "short" {
					_ = proto.WriteMsg(&stream, proto.CtrlKeyframe, nil)
				}
				s.c = &repairReader{reader: bytes.NewReader(stream.Bytes())}
				s.controlLoop()
				if s.requestIDR.Load() != (tc != "bad" && tc != "short" && tc != "legacy") {
					t.Fatal("unexpected framing or admission")
				}
				if s.repair == nil {
					return
				}
				close(s.repair.requests)
				n := 0
				s.sendRepairs(func(b []byte, dst *net.UDPAddr) (int, error) {
					index := req.First
					if n > 0 {
						index = req.Last
					}
					if dst != s.vidAddr || !bytes.Equal(b, packets[index]) {
						t.Fatal("repair did not reuse registered destination and exact original bytes")
					}
					n++
					if tc == "write error" {
						return 0, io.ErrShortWrite
					}
					return len(b), nil
				})
				if n != want || s.frameID != 0 {
					t.Fatalf("%d repairs (want %d), next frame %d", n, want, s.frameID)
				}
			})
		})
	}
}
