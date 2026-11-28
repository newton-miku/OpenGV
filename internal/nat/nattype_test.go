package nat

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func startNATTypeSTUN(t *testing.T, ip string, mappedPort int, drop bool) netip.AddrPort {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 1500)
		for {
			n, source, err := conn.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			if drop || n < 20 || binary.BigEndian.Uint16(buffer[:2]) != bindRequest || binary.BigEndian.Uint32(buffer[4:8]) != stunMagic {
				continue
			}
			response := make([]byte, 32)
			binary.BigEndian.PutUint16(response[0:2], 0x0101)
			binary.BigEndian.PutUint16(response[2:4], 12)
			binary.BigEndian.PutUint32(response[4:8], stunMagic)
			copy(response[8:20], buffer[8:20])
			binary.BigEndian.PutUint16(response[20:22], 0x0020)
			binary.BigEndian.PutUint16(response[22:24], 8)
			response[25] = 1
			binary.BigEndian.PutUint16(response[26:28], uint16(mappedPort)^uint16(stunMagic>>16))
			mappedIP := net.ParseIP("198.51.100.8").To4()
			for index := 0; index < 4; index++ {
				response[28+index] = mappedIP[index] ^ byte(stunMagic>>uint(24-8*index))
			}
			_, _ = conn.WriteToUDP(response, source)
		}
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})
	return addrPortOf(conn.LocalAddr())
}

func TestClassifyNATLoopback(t *testing.T) {
	tests := []struct {
		name      string
		ports     []int
		drop      []bool
		want      NATClass
		wantBase  int
		wantStep  int
		wantError error
	}{
		{name: "cone", ports: []int{41000, 41000, 41000}, want: NATCone, wantBase: 41000},
		{name: "linear", ports: []int{42000, 42007, 42014}, want: NATLinearSymmetric, wantBase: 42014, wantStep: 7},
		{name: "random", ports: []int{43000, 43009, 43012}, want: NATRandomSymmetric, wantBase: 43012},
		{name: "blocked", drop: []bool{true, true, true}, want: NATBlocked},
		{name: "insufficient", ports: []int{44000, 44001}, drop: []bool{false, false, true}, want: NATUnknown, wantBase: 44001, wantStep: 1, wantError: ErrNATInsufficientSamples},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			servers := make([]netip.AddrPort, 3)
			for index := range servers {
				port := 0
				if index < len(test.ports) {
					port = test.ports[index]
				}
				drop := index < len(test.drop) && test.drop[index]
				servers[index] = startNATTypeSTUN(t, "127.0.0."+string(rune('1'+index)), port, drop)
			}
			var localAddresses []string
			result, err := ClassifyNATWithResult(context.Background(), ClassifyOptions{
				Servers: servers,
				Timeout: 35 * time.Millisecond,
				Query: func(ctx context.Context, conn *net.UDPConn, server netip.AddrPort, timeout time.Duration) (netip.AddrPort, error) {
					localAddresses = append(localAddresses, conn.LocalAddr().String())
					return querySTUNBinding(ctx, conn, server, timeout)
				},
			})
			if !errors.Is(err, test.wantError) {
				t.Fatalf("error=%v, want %v", err, test.wantError)
			}
			if result.Class != test.want || result.Base != test.wantBase || result.Stride != test.wantStep || result.Samples != len(test.ports) {
				t.Fatalf("result=%+v, want class=%v base=%d stride=%d samples=%d", result, test.want, test.wantBase, test.wantStep, len(test.ports))
			}
			if len(localAddresses) != 3 {
				t.Fatalf("queries=%d, want 3", len(localAddresses))
			}
			for _, address := range localAddresses[1:] {
				if address != localAddresses[0] {
					t.Fatalf("classification changed local socket: %v", localAddresses)
				}
			}
		})
	}
}

func TestClassifyNATWrapperAndServerPlan(t *testing.T) {
	servers := []netip.AddrPort{
		netip.MustParseAddrPort("127.0.0.1:4001"),
		netip.MustParseAddrPort("127.0.0.2:4002"),
		netip.MustParseAddrPort("127.0.0.3:4003"),
	}
	class, err := ClassifyNAT(context.Background(), ClassifyOptions{Servers: servers, Query: func(_ context.Context, _ *net.UDPConn, _ netip.AddrPort, _ time.Duration) (netip.AddrPort, error) {
		return netip.MustParseAddrPort("198.51.100.1:45000"), nil
	}})
	if err != nil || class != NATCone {
		t.Fatalf("ClassifyNAT class=%v err=%v", class, err)
	}
	if _, err := ClassifyNATWithResult(context.Background(), ClassifyOptions{Servers: servers[:2]}); !errors.Is(err, ErrNATServerPlan) {
		t.Fatalf("short server plan: %v", err)
	}
	servers[2] = servers[1]
	if _, err := ClassifyNATWithResult(context.Background(), ClassifyOptions{Servers: servers}); !errors.Is(err, ErrNATServerPlan) {
		t.Fatalf("duplicate server plan: %v", err)
	}
}
