package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"opengv/internal/proto"
	"strconv"
	"strings"
)

type options struct {
	listen, target, origin, cert, key string
	noOpen                            bool
}
type config struct {
	listen                    netip.AddrPort
	target, origin, cert, key string
	lan                       bool
	prefixes                  []netip.Prefix
}

func targetAddress(raw string) (netip.AddrPort, error) {
	s := strings.TrimSpace(raw)
	var ap netip.AddrPort
	var err error
	if !strings.Contains(s, ":") {
		var a netip.Addr
		a, err = netip.ParseAddr(s)
		ap = netip.AddrPortFrom(a, proto.PortCtrl)
	} else {
		ap, err = netip.ParseAddrPort(s)
	}
	if err != nil || !ap.Addr().Is4() || !(ap.Addr().IsPrivate() || ap.Addr() == netip.MustParseAddr("127.0.0.1")) || ap.Port() == 0 {
		return netip.AddrPort{}, errors.New("请输入被控端显示的局域网 IPv4 地址和端口")
	}
	return ap, nil
}

func privateInterfaces() ([]netip.Prefix, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, it := range all {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, e := it.Addrs()
		if e != nil {
			continue
		}
		for _, v := range addrs {
			p, e := netip.ParsePrefix(v.String())
			if e == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
				out = append(out, p)
			}
		}
	}
	return out, nil
}
func reachable(a netip.Addr, ps []netip.Prefix) bool {
	if a == netip.MustParseAddr("127.0.0.1") {
		return true
	}
	if !a.Is4() || !a.IsPrivate() {
		return false
	}
	for _, p := range ps {
		if !p.Contains(a) {
			continue
		}
		if p.Bits() < 31 {
			v := a.As4()
			base := p.Masked().Addr().As4()
			last := true
			for i := p.Bits(); i < 32; i++ {
				if v[i/8]&(1<<(7-i%8)) == 0 {
					last = false
					break
				}
			}
			if v == base || last {
				continue
			}
		}
		return true
	}
	return false
}
func makeConfig(o options, ps []netip.Prefix) (config, error) {
	var c config
	ap, e := netip.ParseAddrPort(o.listen)
	if e != nil || !ap.Addr().Is4() {
		return c, errors.New("-listen 必须是具体 IPv4:端口")
	}
	c.listen = ap
	c.prefixes = ps
	if o.target != "" {
		t, e := targetAddress(o.target)
		if e != nil {
			return c, e
		}
		if !reachable(t.Addr(), ps) {
			return c, errors.New("被控端不在本机直连的私有局域网")
		}
		c.target = t.String()
	}
	if ap.Addr() == netip.MustParseAddr("127.0.0.1") {
		if o.origin != "" || o.cert != "" || o.key != "" {
			return c, errors.New("本机模式使用 HTTP；LAN HTTPS 请选具体网卡 IPv4")
		}
		return c, nil
	}
	var hasNIC bool
	for _, p := range ps {
		if p.Addr() == ap.Addr() {
			hasNIC = true
			break
		}
	}
	if !hasNIC || !ap.Addr().IsPrivate() || ap.Port() == 0 || c.target == "" || o.cert == "" || o.key == "" {
		return c, errors.New("LAN 模式须选本机私网 IPv4、固定非零端口、-host、-origin、-tls-cert 和 -tls-key")
	}
	u, e := url.Parse(o.origin)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(o.origin, "#") || o.origin != "https://"+u.Host || strings.ContainsAny(u.Host, "[]%") || strings.HasSuffix(u.Host, ":") {
		return c, errors.New("-origin 应为无路径的 https://名称[:端口]")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	if port != strconv.Itoa(int(ap.Port())) {
		return c, errors.New("-origin 的端口必须与 -listen 相同")
	}
	name := u.Hostname()
	if ip, e := netip.ParseAddr(name); e == nil {
		if ip != ap.Addr() {
			return c, errors.New("-origin 的 IP 必须是选中的网卡地址")
		}
	} else {
		if len(name) > 253 || name != strings.ToLower(name) {
			return c, errors.New("-origin 请使用小写 DNS 名")
		}
		for _, label := range strings.Split(name, ".") {
			if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return c, errors.New("无效 DNS 名")
			}
			for _, ch := range label {
				if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
					return c, errors.New("无效 DNS 名")
				}
			}
		}
	}
	if u.Port() == "443" {
		return c, fmt.Errorf("HTTPS 默认端口请从 -origin 省略 :443")
	}
	c.origin = o.origin
	c.cert = o.cert
	c.key = o.key
	c.lan = true
	return c, nil
}
func (c config) acceptPeer(raw string) bool {
	p, e := netip.ParseAddrPort(raw)
	if e != nil {
		return false
	}
	a := p.Addr().Unmap()
	if !c.lan {
		return a == netip.MustParseAddr("127.0.0.1")
	}
	if !a.Is4() || !a.IsPrivate() {
		return false
	}
	for _, n := range c.prefixes {
		if n.Addr() == c.listen.Addr() && n.Contains(a) {
			return true
		}
	}
	return false
}
