package host

import (
	"io"
	"net"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

// The control stream provides the request, never the destination. These
// packets can only go to the original registered video address. No new
// listeners, retries or acknowledgements on either channel.
type videoRepairSender struct {
	cache    videoRepairCache
	requests chan queuedRepair
}

type queuedRepair struct {
	request proto.VideoRepair
	serial  uint64 // local cache generation, not just the wrapping wire ID
}

func (s *session) enableRepair(client ident.PeerInfo, address net.Addr) {
	peer, ok := address.(*net.TCPAddr)
	if !ok || peer == nil || !client.MediaBindingV1 || !client.VideoRepairV1 || !s.allowVideoTail() {
		return
	}
	if ip := peer.IP; ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		s.repair = &videoRepairSender{requests: make(chan queuedRepair, 1)}
	}
}

func (s *session) resetRepair() {
	if s.repair != nil {
		s.repair.cache.reset()
	}
}

// Only the control reader posts repairs. Invalidate both queued requests
// and packets between writes before letting the worker drain and exit.
func (s *session) stopRepairs() {
	if s.repair != nil {
		s.resetRepair()
		close(s.repair.requests)
	}
}

func (s *session) readRepair() bool {
	if s.repair == nil || !s.allowVideoTail() {
		return false
	}
	var b [proto.VideoRepairSize]byte
	if _, err := io.ReadFull(s.c, b[:]); err != nil {
		return false
	}
	req, err := proto.ParseVideoRepair(b[:])
	if err != nil {
		return false
	}
	job := queuedRepair{req, s.repair.cache.candidate(req.FrameID)}
	select {
	case s.repair.requests <- job:
	default: // optional repair must not stall input or pile up work
	}
	return true
}

func (s *session) sendRepairs(write func([]byte, *net.UDPAddr) (int, error)) {
	if s.vidAddr == nil || !s.allowVideoTail() || s.repair == nil {
		return
	}
	for job := range s.repair.requests {
		first, last := s.repair.cache.takeSerial(job.request, job.serial, time.Now())
		for _, b := range [2][]byte{first, last} {
			if b == nil {
				break
			}
			if s.stop.Load() || s.h.closing.Load() {
				return
			}
			select {
			case <-s.inputLocalDone: // assistance was revoked
				return
			default:
			}
			if s.repair.cache.candidate(job.request.FrameID) != job.serial {
				break // evicted, switched display, replaced by IDR or closed
			}
			if n, err := write(b, s.vidAddr); err != nil || n != len(b) {
				break // original IDR fallback is still active
			}
		}
	}
}
