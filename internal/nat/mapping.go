package nat

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// ErrMappingUnavailable reports that no configured STUN server answered.
var ErrMappingUnavailable = errors.New("no STUN server returned a mapping")

// Mapping is one UDP socket together with the address a STUN server saw for it.
// Discovery and probing share the socket: a mapping learned on one port is
// useless if the probes leave from another.
type Mapping struct {
	Conn   *net.UDPConn
	Local  netip.AddrPort
	Public netip.AddrPort
}

// Close releases the socket.
func (m *Mapping) Close() {
	if m != nil && m.Conn != nil {
		_ = m.Conn.Close()
	}
}

// Endpoints lists the addresses to advertise: the observed public mapping first,
// then the local socket. A peer on the same LAN can only reach the latter.
func (m *Mapping) Endpoints() []netip.AddrPort {
	out := make([]netip.AddrPort, 0, 2)
	if m.Public.IsValid() && m.Public.Port() != 0 {
		out = append(out, m.Public)
	}
	if m.Local.IsValid() && m.Local.Port() != 0 && m.Local != m.Public {
		out = append(out, m.Local)
	}
	return out
}

// DiscoverMapping keeps the socket on which STUN actually observed the public
// endpoint. Discovery alone must not change the user's router or advertise a
// wildcard address as if it had been verified.
func DiscoverMapping(ctx context.Context, servers []string, timeout time.Duration) (*Mapping, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, fmt.Errorf("打开打洞端口：%w", err)
	}
	for _, server := range servers {
		if err := context.Cause(ctx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		addr, err := ParseSTUNServer(server)
		if err != nil {
			continue
		}
		ip, port, err := Query(conn, addr, timeout)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		observed, err := netip.ParseAddr(ip)
		if err == nil && !observed.IsUnspecified() {
			return &Mapping{Conn: conn, Local: addrPortOf(conn.LocalAddr()), Public: netip.AddrPortFrom(observed, uint16(port))}, nil
		}
	}
	_ = conn.Close()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return nil, ErrMappingUnavailable
}

// ParseSTUNServer accepts the forms the manifest and the runtime config use.
func ParseSTUNServer(raw string) (*net.UDPAddr, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "stun://")
	s = strings.TrimPrefix(s, "stun:")
	if s == "" || strings.Contains(s, "://") {
		return nil, fmt.Errorf("无效的 STUN 地址 %q", raw)
	}
	addr, err := net.ResolveUDPAddr("udp4", s)
	if err != nil {
		return nil, fmt.Errorf("解析 STUN 地址 %q：%w", raw, err)
	}
	if addr.Port == 0 {
		return nil, fmt.Errorf("STUN 地址缺少端口 %q", raw)
	}
	return addr, nil
}

// FormatPunchEndpoints renders addresses for the punch offer and answer. The
// exchange itself rides the authenticated desktop control channel, so the text
// form only has to be unambiguous.
func FormatPunchEndpoints(addrs []netip.AddrPort) string {
	parts := make([]string, 0, len(addrs))
	seen := make(map[netip.AddrPort]bool, len(addrs))
	for _, addr := range addrs {
		if !addr.IsValid() || addr.Port() == 0 || seen[addr] {
			continue
		}
		seen[addr] = true
		parts = append(parts, addr.String())
	}
	return strings.Join(parts, ",")
}

// ParsePunchEndpoints reads the text form and drops anything malformed.
func ParsePunchEndpoints(text string) []netip.AddrPort {
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
	out := make([]netip.AddrPort, 0, len(fields))
	seen := make(map[netip.AddrPort]bool, len(fields))
	for _, field := range fields {
		addr, err := netip.ParseAddrPort(strings.TrimSpace(field))
		if err != nil || addr.Port() == 0 || seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, addr)
	}
	return out
}

// EpochFromToken derives the fixed-channel epoch both ends share. The token is
// chosen by the controller and travels only inside the authenticated desktop
// control channel, so both sides can derive the same nonce without another
// round trip.
func EpochFromToken(token []byte) [16]byte {
	var epoch [16]byte
	sum := sha256.Sum256(token)
	copy(epoch[:], sum[:16])
	return epoch
}

// PunchTargets splits endpoints into the address and port lists Punch expects.
func PunchTargets(endpoints []netip.AddrPort) ([]netip.Addr, []int) {
	ips := make([]netip.Addr, 0, len(endpoints))
	ports := make([]int, 0, len(endpoints))
	seenAddr := make(map[netip.Addr]bool, len(endpoints))
	seenPort := make(map[int]bool, len(endpoints))
	for _, endpoint := range endpoints {
		if !endpoint.IsValid() || endpoint.Port() == 0 {
			continue
		}
		if !seenAddr[endpoint.Addr()] {
			seenAddr[endpoint.Addr()] = true
			ips = append(ips, endpoint.Addr())
		}
		port := int(endpoint.Port())
		if !seenPort[port] {
			seenPort[port] = true
			ports = append(ports, port)
		}
	}
	return ips, ports
}
