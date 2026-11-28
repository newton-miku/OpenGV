package castpair

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

var errNetwork = errors.New("no directly connected private IPv4 subnet")

// Prefixes retain the interface address (not a masked network address).
func activePrefixes() ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, errNetwork
	}
	var out []netip.Prefix
	for _, intf := range ifaces {
		if intf.Flags&(net.FlagUp|net.FlagRunning) != net.FlagUp|net.FlagRunning || intf.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := intf.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

var privateNetworks = [...]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}

func sourceAddress(dst netip.Addr, prefixes []netip.Prefix) (netip.Addr, error) {
	if !dst.Is4() || !dst.IsPrivate() {
		return netip.Addr{}, errNetwork
	}
	var best netip.Prefix
	for _, p := range prefixes {
		if !p.IsValid() || !p.Contains(dst) {
			continue
		}
		for _, block := range privateNetworks {
			if block.Contains(dst) && block.Contains(p.Addr()) && p.Bits() >= block.Bits() && (!best.IsValid() || p.Bits() > best.Bits()) {
				best = p
			}
		}
	}
	if !best.IsValid() || best.Bits() >= 31 {
		return netip.Addr{}, errNetwork
	}
	ip := dst.As4()
	bits := binary.BigEndian.Uint32(ip[:])
	hostMask := ^uint32(0) >> uint(best.Bits())
	if host := bits & hostMask; host == 0 || host == hostMask {
		return netip.Addr{}, errNetwork
	}
	return best.Addr(), nil
}

func lanSource(dst netip.Addr) (netip.Addr, error) {
	prefixes, err := activePrefixes()
	if err != nil {
		return netip.Addr{}, err
	}
	return sourceAddress(dst, prefixes)
}

func dialLAN(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IP(src.AsSlice())}}
	return d.DialContext(ctx, "tcp4", dst.String())
}

func (g *Gateway) peerClient(dst netip.AddrPort, cert *x509.Certificate) *http.Client {
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{
		Proxy: nil, DisableCompression: true, DisableKeepAlives: true, MaxConnsPerHost: maxViews, MaxResponseHeaderBytes: 16 << 10,
		TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: roots, ServerName: dst.Addr().String(),
			// Normal chain, validity, EKU and IP SAN verification precedes this pin.
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, cert.Raw) {
					return errInvite
				}
				return nil
			}},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != dst.String() {
				return nil, errNetwork
			}
			// Recheck on each connection: changing Wi-Fi or losing the subnet must not fall back to a gateway.
			src, err := g.source(dst.Addr())
			if err != nil {
				return nil, errNetwork
			}
			return g.dial(ctx, src, dst)
		},
	}
	return &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
