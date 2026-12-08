// Package wake sends one Wake-on-LAN magic packet to a directly attached LAN.
package wake

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

const wolPort = 9

// Validate checks the two user-supplied identifiers without looking up DNS or
// accessing an interface. Route and local-identity checks happen at send time.
func Validate(ip, mac string) error {
	_, _, err := target(ip, mac)
	return err
}

func target(ip, mac string) (netip.Addr, net.HardwareAddr, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.Is4() || !addr.IsPrivate() {
		return netip.Addr{}, nil, errors.New("请填写设备所在局域网的私有 IPv4 地址，不支持域名或公网地址")
	}
	hw, err := net.ParseMAC(strings.TrimSpace(mac))
	if err != nil || len(hw) != 6 || hw[0]&1 != 0 || (hw[0]|hw[1]|hw[2]|hw[3]|hw[4]|hw[5]) == 0 {
		return netip.Addr{}, nil, errors.New("请填写设备网卡的 6 字节单播 MAC 地址")
	}
	return addr, hw, nil
}

// An interface address retains its host bits, not just the masked network.
// Inventory is collected locally; no traffic is sent to discover devices.
type nic struct {
	flags    net.Flags
	mac      net.HardwareAddr
	prefixes []netip.Prefix
}

func interfaces() ([]nic, error) {
	list, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]nic, 0, len(list))
	for _, i := range list {
		n := nic{flags: i.Flags, mac: i.HardwareAddr}
		addrs, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr().Is4() {
				n.prefixes = append(n.prefixes, p)
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// Send never uses a global broadcast, an arbitrary host/port or an account
// relay. Success means the local UDP stack accepted the datagram, not that
// the machine woke up.
func Send(ip, mac string) error {
	return send(ip, mac, interfaces, writePacket)
}

func send(ip, mac string, inventory func() ([]nic, error), transmit func(netip.Addr, netip.AddrPort, []byte) error) error {
	addr, hw, err := target(ip, mac)
	if err != nil {
		return err
	}
	nics, err := inventory()
	if err != nil {
		return fmt.Errorf("读取本机网卡失败：%w", err)
	}
	var src, dst netip.Addr
	for _, n := range nics {
		if n.mac.String() == hw.String() {
			return errors.New("不能向本机网卡发送唤醒请求")
		}
		for _, p := range n.prefixes {
			local := p.Addr()
			if local == addr {
				return errors.New("不能唤醒本机地址")
			}
			if !p.IsValid() || !local.Is4() || !local.IsPrivate() || !p.Contains(addr) ||
				n.flags&(net.FlagUp|net.FlagBroadcast) != net.FlagUp|net.FlagBroadcast || n.flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
				continue
			}
			netAddr := p.Masked().Addr()
			if p.Bits() > 30 {
				return errors.New("所选网段没有可用的广播地址")
			}
			b := netAddr.As4()
			mask := net.CIDRMask(p.Bits(), 32)
			for j := range b {
				b[j] |= ^mask[j]
			}
			broadcast := netip.AddrFrom4(b)
			if !netAddr.IsPrivate() || !broadcast.IsPrivate() || addr == netAddr || addr == broadcast {
				return errors.New("需要私有网段内的一台设备地址，不能填写网络或广播地址")
			}
			if src.IsValid() {
				return errors.New("多个本地网络匹配此地址，无法确定唯一唤醒接口")
			}
			src, dst = local, broadcast
		}
	}
	if !src.IsValid() {
		return errors.New("此地址不在本机直连的私有 IPv4 广播网段内")
	}
	var packet [6 + 16*6]byte
	for i := range packet[:6] {
		packet[i] = 0xff
	}
	for i := 6; i < len(packet); i += 6 {
		copy(packet[i:i+6], hw)
	}
	return transmit(src, netip.AddrPortFrom(dst, wolPort), packet[:])
}

func writePacket(src netip.Addr, dst netip.AddrPort, packet []byte) error {
	c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(src, 0)), net.UDPAddrFromAddrPort(dst))
	if err != nil {
		return err
	}
	defer c.Close()
	if err = c.SetWriteDeadline(time.Now().Add(400 * time.Millisecond)); err != nil {
		return err
	}
	n, err := c.Write(packet)
	if err == nil && n != len(packet) {
		return io.ErrShortWrite
	}
	return err
}
