//go:build android && cgo

// Package anet implements the two interface queries used by Pion transport/v5.
// It is selected only by the Android binding module, not by the desktop build.
package anet

/*
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <string.h>
#if __ANDROID_API__ < 24
#error "Android getifaddrs requires API 24 or newer"
#endif

static int copy_ip(const struct sockaddr *sa, unsigned char *dst) {
	if (!sa) return 0;
	switch (sa->sa_family) {
	case AF_INET:
		memcpy(dst, &((const struct sockaddr_in *)sa)->sin_addr, 4);
		return 4;
	case AF_INET6:
		memcpy(dst, &((const struct sockaddr_in6 *)sa)->sin6_addr, 16);
		return 16;
	default:
		return 0;
	}
}

static unsigned int scope_id(const struct sockaddr *sa) {
	return sa && sa->sa_family == AF_INET6 ? ((const struct sockaddr_in6 *)sa)->sin6_scope_id : 0;
}
*/
import "C"

import (
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

func copyIP(sa *C.struct_sockaddr) []byte {
	var buf [net.IPv6len]byte
	n := int(C.copy_ip(sa, (*C.uchar)(unsafe.Pointer(&buf[0]))))
	return buf[:n]
}

func interfaceFlags(value C.uint) net.Flags {
	var flags net.Flags
	if value&C.IFF_UP != 0 {
		flags |= net.FlagUp
	}
	if value&C.IFF_RUNNING != 0 {
		flags |= net.FlagRunning
	}
	if value&C.IFF_LOOPBACK != 0 {
		flags |= net.FlagLoopback
	}
	if value&C.IFF_BROADCAST != 0 {
		flags |= net.FlagBroadcast
	}
	if value&C.IFF_POINTOPOINT != 0 {
		flags |= net.FlagPointToPoint
	}
	if value&C.IFF_MULTICAST != 0 {
		flags |= net.FlagMulticast
	}
	return flags
}

// The libc snapshot remains alive until all names/address bytes are copied.
// A non-IP record still establishes existence for interfaces with no IP address.
func snapshot(nameFilter string) ([]row, error) {
	var head *C.struct_ifaddrs
	if rc, errno := C.getifaddrs(&head); rc != 0 {
		if errno == nil {
			errno = syscall.EIO
		}
		return nil, fmt.Errorf("getifaddrs: %w", errno)
	}
	defer C.freeifaddrs(head)
	indices := make(map[string]int)
	var result []row
	for a := head; a != nil; a = a.ifa_next {
		if a.ifa_name == nil {
			return nil, fmt.Errorf("getifaddrs: missing interface name: %w", syscall.EINVAL)
		}
		name := C.GoString(a.ifa_name)
		if nameFilter != "" && name != nameFilter {
			continue
		}
		idx, ok := indices[name]
		if !ok {
			id, errno := C.if_nametoindex(a.ifa_name)
			if id == 0 {
				if errno == nil {
					errno = syscall.ENODEV
				}
				return nil, fmt.Errorf("if_nametoindex(%s): %w", name, errno)
			}
			idx = int(id)
			indices[name] = idx
		}
		r := row{name: name, index: idx, flags: interfaceFlags(a.ifa_flags)}
		if nameFilter != "" {
			r.ip = copyIP(a.ifa_addr)
			r.mask = copyIP(a.ifa_netmask)
			r.scope = uint32(C.scope_id(a.ifa_addr))
		}
		result = append(result, r)
	}
	return result, nil
}

// Interfaces returns OS-reported names, numeric indices and interface flags.
// Pion does not use the MTU or hardware address; these are not inferred.
func Interfaces() ([]net.Interface, error) {
	rows, err := snapshot("")
	if err != nil {
		return nil, err
	}
	return interfaces(rows)
}

// InterfaceAddrsByInterface validates both the current name and index.
func InterfaceAddrsByInterface(iface *net.Interface) ([]net.Addr, error) {
	if err := checkInterface(iface); err != nil {
		return nil, err
	}
	rows, err := snapshot(iface.Name)
	if err != nil {
		return nil, err
	}
	return addresses(rows, iface)
}
