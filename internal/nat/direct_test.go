package nat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func testDirectOptions(role directRole) directOptions {
	var key ProbeKey
	for index := range key {
		key[index] = byte(index + 1)
	}
	return directOptions{key: key, epoch: [16]byte{76, 1}, role: role, keepalive: 50 * time.Millisecond, idle: 2 * time.Second}
}

func testDirectCiphers(t *testing.T, sender, receiver directOptions) (*directChannel, *directChannel) {
	t.Helper()
	tx, _, err := directCiphers(sender)
	if err != nil {
		t.Fatal(err)
	}
	_, rx, err := directCiphers(receiver)
	if err != nil {
		t.Fatal(err)
	}
	return &directChannel{tx: tx}, &directChannel{rx: rx}
}

func testDirectSeal(t *testing.T, sender *directChannel, kind byte, payload []byte) []byte {
	t.Helper()
	frame, err := sender.seal(kind, payload)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestDirectFrameWireBudget(t *testing.T) {
	sender, receiver := testDirectCiphers(t, testDirectOptions(directController), testDirectOptions(directReceiver))
	payload := bytes.Repeat([]byte{0x51}, maxDirectPayload)
	frame := testDirectSeal(t, sender, directKindPayload, payload)
	if got := len(frame); got != 1200 {
		t.Fatalf("maximum encrypted datagram = %d bytes, want 1200", got)
	}
	if _, _, err := receiver.openFrame(append(append([]byte(nil), frame...), 0)); !errors.Is(err, errDirectFrame) {
		t.Fatalf("oversized datagram: %v", err)
	}
	if kind, got, err := receiver.openFrame(frame); err != nil || kind != directKindPayload || !bytes.Equal(got, payload) {
		t.Fatalf("maximum datagram: kind=%d size=%d err=%v", kind, len(got), err)
	}
}

func listenDirectTestUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	return socket
}

// Install reciprocal mappings explicitly. This tests transport after a path
// exists, not the odds of discovering one with a particular port predictor.
func addFixedTestMapping(nat *simNAT, conn *simConn, outside *net.UDPConn, peer netip.AddrPort) {
	port := int(addrPortOf(outside.LocalAddr()).Port())
	mapping := &simMapping{nat: nat, inside: conn, dst: peer, socket: outside, port: port, restrictPeer: true}
	nat.mu.Lock()
	nat.byKey[conn.local.String()+"|"+peer.String()] = mapping
	nat.byPort[port] = mapping
	nat.mu.Unlock()
	go mapping.forward()
}

