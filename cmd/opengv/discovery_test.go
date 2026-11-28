package main

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestParseLANAnnouncement(t *testing.T) {
	source := netip.MustParseAddr("::ffff:192.0.2.9")
	device, ok := parseLANAnnouncement([]byte("OGV1|电脑|47000|3840x2160|2|1.0.0"), source)
	if want := (lanDevice{addr: netip.MustParseAddrPort("192.0.2.9:47000"), name: "电脑", res: "3840x2160"}); !ok || device != want {
		t.Fatalf("parsed %+v, %v, want %+v", device, ok, want)
	}
	row := discoveredRow(device)
	if row.Preview != nil || row.Addr != device.addr.String() || row.Name != device.name || row.Res != device.res {
		t.Fatal("a discovered device must show its advertised metadata without a sample preview")
	}
	if d, ok := parseLANAnnouncement([]byte("OGV1|未就绪|47000|0x0"), source); !ok || d.res != "" {
		t.Fatalf("legacy or unknown resolution: %+v, %v", d, ok)
	}
	for _, raw := range []string{
		"other|host|47000|1920x1080", "OGV1|host|47000", "OGV1| |47000|0x0",
		"OGV1|a\nb|47000|0x0", "OGV1|\xff|47000|0x0", "OGV1|host|65536|0x0",
		"OGV1|host|0|0x0", "OGV1|host|192.0.2.23:47000|0x0", strings.Repeat("a", 513),
	} {
		if _, ok := parseLANAnnouncement([]byte(raw), source); ok {
			t.Errorf("accepted invalid announcement %q", raw)
		}
	}
}

func TestLANDevicesSortRefreshAndExpire(t *testing.T) {
	now := time.Now()
	registry := make(lanDevices)
	a := lanDevice{addr: netip.MustParseAddrPort("192.0.2.2:47000"), name: "same"}
	b := lanDevice{addr: netip.MustParseAddrPort("192.0.2.10:47000"), name: "same"}
	registry.record(b, now)
	registry.record(a, now)
	if rows := registry.snapshot(now); len(rows) != 2 || rows[0] != a || rows[1] != b {
		t.Fatalf("expected address sort, without merging same names: %+v", rows)
	}
	a.res = "1080x1920"
	registry.record(a, now.Add(time.Second))
	if rows := registry.snapshot(now.Add(lanExpiry)); len(rows) != 1 || rows[0] != a {
		t.Fatalf("refresh and expiry: %+v", rows)
	}
	if rows := registry.snapshot(now.Add(lanExpiry + time.Second)); len(rows) != 0 {
		t.Fatalf("stale records: %+v", rows)
	}
}

func TestWatchLANSkipsSelfAnnouncements(t *testing.T) {
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	listener, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sender, err := net.DialUDP("udp4", nil, listener.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	self := map[netip.Addr]bool{netip.MustParseAddr("127.0.0.1"): true}
	done := make(chan error, 1)
	published := make(chan []lanDevice, 1)
	go func() { done <- watchLAN(ctx, listener, self, func(devices []lanDevice) { published <- devices }) }()
	if _, err := sender.Write([]byte("OGV1|Self|47000|1920x1080|1|1.0.0")); err != nil {
		t.Fatal(err)
	}
	select {
	case rows := <-published:
		t.Fatalf("self announcement was published: %+v", rows)
	case err := <-done:
		t.Fatalf("watcher exited: %v", err)
	case <-time.After(3 * time.Second):
	}
}

func TestWatchLANWithLoopbackDatagrams(t *testing.T) {
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	listener, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sender, err := net.DialUDP("udp4", nil, listener.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan []lanDevice, 1)
	done := make(chan error, 1)
	go func() { done <- watchLAN(ctx, listener, nil, func(devices []lanDevice) { got <- devices }) }()
	for _, raw := range []string{strings.Repeat("x", 1000), "impostor|ignored|47001|0x0", "OGV1|Loopback|47000|1920x1080|1|1.0.0"} {
		if _, err := sender.Write([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case rows := <-got:
		if want := (lanDevice{addr: netip.MustParseAddrPort("127.0.0.1:47000"), name: "Loopback", res: "1920x1080"}); len(rows) != 1 || rows[0] != want {
			t.Fatalf("snapshot: %+v, want %+v", rows, want)
		}
	case err := <-done:
		t.Fatalf("watcher exited: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("no device snapshot from live UDP socket")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not close on cancellation")
	}
}
