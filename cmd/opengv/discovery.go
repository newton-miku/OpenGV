package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"opengv/internal/proto"
)

const (
	lanRefresh = 500 * time.Millisecond
	lanExpiry  = 7 * time.Second // the host advertises every two seconds
	lanLimit   = 128
)

type lanDevice struct {
	addr netip.AddrPort
	name string
	res  string
}

// parseLANAnnouncement treats the broadcast as a discovery hint, not identity or authorization.
// The address comes from the datagram source; only the control port is advertised.
func parseLANAnnouncement(raw []byte, source netip.Addr) (lanDevice, bool) {
	source = source.Unmap()
	if len(raw) > 512 || !utf8.Valid(raw) || !source.Is4() || source.IsUnspecified() || source.IsMulticast() {
		return lanDevice{}, false
	}
	fields := strings.SplitN(string(raw), "|", 5)
	if len(fields) < 4 || fields[0] != proto.DiscMagic {
		return lanDevice{}, false
	}
	name := strings.TrimSpace(fields[1])
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(fields[1], unicode.IsControl) >= 0 {
		return lanDevice{}, false
	}
	port, err := strconv.ParseUint(fields[2], 10, 16)
	if err != nil || port == 0 {
		return lanDevice{}, false
	}
	var res string
	if width, height, ok := strings.Cut(fields[3], "x"); ok {
		w, ew := strconv.ParseUint(width, 10, 16)
		h, eh := strconv.ParseUint(height, 10, 16)
		if ew == nil && eh == nil && w > 0 && h > 0 {
			res = strconv.FormatUint(w, 10) + "x" + strconv.FormatUint(h, 10)
		}
	}
	return lanDevice{addr: netip.AddrPortFrom(source, uint16(port)), name: name, res: res}, true
}

type lanEntry struct {
	device   lanDevice
	lastSeen time.Time
}

type lanDevices map[netip.AddrPort]lanEntry

func (d lanDevices) record(device lanDevice, at time.Time) {
	if _, exists := d[device.addr]; !exists && len(d) >= lanLimit {
		return
	}
	d[device.addr] = lanEntry{device: device, lastSeen: at}
}

func (d lanDevices) snapshot(now time.Time) []lanDevice {
	out := make([]lanDevice, 0, len(d))
	for addr, entry := range d {
		if now.Sub(entry.lastSeen) >= lanExpiry {
			delete(d, addr)
			continue
		}
		out = append(out, entry.device)
	}
	slices.SortFunc(out, func(a, b lanDevice) int { return a.addr.Compare(b.addr) })
	return out
}

// localAddrSet returns every unicast address assigned to this machine so the
// watcher can ignore announcements sourced from itself.
func localAddrSet() map[netip.Addr]bool {
	self := make(map[netip.Addr]bool, 8)
	ifaces, err := net.Interfaces()
	if err != nil {
		return self
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip netip.Addr
			switch v := addr.(type) {
			case *net.IPNet:
				ip, _ = netip.AddrFromSlice(v.IP)
			case *net.IPAddr:
				ip, _ = netip.AddrFromSlice(v.IP)
			}
			if ip.IsValid() {
				self[ip.Unmap()] = true
			}
		}
	}
	return self
}

// watchLAN owns conn until cancellation or a socket failure. It publishes immutable,
// sorted snapshots when the roster changes without probing or connecting to peers.
// nil self keeps every announcement (test seam).
func watchLAN(ctx context.Context, conn *net.UDPConn, self map[netip.Addr]bool, publish func([]lanDevice)) error {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	devices := make(lanDevices)
	var previous []lanDevice
	// Read a full UDP datagram so overlong messages can be ignored on Windows too.
	buf := make([]byte, 65536)
	for ctx.Err() == nil {
		deadline := time.Now().Add(lanRefresh)
		if err := conn.SetReadDeadline(deadline); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		for time.Now().Before(deadline) {
			n, source, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				if errors.Is(err, os.ErrDeadlineExceeded) {
					break
				}
				return err
			}
			if device, ok := parseLANAnnouncement(buf[:n], source.Addr()); ok && !self[device.addr.Addr()] {
				devices.record(device, time.Now())
			}
		}
		current := devices.snapshot(time.Now())
		if ctx.Err() == nil && !slices.Equal(previous, current) {
			publish(current)
			previous = current
		}
	}
	return nil
}