func TestDirectChannelOverPunchedSockets(t *testing.T) {
	natA, natB := newSimNAT("A", 0), newSimNAT("B", 0)
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)
	connsA, connsB := openSimSockets(t, natA, 2), openSimSockets(t, natB, 2)
	outsideA, outsideB := listenDirectTestUDP(t), listenDirectTestUDP(t)
	addrA, addrB := addrPortOf(outsideA.LocalAddr()), addrPortOf(outsideB.LocalAddr())
	addFixedTestMapping(natA, connsA[1].inner, outsideA, addrB)
	addFixedTestMapping(natB, connsB[1].inner, outsideB, addrA)

	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	type outcome struct {
		result PunchResult
		err    error
	}
	punch := func(conns []*udpAddrConn, peer netip.AddrPort) <-chan outcome {
		result := make(chan outcome, 1)
		go func() {
			path, err := Punch(ctx, PunchOptions{
				Token:     []byte("r76-loopback-fixture"),
				RemoteIPs: []netip.Addr{peer.Addr()},
				Ports:     []int{int(peer.Port())},
				Conns:     packetConns(conns),
				Interval:  25 * time.Millisecond,
				Timeout:   3 * time.Second,
			})
			result <- outcome{path, err}
		}()
		return result
	}
	aDone, bDone := punch(connsA, addrB), punch(connsB, addrA)
	a, b := <-aDone, <-bDone
	if a.err != nil || b.err != nil {
		t.Fatalf("punch: A=%v B=%v", a.err, b.err)
	}
	open := func(o outcome, chosen *udpAddrConn, peer netip.AddrPort, role directRole) *directChannel {
		t.Helper()
		if o.result.Conn != chosen || o.result.Local != addrPortOf(chosen.LocalAddr()) || o.result.Remote != peer {
			t.Fatalf("punch chose local=%v remote=%v, want local=%v remote=%v", o.result.Local, o.result.Remote, chosen.LocalAddr(), peer)
		}
		options := testDirectOptions(role)
		channel, err := openDirectChannel(ctx, o.result, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = channel.Close() })
		if _, err := openDirectChannel(ctx, o.result, options); !errors.Is(err, errDirectOptions) {
			t.Fatalf("reused receive feed: %v", err)
		}
		return channel
	}
	channelA := open(a, connsA[1], addrB, directController)
	channelB := open(b, connsB[1], addrA, directReceiver)
	t.Logf("selected sockets A=%v B=%v, reciprocal loopback mappings A=%v B=%v", a.result.Local, b.result.Local, addrA, addrB)

	send := func(from, to *directChannel, payload []byte) {
		t.Helper()
		if err := from.Send(payload); err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, len(payload))
		n, err := to.Receive(buffer)
		if err != nil || !bytes.Equal(buffer[:n], payload) {
			t.Fatalf("receive bytes=%d err=%v", n, err)
		}
	}
	send(channelA, channelB, bytes.Repeat([]byte{0xA1}, maxDirectPayload))
	send(channelB, channelA, []byte("synthetic-reverse"))
	if err := channelA.Send(make([]byte, maxDirectPayload+1)); !errors.Is(err, errDirectPayload) {
		t.Fatalf("oversized payload: %v", err)
	}
	if err := channelA.Send([]byte("whole datagrams only")); err != nil {
		t.Fatal(err)
	}
	if n, err := channelB.Receive(make([]byte, 1)); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short receive: bytes=%d err=%v", n, err)
	}
	if err := channelA.Close(); err != nil {
		t.Fatal(err)
	}
	waitDirectTestDone(t, channelB)
	if _, err := channelB.Receive(nil); !errors.Is(err, errDirectClosed) {
		t.Fatalf("remote close: %v", err)
	}
	if n, err := connsA[1].WriteTo([]byte("still owned by caller"), net.UDPAddrFromAddrPort(addrB)); err != nil || n == 0 {
		t.Fatalf("selected socket after channel close: bytes=%d err=%v", n, err)
	}
	if natA.stats() != 1 || natB.stats() != 1 {
		t.Fatalf("transport formed new mappings: A=%d B=%d", natA.stats(), natB.stats())
	}
}

func TestDirectFramesRejectTamperReplayAndWrongEpoch(t *testing.T) {
	controller, receiver := testDirectOptions(directController), testDirectOptions(directReceiver)
	send, recv := testDirectCiphers(t, controller, receiver)
	one := testDirectSeal(t, send, directKindPayload, []byte("one"))
	two := testDirectSeal(t, send, directKindPayload, []byte("two"))
	three := testDirectSeal(t, send, directKindPayload, []byte("three"))
	tampered := append([]byte(nil), three...)
	tampered[len(tampered)-1] ^= 0xff
	wrongEpoch := receiver
	wrongEpoch.epoch[1]++
	_, stale := testDirectCiphers(t, controller, wrongEpoch)
	_, reflection := testDirectCiphers(t, controller, controller)
	for _, bad := range []struct {
		decoder *directChannel
		frame   []byte
	}{
		{recv, tampered}, {stale, three}, {reflection, three},
		{recv, testDirectSeal(t, send, 0xff, nil)},
		{recv, testDirectSeal(t, send, directKindClose, []byte{1})},
	} {
		if _, _, err := bad.decoder.openFrame(bad.frame); err == nil {
			t.Fatal("invalid datagram accepted")
		}
	}
	for _, frame := range [][]byte{three, one, two} {
		if _, _, err := recv.openFrame(frame); err != nil {
			t.Fatalf("fresh reordered datagram: %v", err)
		}
	}
	if _, _, err := recv.openFrame(one); !errors.Is(err, errDirectReplay) {
		t.Fatalf("duplicate datagram: %v", err)
	}
	send.sendSeq = 100
	if _, _, err := recv.openFrame(testDirectSeal(t, send, directKindPing, nil)); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(func() error { _, _, err := recv.openFrame(two); return err }(), errDirectReplay) {
		t.Fatal("out-of-window datagram accepted")
	}
	send.sendSeq = directMaxFrames
	if _, err := send.seal(directKindPing, nil); !errors.Is(err, errDirectKeyLimit) {
		t.Fatalf("frame key limit: %v", err)
	}
}

