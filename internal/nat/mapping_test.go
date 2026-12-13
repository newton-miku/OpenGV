package nat

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

// startFakeSTUN answers binding requests the way a public STUN server would:
// it echoes the source address it observed.
func startFakeSTUN(t *testing.T) (string, func()) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("监听假 STUN 服务：%v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			resp := BuildBindingResponse(append([]byte(nil), buf[:n]...), from)
			if len(resp) == 0 {
				continue
			}
			_, _ = conn.WriteToUDP(resp, from)
		}
	}()
	return conn.LocalAddr().String(), func() {
		_ = conn.Close()
		<-done
	}
}

func TestDiscoverMappingReportsObservedEndpoint(t *testing.T) {
	server, stop := startFakeSTUN(t)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mapping, err := DiscoverMapping(ctx, []string{"stun:" + server}, time.Second)
	if err != nil {
		t.Fatalf("发现映射：%v", err)
	}
	defer mapping.Close()
	if !mapping.Public.IsValid() || mapping.Public.Port() == 0 {
		t.Fatalf("映射缺少公网端点：%+v", mapping)
	}
	if mapping.Public.Port() != mapping.Local.Port() {
		t.Fatalf("公网端口 %d 应等于本端端口 %d", mapping.Public.Port(), mapping.Local.Port())
	}
	if !mapping.Public.Addr().IsLoopback() {
		t.Fatalf("假 STUN 应看到回环地址，实际 %v", mapping.Public.Addr())
	}
	endpoints := mapping.Endpoints()
	if len(endpoints) != 2 || endpoints[0] != mapping.Public {
		t.Fatalf("端点应先公网后本地：%v", endpoints)
	}
}

func TestDiscoverMappingFailsWithoutAnswer(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("占用端口：%v", err)
	}
	dead := conn.LocalAddr().String()
	_ = conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mapping, err := DiscoverMapping(ctx, []string{"stun:" + dead}, 150*time.Millisecond)
	if err == nil || mapping != nil {
		t.Fatalf("没有 STUN 应答时应失败：mapping=%v err=%v", mapping, err)
	}
	if !errors.Is(err, ErrMappingUnavailable) {
		t.Fatalf("错误应包装 ErrMappingUnavailable：%v", err)
	}
}

func TestParseSTUNServerAcceptsConfiguredForms(t *testing.T) {
	for _, raw := range []string{"stun:127.0.0.1:3478", "stun://127.0.0.1:3478", "127.0.0.1:3478"} {
		addr, err := ParseSTUNServer(raw)
		if err != nil {
			t.Fatalf("解析 %q：%v", raw, err)
		}
		if addr.Port != 3478 {
			t.Fatalf("解析 %q 得到端口 %d", raw, addr.Port)
		}
	}
	for _, raw := range []string{"", "stun:127.0.0.1", "http://127.0.0.1:3478", "stun:"} {
		if _, err := ParseSTUNServer(raw); err == nil {
			t.Fatalf("应拒绝 %q", raw)
		}
	}
}

func TestPunchEndpointTextRoundTrip(t *testing.T) {
	a := netip.MustParseAddrPort("203.0.113.7:41000")
	b := netip.MustParseAddrPort("192.168.1.9:41000")
	text := FormatPunchEndpoints([]netip.AddrPort{a, b, a, {}})
	if text != "203.0.113.7:41000,192.168.1.9:41000" {
		t.Fatalf("端点文本：%q", text)
	}
	got := ParsePunchEndpoints(text)
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("往返解析：%v", got)
	}
	if len(ParsePunchEndpoints(" , ,")) != 0 {
		t.Fatal("空文本不应解析出端点")
	}
	if len(ParsePunchEndpoints("203.0.113.7:0,not-an-addr")) != 0 {
		t.Fatal("非法端点应被丢弃")
	}
}

func TestPunchTargetsDeduplicates(t *testing.T) {
	a := netip.MustParseAddrPort("203.0.113.7:41000")
	b := netip.MustParseAddrPort("203.0.113.7:41001")
	c := netip.MustParseAddrPort("198.51.100.4:41000")
	ips, ports := PunchTargets([]netip.AddrPort{a, b, c})
	if len(ips) != 2 || len(ports) != 2 {
		t.Fatalf("去重失败：ips=%v ports=%v", ips, ports)
	}
	if ips[0] != a.Addr() || ips[1] != c.Addr() || ports[0] != 41000 || ports[1] != 41001 {
		t.Fatalf("顺序应保持首次出现：ips=%v ports=%v", ips, ports)
	}
}

func TestEpochFromTokenIsSharedAndStable(t *testing.T) {
	token := []byte("r80-punch-fixture")
	first := EpochFromToken(token)
	second := EpochFromToken(token)
	if first != second {
		t.Fatal("同一令牌必须得到同一 epoch")
	}
	if other := EpochFromToken([]byte("another-token")); other == first {
		t.Fatal("不同令牌不应得到同一 epoch")
	}
}
func silentServer(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func TestDiscoverMappingRace(t *testing.T) {
	live, stop := startFakeSTUN(t)
	defer stop()
	for _, n := range []int{1, 4} {
		var servers []string
		for range n {
			servers = append(servers, silentServer(t).LocalAddr().String())
		}
		start := time.Now()
		m, err := DiscoverMapping(t.Context(), append(servers, live), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		t.Logf("%d silent endpoints: %v", n, time.Since(start))
		if n == 1 && time.Since(start) > 500*time.Millisecond {
			t.Fatal("blocked on silent endpoint")
		}
		addr, _ := ParseSTUNServer(live)
		if _, port, err := Query(m.Conn, addr, time.Second); err != nil || port != int(m.Public.Port()) {
			t.Fatal("winner socket lost", err)
		}
	}
}
func TestDiscoverMappingLoss(t *testing.T) {
	c := silentServer(t)
	go func() {
		var b [512]byte
		n, first, err := c.ReadFromUDP(b[:])
		if err != nil {
			return
		}
		reply := BuildBindingResponse(b[:n], first)
		_, second, err := c.ReadFromUDP(b[:])
		if err == nil && first.String() == second.String() {
			c.WriteToUDP(reply, second)
		}
	}()
	m, err := DiscoverMapping(t.Context(), []string{c.LocalAddr().String()}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
}
func TestDiscoverMappingCancel(t *testing.T) {
	c := silentServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { var b [512]byte; c.ReadFromUDP(b[:]); cancel() }()
	start := time.Now()
	m, err := DiscoverMapping(ctx, []string{c.LocalAddr().String()}, 2*time.Second)
	if !errors.Is(err, context.Canceled) || m != nil || time.Since(start) > time.Second {
		t.Fatal(m, err)
	}
}
