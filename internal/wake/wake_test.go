package wake

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func testNIC(cidr string) nic {
	return nic{flags: net.FlagUp | net.FlagBroadcast, mac: net.HardwareAddr{2, 1, 2, 3, 4, 5}, prefixes: []netip.Prefix{netip.MustParsePrefix(cidr)}}
}

func TestWakeSingleDirectedPacket(t *testing.T) {
	var calls int
	inventory := func() ([]nic, error) { return []nic{testNIC("192.168.3.2/23")}, nil }
	transmit := func(src netip.Addr, dst netip.AddrPort, packet []byte) error {
		calls++
		if src.String() != "192.168.3.2" || dst.String() != "192.168.3.255:9" {
			t.Fatalf("wrong interface/destination: %s -> %s", src, dst)
		}
		want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat([]byte{2, 0xaa, 0xbb, 0xcc, 0xdd, 0xee}, 16)...)
		if !bytes.Equal(packet, want) {
			t.Fatalf("bad magic packet: %x", packet)
		}
		return nil
	}
	if err := send("192.168.2.42", "02-AA-BB-CC-DD-EE", inventory, transmit); err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestWakeRejectsInvalidTargetsBeforeLookup(t *testing.T) {
	for _, tc := range []struct{ ip, mac string }{
		{"host.local", "02:aa:bb:cc:dd:ee"}, {"203.0.113.4", "02:aa:bb:cc:dd:ee"}, {"127.0.0.1", "02:aa:bb:cc:dd:ee"},
		{"192.168.1.3:9", "02:aa:bb:cc:dd:ee"}, {"::ffff:192.168.1.3", "02:aa:bb:cc:dd:ee"},
		{"192.168.1.3", "ff:ff:ff:ff:ff:ff"}, {"192.168.1.3", "01:aa:bb:cc:dd:ee"}, {"192.168.1.3", "00:00:00:00:00:00"}, {"192.168.1.3", "02:11:22:33:44:55:66:77"},
	} {
		err := send(tc.ip, tc.mac, func() ([]nic, error) { t.Fatal("looked up interfaces"); return nil, nil }, nil)
		if err == nil {
			t.Errorf("invalid identifiers accepted: %+v", tc)
		}
	}
}

func TestWakeRejectsUnsafeRoutesWithoutSending(t *testing.T) {
	good := testNIC("192.168.1.1/24")
	down, ptp, loop := good, good, good
	down.flags = net.FlagBroadcast
	ptp.flags |= net.FlagPointToPoint
	loop.flags |= net.FlagLoopback
	for _, tc := range []struct {
		name, ip, mac string
		nics          []nic
	}{
		{"different LAN", "192.168.2.4", "", []nic{good}}, {"network", "192.168.1.0", "", []nic{good}},
		{"broadcast", "192.168.1.255", "", []nic{good}}, {"own IP", "192.168.1.1", "", []nic{good}},
		{"own MAC", "192.168.1.99", good.mac.String(), []nic{good}}, {"overlapping", "192.168.1.3", "", []nic{good, testNIC("192.168.1.10/28")}},
		{"down", "192.168.1.3", "", []nic{down}}, {"loopback", "192.168.1.3", "", []nic{loop}}, {"no broadcast", "192.168.1.3", "", []nic{ptp}},
		{"point link", "192.168.1.3", "", []nic{testNIC("192.168.1.2/31")}}, {"supernet", "192.168.1.3", "", []nic{testNIC("192.168.1.1/8")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mac := tc.mac
			if mac == "" {
				mac = "02:aa:bb:cc:dd:ee"
			}
			err := send(tc.ip, mac, func() ([]nic, error) { return tc.nics, nil }, func(netip.Addr, netip.AddrPort, []byte) error { t.Fatal("invalid route sent packet"); return nil })
			if err == nil {
				t.Error("invalid route accepted")
			}
		})
	}
}

func TestWakePropagatesNetworkErrors(t *testing.T) {
	bad := errors.New("simulated failure")
	ip, mac := "192.168.1.3", "02:aa:bb:cc:dd:ee"
	if err := send(ip, mac, func() ([]nic, error) { return nil, bad }, nil); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if err := send(ip, mac, func() ([]nic, error) { return []nic{testNIC("192.168.1.1/24")}, nil }, func(netip.Addr, netip.AddrPort, []byte) error { return bad }); !errors.Is(err, bad) {
		t.Fatal(err)
	}
}
