package host

import (
	"bytes"
	"encoding/json"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

// Only the control stream and the registered video socket are real. No host
// listener, capture pipeline, audio worker or native input is started.
func newVideoRepairLoopback(t *testing.T) (*session, net.Conn, *net.UDPConn) {
	t.Helper()
	ip := net.IPv4(127, 0, 0, 1)
	deadline := time.Now().Add(5 * time.Second)
	track := func(c net.Conn) {
		t.Helper()
		t.Cleanup(func() { _ = c.Close() })
		if err := c.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	client, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Until(deadline))
	if err != nil {
		t.Fatal(err)
	}
	track(client)
	server, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	track(server)
	udp := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			t.Fatal(err)
		}
		track(c)
		return c
	}
	tx, rx := udp(), udp()
	binding := proto.MediaBinding{1, 2, 3}
	if _, err := rx.WriteToUDP(binding.Punch(proto.PunchVideo), tx.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	addr := readMediaRegistration(tx, server.RemoteAddr().(*net.TCPAddr), binding, proto.PunchVideo, deadline, nil)
	if addr == nil || addr.String() != rx.LocalAddr().String() {
		t.Fatalf("registered video address = %v, want %v", addr, rx.LocalAddr())
	}
	s := &session{h: &Host{localAssistance: true, vid: tx}, c: server, limitedAssist: true, vidAddr: addr}
	return s, client, rx
}

func negotiateLoopbackRepair(t *testing.T, s *session, client net.Conn, enabled bool) {
	t.Helper()
	s.enableRepair(ident.PeerInfo{MediaBindingV1: true, VideoRepairV1: enabled}, s.c.RemoteAddr())
	// Never consult the machine identity. A legacy peer must not inherit the
	// repair capability even when the supplied host identity has it set.
	report, _, _ := s.marshalEncoderReport("fixture", ident.PeerInfo{VideoRepairV1: true})
	if err := s.send(proto.CtrlPeerInfo, report); err != nil {
		t.Fatal(err)
	}
	readWatchTestType(t, client, proto.CtrlPeerInfo)
	b, err := proto.ReadBlob(client, len(report))
	if err != nil {
		t.Fatal(err)
	}
	var info ident.PeerInfo
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	if (s.repair != nil) != enabled || info.VideoRepairV1 != enabled {
		t.Fatalf("repair enabled=%t advertised=%t, want %t", s.repair != nil, info.VideoRepairV1, enabled)
	}
	if !enabled && bytes.Contains(b, []byte(`"videoRepairV1"`)) {
		t.Fatal("repair extension present in legacy report")
	}
}

func TestVideoRepairLoopback(t *testing.T) {
	t.Run("single", func(t *testing.T) { runVideoRepairLoopback(t, true, 2) })
	t.Run("nonadjacent", func(t *testing.T) { runVideoRepairLoopback(t, true, 1, 3) })
	t.Run("no-request", func(t *testing.T) { runVideoRepairLoopback(t, true) })
	t.Run("legacy", func(t *testing.T) { runVideoRepairLoopback(t, false) })
}

func runVideoRepairLoopback(t *testing.T, enabled bool, missing ...uint16) {
	s, client, rx := newVideoRepairLoopback(t)
	const frameID, count, headerSize = 0x1234, 4, 10
	s.frameID = frameID
	nal := make([]byte, (count-1)*proto.VideoMTU+37)
	for i := range nal {
		nal[i] = byte(i*13 + i/proto.VideoMTU)
	}

	// Freeze the cache clock across real loopback I/O even under -race. The
	// sockets already have wall-clock deadlines; never wait on a bubble timer.
	writes := 0
	synctest.Test(t, func(t *testing.T) {
		negotiateLoopbackRepair(t, s, client, enabled)
		write := func(p []byte, dst *net.UDPAddr) (int, error) {
			if dst == nil || dst.String() != rx.LocalAddr().String() {
				t.Errorf("unregistered video destination %v", dst)
				return 0, net.InvalidAddrError("unexpected video destination")
			}
			writes++
			return s.h.vid.WriteToUDP(p, dst)
		}
		read := func() (uint16, []byte) {
			t.Helper()
			p := make([]byte, headerSize+proto.VideoMTU+1)
			n, from, err := rx.ReadFromUDP(p)
			if err != nil {
				t.Fatal(err)
			}
			h, ok := proto.ParseVideoFrag(p[:n])
			if from.String() != s.h.vid.LocalAddr().String() || !ok || h.FrameID != frameID ||
				h.FragCount != count || h.FragIdx >= count || n != headerSize+int(h.PayloadLen) {
				t.Fatalf("unexpected video packet from %v: %+v (%d bytes)", from, h, n)
			}
			return h.FragIdx, p[:n]
		}
		if !s.sendUDPFragments(nal, write) || writes != count {
			t.Fatalf("original video send: %d writes, want %d", writes, count)
		}
		var original [count][]byte
		for range count {
			i, p := read()
			off := int(i) * proto.VideoMTU
			if original[i] != nil || !bytes.Equal(p[headerSize:], nal[off:min(off+proto.VideoMTU, len(nal))]) {
				t.Fatalf("duplicate or corrupt original fragment %d", i)
			}
			original[i] = p
		}
		clear(nal)

		if s.repair != nil {
			go s.sendRepairs(write)
		}
		go func() {
			s.controlLoop()
			s.stopRepairs()
		}()
		defer func() {
			s.h.closing.Store(true)
			_ = proto.WriteMsg(client, proto.CtrlPing, nil) // wake the reader only after delivery
		}()

		// One TCP write: a short or overlong repair read would lose a control.
		var stream bytes.Buffer
		if len(missing) > 0 {
			req := proto.VideoRepair{FrameID: frameID, FragCount: count, First: missing[0], Last: missing[len(missing)-1]}
			_ = proto.WriteMsg(&stream, proto.CtrlVideoRepair, req.Marshal())
		}
		_ = proto.WriteMsg(&stream, proto.CtrlKeyframe, nil)
		_ = proto.WriteMsg(&stream, proto.CtrlPing, nil)
		if _, err := stream.WriteTo(client); err != nil {
			t.Fatal(err)
		}
		readWatchTestType(t, client, proto.CtrlPong)
		if !s.requestIDR.Load() {
			t.Fatal("control stream lost the following keyframe request")
		}

		// Compare complete datagrams without assuming UDP delivery order.
		want := make(map[uint16][]byte)
		for _, i := range missing {
			want[i] = original[i]
		}
		for range missing {
			i, p := read()
			if !bytes.Equal(p, want[i]) {
				t.Fatalf("unexpected, duplicate or changed repair fragment %d", i)
			}
			delete(want, i)
		}
	})
	// Both workers have exited. Count writes rather than timing UDP silence.
	if writes != count+len(missing) || s.frameID != frameID+1 {
		t.Fatalf("UDP writes=%d, next frame=%d; want %d, %d", writes, s.frameID, count+len(missing), frameID+1)
	}
}
