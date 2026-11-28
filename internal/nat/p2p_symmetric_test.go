package nat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"
)

type p2pPunchOutcome struct {
	result PunchResult
	err    error
}

func observeP2PMappedPorts(t *testing.T, conn *udpAddrConn) []int {
	t.Helper()
	servers := make([]*net.UDPConn, 3)
	for index := range servers {
		server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatal(err)
		}
		servers[index] = server
		defer server.Close()
	}
	observed := make([]int, 0, len(servers))
	for _, server := range servers {
		if err := server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.WriteTo([]byte("observe mapping"), server.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, 64)
		_, source, err := server.ReadFromUDP(buffer)
		if err != nil {
			t.Fatal(err)
		}
		observed = append(observed, source.Port)
	}
	return observed
}

func startP2PPunch(ctx context.Context, plan PunchPlan, conns []*udpAddrConn) <-chan p2pPunchOutcome {
	done := make(chan p2pPunchOutcome, 1)
	go func() {
		result, err := Punch(ctx, plan.Options([]netip.Addr{netip.MustParseAddr("127.0.0.1")}, packetConns(conns)))
		done <- p2pPunchOutcome{result: result, err: err}
	}()
	return done
}

func waitP2POutcome(t *testing.T, ctx context.Context, done <-chan p2pPunchOutcome) p2pPunchOutcome {
	t.Helper()
	select {
	case outcome := <-done:
		return outcome
	case <-ctx.Done():
		t.Fatalf("punch did not return: %v", ctx.Err())
		return p2pPunchOutcome{}
	}
}

