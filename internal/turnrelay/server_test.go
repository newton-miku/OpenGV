package turnrelay

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/turn/v5"
	"golang.org/x/time/rate"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	c := Defaults()
	l, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	c.Listen = l.LocalAddr().String()
	c.PublicIP = "127.0.0.1"
	c.MinPort, c.MaxPort = 34000, 34999
	if endpoint(l.LocalAddr()).Port() >= 34000 && endpoint(l.LocalAddr()).Port() <= 34999 {
		c.MinPort, c.MaxPort = 35000, 35999
	}
	return c
}

func TestConfig(t *testing.T) {
	c := testConfig(t)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", strings.Repeat("a", 31), strings.Repeat(" ", 32), strings.Repeat("b", 513)} {
		if s, e := Start(c, []byte(key), nil); e == nil {
			s.Close()
			t.Fatal("invalid key")
		}
	}
	c.Listen = "0.0.0.0:3478"
	for _, ip := range []string{"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "100.64.1.1", "169.254.1.1", "203.0.113.1", "224.0.0.1", "255.255.255.255"} {
		c.PublicIP = ip
		if c.Validate() == nil || public(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	c.PublicIP = "1.2.3.4"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){func(c *Config) { c.TotalBPS = 0 }, func(c *Config) { c.UserBPS = 0 }, func(c *Config) { c.PerIP = 0 }, func(c *Config) { c.PerUser = 0 }, func(c *Config) { c.MinPort = 3478 }, func(c *Config) { c.MaxAllocations = 5000 }} {
		bad := c
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
}

func startTest(t *testing.T, c Config, enabled func() bool) *Server {
	t.Helper()
	s, e := Start(c, []byte(strings.Repeat("k", 32)), enabled)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func request(ip string, port int, user string) *turn.RequestAttributes {
	return &turn.RequestAttributes{SrcAddr: &net.UDPAddr{IP: net.ParseIP(ip), Port: port}, Username: fmt.Sprintf("%d:%s:123456789:abcdef123456", time.Now().Unix()+300, user), Realm: Realm, Method: stun.MethodAllocate}
}

func allocate(s *Server, r *turn.RequestAttributes) *allocation {
	id, _, ok := s.auth(r)
	if !ok || !s.quota(id, Realm, r.SrcAddr) {
		return nil
	}
	conn, _, err := s.AllocatePacketConn(turn.AllocateListenerConfig{Network: "udp4", UserID: id, Realm: Realm})
	if err != nil {
		return nil
	}
	return conn.(*allocation)
}

func TestAuthAndQuotas(t *testing.T) {
	c := testConfig(t)
	c.PerUser = 1
	c.PerIP = 2
	c.MaxAllocations = 2
	on := false
	s := startTest(t, c, func() bool { return on })
	r := request("127.0.0.1", 12345, "alice")
	if allocate(s, r) != nil {
		t.Fatal("disabled")
	}
	on = true
	for _, v := range []string{"1:alice:123456789:abcdef123456", "bad", "9999999999:alice:123456789:abcdef123456"} {
		bad := *r
		bad.Username = v
		if _, _, ok := s.auth(&bad); ok {
			t.Fatal(v)
		}
	}
	r.Realm = "other"
	if _, _, ok := s.auth(r); ok {
		t.Fatal("realm")
	}
	r.Realm = Realm
	a := allocate(s, r)
	if a == nil {
		t.Fatal("initial")
	}
	on = false
	for _, method := range []stun.Method{stun.MethodRefresh, stun.MethodCreatePermission, stun.MethodChannelBind} {
		r.Method = method
		if _, _, ok := s.auth(r); !ok {
			t.Fatal(method)
		}
		wrong := *r
		wrong.Username += "0"
		if _, _, ok := s.auth(&wrong); ok {
			t.Fatal("wrong identity")
		}
	}
	on = true
	r.Method = stun.MethodAllocate
	other := request("127.0.0.2", 12346, "alice")
	other.Username = strings.Replace(other.Username, "123456789", "987654321", 1)
	if allocate(s, other) != nil {
		t.Fatal("user quota")
	}
	if allocate(s, request("127.0.0.1", 12347, "bob")) == nil {
		t.Fatal("second")
	}
	if allocate(s, request("127.0.0.2", 12348, "cat")) != nil {
		t.Fatal("global quota")
	}
	a.Close()
	b := allocate(s, r)
	if b == nil || a.limits != b.limits || a.source != b.source {
		t.Fatal("reconnect reset budget")
	}
	if x := s.Snapshot(); x.Active != 2 || x.Users != 2 || x.QuotaDenials != 2 {
		t.Fatal(x)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { s.Snapshot(); b.Close(); s.Close() })
	}
	wg.Wait()
	if x := s.Snapshot(); x.Active != 0 || x.Users != 0 {
		t.Fatal(x)
	}
}

func TestLimits(t *testing.T) {
	c := testConfig(t)
	c.UserBPS = 125000
	c.PerIP = 4
	s := startTest(t, c, nil)
	now := time.Now()
	for i := range 4 {
		a := allocate(s, request("127.0.0.1", 12000+i, fmt.Sprintf("u%02d", i)))
		if a == nil {
			t.Fatal(i)
		}
		for _, pair := range [][2]*rate.Limiter{{a.limits.up, a.source.up}, {a.limits.down, a.source.down}} {
			if a.allow(now, pair[0], pair[1], 12472) != (i < 3) {
				t.Fatal("IP limit", i)
			}
			if a.allow(now, pair[0], pair[1], 1) {
				t.Fatal("user limit")
			}
		}
	}
	if allocate(s, request("127.0.0.1", 13000, "other")) != nil {
		t.Fatal("ip allocation")
	}
	if x := s.Snapshot(); x.RateDrops != 10 || x.IPBPS != 375000 {
		t.Fatal(x)
	}
	c = testConfig(t)
	c.TotalBPS = c.UserBPS
	s = startTest(t, c, nil)
	a := allocate(s, request("127.0.0.1", 12000, "one"))
	b := allocate(s, request("127.0.0.2", 12001, "two"))
	if !a.allow(now, a.limits.up, a.source.up, c.UserBPS/10-28) || b.allow(now, b.limits.down, b.source.down, 1) || !b.allow(now.Add(time.Second), b.limits.down, b.source.down, 1) {
		t.Fatal("global limit/refill")
	}
}

func TestEmbeddedPacketPolicy(t *testing.T) {
	c := testConfig(t)
	c.UserBPS = 125000
	s := startTest(t, c, nil)
	a := allocate(s, request("127.0.0.1", 10001, "sender"))
	b := allocate(s, request("127.0.0.1", 10002, "receiver"))
	if a == nil || b == nil {
		t.Fatal("allocation")
	}
	payload := []byte("frame")
	for _, dst := range []net.Addr{a.LocalAddr(), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8111}, &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 8100}} {
		if _, err := a.WriteTo(payload, dst); err != nil {
			t.Fatal(err)
		}
	}
	if s.Snapshot().ToPeerBytes != 0 {
		t.Fatal("unexpected target")
	}
	if _, err := a.WriteTo(payload, b.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := b.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, src, err := b.ReadFrom(buf)
	if err != nil || string(buf[:n]) != string(payload) || src.String() != a.LocalAddr().String() {
		t.Fatal("datagram mismatch", err)
	}
	if _, err := a.WriteTo(make([]byte, c.UserBPS/10), b.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if x := s.Snapshot(); x.RateDrops != 1 || x.ToPeerBytes != uint64(len(payload)) {
		t.Fatal(x)
	}
	port := b.LocalAddr().String()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenPacket("udp4", port)
	if err != nil {
		t.Fatal("port not released", err)
	}
	l.Close()
}
func TestEmbeddedRefreshScope(t *testing.T) {
	s := startTest(t, testConfig(t), nil)
	r := request("127.0.0.1", 11001, "tester")
	a := allocate(s, r)
	if a == nil {
		t.Fatal("allocate")
	}
	expired := "1:tester:123456789:abcdef123456"
	s.mu.Lock()
	a.name = expired
	s.mu.Unlock()
	r.Username = expired
	if _, _, ok := s.auth(r); ok {
		t.Fatal("expired allocation")
	}
	r.Method = stun.MethodRefresh
	if _, _, ok := s.auth(r); !ok {
		t.Fatal("existing call interrupted")
	}
	changed := *r
	changed.SrcAddr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 11002}
	if _, _, ok := s.auth(&changed); ok {
		t.Fatal("changed client")
	}
	a.Close()
	if _, _, ok := s.auth(r); ok {
		t.Fatal("expired refresh after close")
	}
	s.mu.Lock()
	s.sweep(time.Now().Add(3 * time.Second))
	left := len(s.budgets)
	s.mu.Unlock()
	if left != 0 {
		t.Fatal("uncleared budgets")
	}
}
