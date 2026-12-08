//go:build android || androidnet_test

package anet

import (
	"fmt"
	"net"
	"sort"
	"syscall"
)

// row owns its Go-backed slices; none reference memory freed by freeifaddrs.
type row struct {
	name  string
	index int
	flags net.Flags
	ip    net.IP
	mask  net.IPMask
	scope uint32
}

func interfaces(rows []row) ([]net.Interface, error) {
	byIndex := make(map[int]net.Interface)
	byName := make(map[string]int)
	for _, r := range rows {
		if r.name == "" || r.index <= 0 {
			return nil, fmt.Errorf("invalid interface %q index %d: %w", r.name, r.index, syscall.EINVAL)
		}
		entry, seen := byIndex[r.index]
		if (seen && entry.Name != r.name) || (byName[r.name] != 0 && byName[r.name] != r.index) {
			return nil, fmt.Errorf("inconsistent interface %s/%d: %w", r.name, r.index, syscall.ENODEV)
		}
		entry.Name, entry.Index, entry.Flags = r.name, r.index, entry.Flags|r.flags
		byIndex[r.index], byName[r.name] = entry, r.index
	}
	out := make([]net.Interface, 0, len(byIndex))
	for _, entry := range byIndex {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

func checkInterface(iface *net.Interface) error {
	if iface == nil || iface.Name == "" || iface.Index <= 0 {
		return fmt.Errorf("missing interface name or index: %w", syscall.EINVAL)
	}
	return nil
}

func addresses(rows []row, iface *net.Interface) ([]net.Addr, error) {
	if err := checkInterface(iface); err != nil {
		return nil, err
	}
	var out []net.Addr
	found := false
	for _, r := range rows {
		if r.name != iface.Name {
			continue
		}
		if r.index != iface.Index {
			return nil, fmt.Errorf("stale index %d for %s/%d: %w", iface.Index, r.name, r.index, syscall.ENODEV)
		}
		found = true
		if len(r.ip) == 0 { // nil, link-layer or other non-IP record
			continue
		}
		if (len(r.ip) != net.IPv4len && len(r.ip) != net.IPv6len) || len(r.mask) != len(r.ip) {
			return nil, fmt.Errorf("%s: missing or incompatible IP netmask", r.name)
		}
		if _, bits := r.mask.Size(); bits != 8*len(r.ip) {
			return nil, fmt.Errorf("%s: noncontiguous IP netmask", r.name)
		}
		if len(r.ip) == net.IPv6len && (r.scope != 0 || r.ip.IsLinkLocalUnicast() || r.ip.IsLinkLocalMulticast() || r.ip.IsInterfaceLocalMulticast()) {
			if r.scope != 0 && int(r.scope) != r.index {
				return nil, fmt.Errorf("%s: IPv6 scope %d differs from index %d: %w", r.name, r.scope, r.index, syscall.ENODEV)
			}
			// IPNet has no zone field. Pion accepts an IPAddr for scoped IPv6.
			out = append(out, &net.IPAddr{IP: r.ip, Zone: r.name})
		} else {
			// Preserve the individual host address; do not replace it with IP.Mask(mask).
			out = append(out, &net.IPNet{IP: r.ip, Mask: r.mask})
		}
	}
	if !found {
		return nil, fmt.Errorf("interface %s/%d not found: %w", iface.Name, iface.Index, syscall.ENODEV)
	}
	return out, nil
}
