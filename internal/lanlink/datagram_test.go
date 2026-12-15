package lanlink

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"opengv/internal/codec"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// The caller owns the connected receiver, just as Link does after Dial.
func datagramSocket(t testing.TB) (*net.UDPConn, func([]byte)) {
	t.Helper()
	host, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	addr := host.LocalAddr().(*net.UDPAddr)
	conn, err := dialMedia(&net.TCPAddr{IP: addr.IP}, uint32(addr.Port))
	if err != nil {
		t.Fatal(err)
	}
	dst := conn.LocalAddr().(*net.UDPAddr)
	return conn, func(p []byte) {
		if n, err := host.WriteToUDP(p, dst); err != nil || n != len(p) {
			t.Fatalf("send %d bytes: wrote %d, err = %v", len(p), n, err)
		}
	}
}

func videoDatagram() []byte {
	h := proto.VideoFragHdr{FrameID: 7, FragCount: 1, PayloadLen: proto.VideoMTU}
	return append(h.Marshal(), bytes.Repeat([]byte{0xa5}, proto.VideoMTU)...)
}

func TestReadDatagramOwnership(t *testing.T) {
	l := newTestLink(t, nil)
	var send func([]byte)
	l.video, send = datagramSocket(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	send(nil) // Empty datagrams must be skipped.
	want := [][]byte{
		bytes.Repeat([]byte{1}, 64),
		videoDatagram(),
		bytes.Repeat([]byte{2}, 8<<10), // Raw UDP is not limited to the video MTU.
		bytes.Repeat([]byte{3}, 64),
	}
	got := make([][]byte, len(want))
	for i, p := range want {
		send(p)
		var err error
		got[i], err = l.ReadVideoFragment(ctx)
		if err != nil || !bytes.Equal(got[i], p) {
			t.Fatalf("read %d: got %d bytes, err = %v; want %d bytes", i, len(got[i]), err, len(p))
		}
	}
	select {
	case <-l.first:
	default:
		t.Fatal("first media packet did not stop punching")
	}
	l.Close()
	for i, p := range want {
		if !bytes.Equal(got[i], p) {
			t.Fatalf("packet %d changed after subsequent reads, close or caller mutation", i)
		}
		got[i][0] ^= 0xff
	}
	if _, err := l.ReadVideoFragment(ctx); !errors.Is(err, nat.ErrDesktopClosed) {
		t.Fatalf("read after close = %v; want ErrDesktopClosed", err)
	}
}

func TestReadDatagramConcurrent(t *testing.T) {
	l := newTestLink(t, nil)
	var sendAudio, sendVideo func([]byte)
	l.audio, sendAudio = datagramSocket(t)
	l.video, sendVideo = datagramSocket(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	audio := bytes.Repeat([]byte{0x55}, 6+codec.PacketSize)
	video := videoDatagram()

	const readers, packets = 2, 8
	check := func(read func(context.Context) ([]byte, error), want []byte) {
		for range packets {
			p, err := read(ctx)
			if err != nil || !bytes.Equal(p, want) {
				t.Errorf("read %d bytes, err = %v; want %d bytes", len(p), err, len(want))
				return
			}
			p[0] ^= 0xff // The caller may write while other reads are in flight.
		}
	}
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() { check(l.ReadAudioPacket, audio) })
		wg.Go(func() { check(l.ReadVideoFragment, video) })
	}
	for range readers * packets {
		sendAudio(audio)
		sendVideo(video)
	}
	wg.Wait()
}

func TestReadDatagramCloseDuringRead(t *testing.T) {
	l := newTestLink(t, nil)
	var send func([]byte)
	l.audio, send = datagramSocket(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	send(nil)
	timer := time.AfterFunc(20*time.Millisecond, l.Close)
	defer timer.Stop()
	_, err := l.ReadAudioPacket(ctx)
	// Close shuts the socket before signaling Done, so either error can win.
	if !errors.Is(err, net.ErrClosed) && !errors.Is(err, nat.ErrDesktopClosed) {
		t.Fatalf("read interrupted by Close = %v", err)
	}
	select {
	case <-l.first:
		t.Fatal("empty datagram stopped punching")
	default:
	}
}

// Include one loopback send per read; prepare payloads and sockets outside b.Loop.
func BenchmarkReadDatagram(b *testing.B) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"Small", make([]byte, 64)},
		{"Audio", make([]byte, 6+codec.PacketSize)},
		{"Video", videoDatagram()},
	} {
		b.Run(tc.name, func(b *testing.B) {
			conn, send := datagramSocket(b)
			defer conn.Close()
			l := &Link{first: make(chan struct{}), done: make(chan struct{})}
			ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
			defer cancel()
			b.SetBytes(int64(len(tc.data)))
			b.ReportAllocs()
			for b.Loop() {
				send(tc.data)
				p, err := l.readDatagram(ctx, conn)
				if err != nil || len(p) != len(tc.data) {
					b.Fatalf("read %d bytes, err = %v; want %d bytes", len(p), err, len(tc.data))
				}
			}
		})
	}
}
