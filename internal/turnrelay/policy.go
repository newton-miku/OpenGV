// Package turnrelay runs the optional, authenticated OpenGV UDP relay.
package turnrelay

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/turn/v5"
	"golang.org/x/time/rate"
)

const Realm = "opengv"

// PublicIP is the advertised address. Loopback is exclusively for local pairs.
type Config struct {
	Listen, PublicIP               string
	MinPort, MaxPort               int
	UserBPS, TotalBPS              int
	MaxAllocations, PerUser, PerIP int
}

func Defaults() Config {
	return Config{MinPort: 49152, MaxPort: 49343, UserBPS: 1500000, TotalBPS: 12500000, MaxAllocations: 128, PerUser: 4, PerIP: 12}
}

func (c Config) Validate() error {
	listen, err := netip.ParseAddrPort(c.Listen)
	ip, e := netip.ParseAddr(c.PublicIP)
	if err != nil || !listen.Addr().Is4() || listen.Addr().IsMulticast() || listen.Port() == 0 || e != nil || !ip.Is4() || listen.Addr().IsLoopback() != ip.IsLoopback() || (!ip.IsLoopback() && !public(ip)) {
		return errors.New("内置中继需要 IPv4 监听地址和可路由的公网 IPv4；回环测试要求两个地址均为回环地址")
	}
	if c.MinPort < 1024 || c.MaxPort > 65535 || c.MinPort > c.MaxPort || int(listen.Port()) >= c.MinPort && int(listen.Port()) <= c.MaxPort {
		return errors.New("中继端口范围必须在 1024..65535 之间且不含监听端口")
	}
	if c.UserBPS < 125000 || c.UserBPS > 25000000 || c.TotalBPS < c.UserBPS || c.TotalBPS > 1000000000 {
		return errors.New("内置中继不允许不限速：每用户 125000..25000000 B/s，总出口须不低于单用户且不超过 1000000000 B/s")
	}
	if c.MaxAllocations < 1 || c.MaxAllocations > 4096 || c.MaxAllocations > c.MaxPort-c.MinPort+1 || c.PerUser < 1 || c.PerIP < 1 || c.PerUser > c.MaxAllocations || c.PerIP > c.MaxAllocations {
		return errors.New("中继总分配数必须为 1..4096 且不超过端口数量，用户和 IP 配额须在 1 到总数之间")
	}
	return nil
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Accept the existing account and hosted-invite TURN REST formats. Account
// quotas intentionally ignore credential renewal, login and device IDs.
var accountName = regexp.MustCompile("^([a-z0-9._@-]{3,64}):[1-9][0-9]{8}:[0-9a-f]{12}$")

func principal(name string) (string, int64) {
	stamp, label, ok := strings.Cut(name, ":")
	if !ok || len(name) > 128 {
		return "", 0
	}
	expiry, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || expiry <= 0 || strconv.FormatInt(expiry, 10) != stamp {
		return "", 0
	}
	if m := accountName.FindStringSubmatch(label); m != nil {
		return "account:" + m[1], expiry
	}
	if len(label) == 22 {
		if b, err := base64.RawURLEncoding.Strict().DecodeString(label); err == nil && len(b) == 16 {
			return "invite:" + label, expiry
		}
	}
	return "", 0
}

func endpoint(a net.Addr) netip.AddrPort {
	if u, ok := a.(*net.UDPAddr); ok && u.Port > 0 && u.Port <= 65535 {
		ap := u.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	return netip.AddrPort{}
}

// Pion checks MESSAGE-INTEGRITY before invoking the allocation generator.
// Keep the full identity and client tuple for refreshes, not just the quota key.
func (s *Server) auth(r *turn.RequestAttributes) (string, []byte, bool) {
	ap := endpoint(r.SrcAddr)
	subject, expires := principal(r.Username)
	if r.Realm != Realm || !ap.Addr().Is4() || subject == "" {
		return "", nil, false
	}
	now := time.Now()
	if expires > now.Unix()+3*3600+60 {
		return "", nil, false
	}
	if r.Method == stun.MethodAllocate {
		if expires <= now.Unix() || s.enabled != nil && !s.enabled() {
			return "", nil, false
		}
	} else {
		// Existing desktop clients cannot rotate their bootstrap credential mid-call.
		// Only a live allocation on this exact socket can refresh, up to its hard end.
		s.mu.Lock()
		a := s.clients[ap]
		live := a != nil && a.name == r.Username && now.Before(a.end)
		s.mu.Unlock()
		if !live {
			return "", nil, false
		}
	}
	mac := hmac.New(sha1.New, s.secret) // TURN REST interoperability with existing coturn clients
	mac.Write([]byte(r.Username))
	password := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return ap.String() + "|" + r.Username, turn.GenerateAuthKey(r.Username, r.Realm, password), true
}

func bandwidth(bps int) *rate.Limiter {
	// 100 ms of headroom for a video burst, with no sleep on the shared read loop.
	return rate.NewLimiter(rate.Limit(bps), max(2048, bps/10))
}