func TestP2PDirectAcrossNATClasses(t *testing.T) {
	tests := []struct {
		name               string
		newA, newB         func(string, int) *simNAT
		classA, classB     NATClass
		socketsA, socketsB int
	}{
		{name: "cone-cone", newA: newSimConeNAT, newB: newSimConeNAT, classA: NATCone, classB: NATCone, socketsA: 1, socketsB: 1},
		{name: "cone-linear", newA: newSimConeNAT, newB: newSimNAT, classA: NATCone, classB: NATLinearSymmetric, socketsA: 1, socketsB: 3},
		{name: "linear-linear", newA: newSimNAT, newB: newSimNAT, classA: NATLinearSymmetric, classB: NATLinearSymmetric, socketsA: 3, socketsB: 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			natA, natB := test.newA("A", simBase()), test.newB("B", simBase())
			t.Cleanup(natA.Close)
			t.Cleanup(natB.Close)
			connsA, connsB := openSimSockets(t, natA, test.socketsA), openSimSockets(t, natB, test.socketsB)
			observedA, observedB := observeP2PMappedPorts(t, connsA[0]), observeP2PMappedPorts(t, connsB[0])
			selfA := ClassifyResult{Class: test.classA, Base: observedA[len(observedA)-1], Stride: 1, Samples: len(observedA)}
			selfB := ClassifyResult{Class: test.classB, Base: observedB[len(observedB)-1], Stride: 1, Samples: len(observedB)}
			planA, planB := PlanPunch(selfA, test.classB, observedB), PlanPunch(selfB, test.classA, observedA)
			planA.Token, planB.Token = []byte("p2p-fixed-tuple-test"), []byte("p2p-fixed-tuple-test")
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			started := time.Now()
			aDone, bDone := startP2PPunch(ctx, planA, connsA), startP2PPunch(ctx, planB, connsB)
			a, b := waitP2POutcome(t, ctx, aDone), waitP2POutcome(t, ctx, bDone)
			if a.err != nil || b.err != nil {
				t.Fatalf("punch A=%v B=%v; observed A=%v B=%v", a.err, b.err, observedA, observedB)
			}
			t.Logf("punch=%v probes A=%d B=%d local A=%v(%v) B=%v(%v) remote A=%v B=%v mappings A=%d B=%d", time.Since(started), a.result.Probes, b.result.Probes, a.result.Local, a.result.Conn == connsA[0], b.result.Local, b.result.Conn == connsB[0], a.result.Remote, b.result.Remote, natA.stats(), natB.stats())

			var key ProbeKey
			copy(key[:], planA.Token)
			channelA, err := OpenDirectChannel(DirectOptions{Context: ctx, Result: a.result, Key: key, Epoch: [16]byte{4, 48, 2}, Controller: true, Keepalive: 20 * time.Millisecond, Idle: 700 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer channelA.Close()
			channelB, err := OpenDirectChannel(DirectOptions{Context: ctx, Result: b.result, Key: key, Epoch: [16]byte{4, 48, 2}, Keepalive: 20 * time.Millisecond, Idle: 700 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer channelB.Close()

			forward := bytes.Repeat([]byte{0xA5, 0x5A, 0x39}, 300)
			reverse := []byte("synthetic reverse media on the same verified tuple")
			if err := channelA.Send(forward); err != nil {
				t.Fatal(err)
			}
			buffer := make([]byte, maxDirectPayload)
			n, err := channelB.Receive(buffer)
			if err != nil || !bytes.Equal(buffer[:n], forward) {
				t.Fatalf("forward bytes=%d err=%v", n, err)
			}
			if err := channelB.Send(reverse); err != nil {
				t.Fatal(err)
			}
			n, err = channelA.Receive(buffer)
			if err != nil || !bytes.Equal(buffer[:n], reverse) {
				t.Fatalf("reverse bytes=%d err=%v", n, err)
			}
			statsA, statsB := channelA.Stats(), channelB.Stats()
			if statsA.FramesSent == 0 || statsA.FramesReceived == 0 || statsB.FramesSent == 0 || statsB.FramesReceived == 0 || statsA.LastReceived.IsZero() || statsB.LastReceived.IsZero() {
				t.Fatalf("channel stats A=%+v B=%+v", statsA, statsB)
			}
			rttDeadline := time.Now().Add(300 * time.Millisecond)
			for channelA.Stats().RTT == 0 && time.Now().Before(rttDeadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if channelA.Stats().RTT == 0 {
				t.Fatalf("keepalive did not measure RTT: A=%+v B=%+v", channelA.Stats(), channelB.Stats())
			}
		})
	}
}

func TestP2PPredictionMissReturnsAndClosesOwnedSockets(t *testing.T) {
	natA, natB := newSimNAT("miss-A", simBase()), newSimNAT("miss-B", simBase())
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := func(nat *simNAT, predicted int) (<-chan p2pPunchOutcome, *[]net.PacketConn) {
		owned := new([]net.PacketConn)
		done := make(chan p2pPunchOutcome, 1)
		go func() {
			plan := PunchPlan{Token: []byte("non-overlap"), Predict: []int{predicted}, Sockets: 1, Interval: 10 * time.Millisecond, Timeout: 150 * time.Millisecond}
			options := plan.Options([]netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil)
			options.Listen = func() (net.PacketConn, error) {
				conn, err := nat.Listen()
				if err == nil {
					*owned = append(*owned, conn)
				}
				return conn, err
			}
			result, err := Punch(ctx, options)
			done <- p2pPunchOutcome{result: result, err: err}
		}()
		return done, owned
	}
	aDone, ownedA := start(natA, 63001)
	bDone, ownedB := start(natB, 64001)
	started := time.Now()
	a, b := waitP2POutcome(t, ctx, aDone), waitP2POutcome(t, ctx, bDone)
	if !errors.Is(a.err, ErrPunchTimeout) || !errors.Is(b.err, ErrPunchTimeout) {
		t.Fatalf("miss errors A=%v B=%v", a.err, b.err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("deadline elapsed=%v", elapsed)
	}
	for side, owned := range map[string]*[]net.PacketConn{"A": ownedA, "B": ownedB} {
		if len(*owned) != 1 {
			t.Fatalf("%s owned sockets=%d", side, len(*owned))
		}
		for _, conn := range *owned {
			if _, err := conn.WriteTo([]byte("closed"), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:9"))); err == nil {
				t.Fatalf("%s owned socket remains writable", side)
			}
		}
	}
}

func TestP2PPunchCancellationStopsBorrowedReaders(t *testing.T) {
	natA, natB := newSimNAT("cancel-A", simBase()), newSimNAT("cancel-B", simBase())
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)
	connsA, connsB := openSimSockets(t, natA, 2), openSimSockets(t, natB, 2)
	ctx, cancel := context.WithCancel(t.Context())
	planA := PunchPlan{Token: []byte("cancel-punch"), Predict: []int{63111}, Sockets: 2, Interval: 10 * time.Millisecond, Timeout: 5 * time.Second}
	planB := PunchPlan{Token: []byte("cancel-punch"), Predict: []int{64111}, Sockets: 2, Interval: 10 * time.Millisecond, Timeout: 5 * time.Second}
	aDone, bDone := startP2PPunch(ctx, planA, connsA), startP2PPunch(ctx, planB, connsB)
	time.Sleep(35 * time.Millisecond)
	started := time.Now()
	cancel()
	a, b := waitP2POutcome(t, t.Context(), aDone), waitP2POutcome(t, t.Context(), bDone)
	if !errors.Is(a.err, context.Canceled) || !errors.Is(b.err, context.Canceled) {
		t.Fatalf("cancel errors A=%v B=%v", a.err, b.err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("reader shutdown elapsed=%v", elapsed)
	}
	for side, conns := range map[string][]*udpAddrConn{"A": connsA, "B": connsB} {
		for index, conn := range conns {
			if err := conn.Close(); err != nil {
				t.Fatalf("close %s[%d]: %v", side, index, err)
			}
			if _, err := conn.WriteTo([]byte("closed"), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:9"))); err == nil {
				t.Fatalf("%s[%d] remains writable", side, index)
			}
		}
	}
	t.Log(fmt.Sprintf("cancel returned in %v", time.Since(started)))
}
