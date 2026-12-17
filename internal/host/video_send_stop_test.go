package host

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/proto"
)

func TestVideoSendStopAtUDPBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after int
	}{
		{"before first write", 0},
		{"during first write", 1},
		{"during last write", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := lanTailSession()
			s.repair = &videoRepairSender{}
			conn, peer := net.Pipe()
			defer peer.Close()
			active := &AssistanceSession{conn: conn, done: make(chan struct{})}
			defer active.Disconnect()
			s.inputLocalDone = active.done

			// Neither input cleanup nor a control write may gate video shutdown.
			s.inputMu.Lock()
			defer s.inputMu.Unlock()
			s.wmu.Lock()
			defer s.wmu.Unlock()
			nal := make([]byte, 2*proto.VideoMTU+1)
			if !s.sendUDPFragments(nal, acceptTailPacket) || s.videoTailV1 != 1 {
				t.Fatal("live frame was not confirmed")
			}
			head := s.repair.cache.head.Load()
			if tc.after == 0 {
				active.Disconnect()
			}
			writes := 0
			write := func(b []byte, _ *net.UDPAddr) (int, error) {
				writes++
				if writes == tc.after {
					active.Disconnect()
				}
				return len(b), nil // an in-flight write may still succeed
			}
			if ok := s.sendUDPFragments(nal, write); ok || writes != tc.after {
				t.Fatalf("ok=%t writes=%d, want false and %d writes", ok, writes, tc.after)
			}
			next := s.frameID
			if s.sendUDPFragments(nal, write) || writes != tc.after || s.frameID != next {
				t.Fatal("started another frame after disconnect")
			}
			if s.videoTailV1 != 1 || s.repair.cache.head.Load() != head {
				t.Fatal("revoked frame advanced the tail or repair cache")
			}
		})
	}
}

func TestVideoSendStopWithoutRepair(t *testing.T) {
	for _, reason := range []string{"watch revoked", "web revoked", "session stopped", "host closing"} {
		t.Run(reason, func(t *testing.T) {
			s := lanTailSession()
			s.watchOnly = reason == "watch revoked"
			s.h.webInvite = reason == "web revoked"
			done := make(chan struct{})
			s.inputLocalDone = done
			writes := 0
			ok := s.sendUDPFragments(make([]byte, proto.VideoMTU+1), func(b []byte, _ *net.UDPAddr) (int, error) {
				writes++
				if writes == 1 {
					switch reason {
					case "session stopped":
						s.stop.Store(true)
					case "host closing":
						s.h.closing.Store(true)
					default:
						close(done)
					}
				}
				return len(b), nil
			})
			if ok || writes != 1 {
				t.Fatalf("ok=%t writes=%d, want false and one write", ok, writes)
			}
		})
	}
}

func TestVideoSendStopDuringPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := lanTailSession()
		done := make(chan struct{})
		s.inputLocalDone = done
		// The first 16 fragments are followed by a 1 ms pacing sleep.
		time.AfterFunc(time.Microsecond, func() { close(done) })
		writes := 0
		ok := s.sendUDPFragments(make([]byte, 33*proto.VideoMTU), func(b []byte, _ *net.UDPAddr) (int, error) {
			writes++
			return len(b), nil
		})
		if ok || writes != 16 || s.videoTailV1 != 0 {
			t.Fatalf("ok=%t writes=%d tail=%d, sent beyond the first burst", ok, writes, s.videoTailV1)
		}
	})
}

type closingVideoLink struct {
	*stubLink
	writes int
}

func (l *closingVideoLink) WriteVideoFrame(context.Context, uint16, []byte) error {
	l.writes++
	l.Close()
	return nil
}

func TestVideoSendStopDesktop(t *testing.T) {
	for _, reason := range []string{"local", "peer", "peer during write"} {
		t.Run(reason, func(t *testing.T) {
			link := &closingVideoLink{stubLink: newStubLink()}
			done := make(chan struct{})
			s := &session{
				desktop:        &desktopMediaLink{ctx: t.Context(), peer: link},
				inputLocalDone: done,
				inputPeerDone:  link.Done(),
			}
			want := 0
			switch reason {
			case "local":
				close(done)
			case "peer":
				link.Close()
			case "peer during write":
				want = 1
			}
			if ok := s.sendFragments([]byte{1}); ok || link.writes != want || int(s.frameID) != want {
				t.Fatalf("ok=%t writes=%d next=%d, want false and %d writes", ok, link.writes, s.frameID, want)
			}
		})
	}
}
