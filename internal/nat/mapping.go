package nat

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"strings"
	"sync"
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
	// Race independent sockets so replies cannot be consumed by another reader.
	race, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	jobs := make(chan string, len(servers))
	seen := map[string]bool{}
	for _, raw := range servers {
		server := stunAddress(raw)
		if server != "" && !seen[server] {
			jobs <- server
			seen[server] = true
		}
	}
	close(jobs)
	results := make(chan *Mapping)
	var workers sync.WaitGroup
	const parallel = 4
	deadline, _ := race.Deadline()
	for range min(parallel, len(seen)) {
		workers.Go(func() {
			for server := range jobs {
				if race.Err() != nil {
					return
				}
				// Reserve time for later servers even if the first batch is silent.
				rounds := 1 + (len(jobs)+parallel-1)/parallel
				attempt, finish := context.WithTimeout(race, time.Until(deadline)/time.Duration(rounds))
				addr, err := resolveMappingServer(attempt, server)
				if err != nil {
					finish()
					continue
				}
				m := probeMapping(attempt, addr)
				finish()
				if m == nil {
					continue
				}
				select {
				case results <- m:
				case <-race.Done():
					m.Close()
				}
				return
			}
		})
	}
	go func() { workers.Wait(); close(results) }()
	m := <-results
	cancel()
	workers.Wait()
	if err := context.Cause(ctx); err != nil {
		m.Close()
		return nil, err
	}
	if m == nil {
		return nil, ErrMappingUnavailable
	}
	return m, nil
}

func stunAddress(raw string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "stun://"), "stun:")
}

func resolveMappingServer(ctx context.Context, server string) (*net.UDPAddr, error) {
	host, service, err := net.SplitHostPort(server)
	if err != nil || host == "" {
		return nil, ErrMappingUnavailable
	}
	port, err := net.DefaultResolver.LookupPort(ctx, "udp4", service)
	if err != nil || port == 0 {
		return nil, ErrMappingUnavailable
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return nil, ErrMappingUnavailable
	}
	return &net.UDPAddr{IP: ips[0], Port: port}, nil
}

func probeMapping(ctx context.Context, server *net.UDPAddr) *Mapping {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	deadline, _ := ctx.Deadline()
	ip, port, err := queryBinding(conn, server, time.Until(deadline), 3)
	observed, parseErr := netip.ParseAddr(ip)
	if err == nil && parseErr == nil && observed.Is4() && !observed.IsUnspecified() && port > 0 && port <= 65535 && stop() {
		return &Mapping{Conn: conn, Local: addrPortOf(conn.LocalAddr()), Public: netip.AddrPortFrom(observed, uint16(port))}
	}
	stop()
	_ = conn.Close()
	return nil
}

// ParseSTUNServer accepts the forms the manifest and the runtime config use.
func ParseSTUNServer(raw string) (*net.UDPAddr, error) {
	s := stunAddress(raw)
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
