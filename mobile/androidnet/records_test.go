//go:build androidnet_test

package anet

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

func TestInterfacesUseOSIndicesAndFlags(t *testing.T) {
	rows := []row{{name: "wlan0", index: 7, flags: net.FlagUp | net.FlagBroadcast}, {name: "lo", index: 1, flags: net.FlagUp | net.FlagLoopback}, {name: "wlan0", index: 7, flags: net.FlagRunning | net.FlagMulticast}}
	got, err := interfaces(rows)
	if err != nil || len(got) != 2 || got[0].Name != "lo" || got[0].Index != 1 || got[1].Index != 7 || got[1].Flags != net.FlagUp|net.FlagBroadcast|net.FlagRunning|net.FlagMulticast {
		t.Fatalf("interfaces = %+v, %v", got, err)
	}
	for _, bad := range [][]row{{{name: "wlan0", index: 1}, {name: "lo", index: 1}}, {{name: "wlan0", index: 1}, {name: "wlan0", index: 2}}} {
		if _, err = interfaces(bad); !errors.Is(err, syscall.ENODEV) {
			t.Fatalf("ambiguous records: %v", err)
		}
	}
	if _, err = interfaces([]row{{name: "wlan0"}}); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("missing index: %v", err)
	}
}

func TestAddressFamiliesPreserveHostAndScope(t *testing.T) {
	iface := &net.Interface{Name: "wlan0", Index: 7}
	rows := []row{
		{name: "lo", index: 1, ip: net.IP{127, 0, 0, 1}, mask: net.CIDRMask(8, 32)},
		{name: "wlan0", index: 7}, // link-layer-only record
		{name: "wlan0", index: 7, ip: net.IP{192, 0, 2, 19}, mask: net.CIDRMask(27, 32)},
		{name: "wlan0", index: 7, ip: net.ParseIP("2001:db8::a"), mask: net.CIDRMask(64, 128)},
		{name: "wlan0", index: 7, ip: net.ParseIP("fe80::ab"), mask: net.CIDRMask(64, 128), scope: 7},
		{name: "wlan0", index: 7, ip: net.ParseIP("fe80::cd"), mask: net.CIDRMask(64, 128)},
	}
	addrs, err := addresses(rows, iface)
	if err != nil || len(addrs) != 4 {
		t.Fatalf("addresses = %v, %v", addrs, err)
	}
	for i, want := range []string{"192.0.2.19/27", "2001:db8::a/64", "fe80::ab%wlan0", "fe80::cd%wlan0"} {
		if addrs[i].String() != want {
			t.Errorf("address %d = %s, want %s", i, addrs[i], want)
		}
	}
	if host, ok := addrs[0].(*net.IPNet); !ok || !host.IP.Equal(net.ParseIP("192.0.2.19")) {
		t.Error("IPv4 host bits lost")
	}
	if a, ok := addrs[2].(*net.IPAddr); !ok || a.Zone != "wlan0" {
		t.Error("IPv6 zone lost")
	}
}

func TestBadAddressDataReturnsNoPartialResults(t *testing.T) {
	iface := &net.Interface{Name: "wlan0", Index: 7}
	valid := row{name: "wlan0", index: 7, ip: net.IP{192, 0, 2, 19}, mask: net.CIDRMask(27, 32)}
	for _, bad := range []row{
		{name: "wlan0", index: 12}, // stale identity
		{name: "wlan0", index: 7, ip: valid.ip},
		{name: "wlan0", index: 7, ip: valid.ip, mask: net.CIDRMask(64, 128)},
		{name: "wlan0", index: 7, ip: valid.ip, mask: net.IPMask{255, 0, 255, 0}},
		{name: "wlan0", index: 7, ip: net.ParseIP("fe80::1"), mask: net.CIDRMask(64, 128), scope: 3},
	} {
		if got, err := addresses([]row{valid, bad}, iface); err == nil || got != nil {
			t.Fatalf("bad row accepted: %#v, %v", got, err)
		}
	}
	if _, err := addresses(nil, iface); !errors.Is(err, syscall.ENODEV) {
		t.Fatal(err)
	}
	if _, err := addresses(nil, nil); !errors.Is(err, syscall.EINVAL) {
		t.Fatal(err)
	}
	if got, err := addresses([]row{{name: "wlan0", index: 7}}, iface); err != nil || len(got) != 0 {
		t.Fatalf("addressless interface = %v, %v", got, err)
	}
}