func waitDirectTestDone(t *testing.T, channel *directChannel) {
	t.Helper()
	select {
	case <-channel.done:
	case <-time.After(3 * time.Second):
		t.Fatal("direct channel did not stop")
	}
}

func testDirectSource(t *testing.T, ctx context.Context, options directOptions) (*directChannel, chan punchPacket, netip.AddrPort) {
	t.Helper()
	local, peer := listenDirectTestUDP(t), addrPortOf(listenDirectTestUDP(t).LocalAddr())
	feed := make(chan punchPacket, 8)
	channel, err := openDirectChannel(ctx, PunchResult{path: &punchedPath{conn: local, peer: peer, packets: feed}}, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = channel.Close() })
	return channel, feed, peer
}

func TestDirectChannelChecksPeerBeforeClose(t *testing.T) {
	options := testDirectOptions(directController)
	channel, feed, peer := testDirectSource(t, t.Context(), options)
	sender, _ := testDirectCiphers(t, testDirectOptions(directReceiver), options)
	badSource := addrPortOf(listenDirectTestUDP(t).LocalAddr())
	frame := testDirectSeal(t, sender, directKindClose, nil)
	feed <- punchPacket{from: badSource, data: frame}
	feed <- punchPacket{from: peer, data: testDirectSeal(t, sender, directKindPayload, []byte("expected peer"))}
	var buffer [32]byte
	if n, err := channel.Receive(buffer[:]); err != nil || string(buffer[:n]) != "expected peer" {
		t.Fatalf("verified tuple did not remain usable: bytes=%d err=%v", n, err)
	}
	// Reuse the frame from the expected source: the first source should not
	// have consumed its sequence number or ended the session.
	feed <- punchPacket{from: peer, data: frame}
	waitDirectTestDone(t, channel)
	if err := context.Cause(channel.ctx); !errors.Is(err, errDirectClosed) {
		t.Fatalf("verified close: %v", err)
	}
}

func TestDirectChannelStopsWithoutConsumer(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
		stop func(context.CancelFunc, chan punchPacket)
	}{
		{"idle", errDirectIdle, func(context.CancelFunc, chan punchPacket) {}},
		{"cancel", context.Canceled, func(cancel context.CancelFunc, _ chan punchPacket) { cancel() }},
		{"socket reader closed", errDirectClosed, func(_ context.CancelFunc, feed chan punchPacket) { close(feed) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			options := testDirectOptions(directController)
			if tc.want == errDirectIdle {
				options.idle = 160 * time.Millisecond
			}
			channel, feed, _ := testDirectSource(t, ctx, options)
			tc.stop(cancel, feed)
			waitDirectTestDone(t, channel)
			if err := channel.Send(nil); !errors.Is(err, tc.want) {
				t.Fatalf("send after stop: %v, want %v", err, tc.want)
			}
			if _, err := channel.Receive(nil); !errors.Is(err, tc.want) {
				t.Fatalf("receive after stop: %v, want %v", err, tc.want)
			}
		})
	}
}

func TestPunchCancelReturnsBorrowedReadSide(t *testing.T) {
	local, sink := listenDirectTestUDP(t), listenDirectTestUDP(t)
	peer := addrPortOf(sink.LocalAddr())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	outcome := make(chan error, 1)
	go func() {
		_, err := Punch(ctx, PunchOptions{
			Token: []byte("r76-cancel-fixture"), RemoteIPs: []netip.Addr{peer.Addr()},
			Ports: []int{int(peer.Port())}, Conns: []net.PacketConn{local}, Timeout: 4 * time.Second,
		})
		outcome <- err
	}()
	if err := sink.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var buffer [128]byte
	if _, _, err := sink.ReadFrom(buffer[:]); err != nil {
		t.Fatalf("no in-progress probe: %v", err)
	}
	cancel()
	select {
	case err := <-outcome:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("punch after cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled borrowed punch did not release its readers")
	}
	if _, err := sink.WriteTo([]byte("caller owns reader again"), local.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := local.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, _, err := local.ReadFrom(buffer[:]); err != nil || string(buffer[:n]) != "caller owns reader again" {
		t.Fatalf("borrowed reader after return: bytes=%d err=%v", n, err)
	}
	if _, err := local.WriteTo([]byte("caller owns writer again"), sink.LocalAddr()); err != nil {
		t.Fatalf("borrowed writer after return: %v", err)
	}
}
