package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type nic struct {
	name   string
	ip     net.IP
	subnet *net.IPNet
}
type options struct {
	ip                string
	port              int
	origin, cert, key string
	selfTest          bool
}

func (o options) validate() error {
	if o.port < 0 || o.port > 65535 {
		return errors.New("--port must be between 0 and 65535")
	}
	if o.selfTest && (o.ip != "" || o.port != 0 || o.origin != "" || o.cert != "" || o.key != "") {
		return errors.New("self-test only accepts loopback defaults")
	}
	if o.ip != "" {
		ip := net.ParseIP(o.ip)
		if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
			return errors.New("--lan-ip requires a private IPv4 on this computer")
		}
	}
	if o.origin != "" || o.cert != "" || o.key != "" {
		if o.origin == "" || o.cert == "" || o.key == "" {
			return errors.New("--viewer-origin, --tls-cert and --tls-key must be supplied together")
		}
		_, _, err := parseOrigin(o.origin, o.port)
		return err
	}
	return nil
}

// No route probes, UPnP, STUN, external calls or firewall changes.
func candidates() ([]nic, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []nic
	for _, dev := range ifs {
		if dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, e := dev.Addrs()
		if e != nil {
			continue
		}
		for _, addr := range addrs {
			ip, sub, e := net.ParseCIDR(addr.String())
			if e != nil || ip.To4() == nil || !ip.IsPrivate() {
				continue
			}
			ones, bits := sub.Mask.Size()
			if bits != 32 || ones < 1 || ones >= 32 {
				continue
			}
			out = append(out, nic{dev.Name, ip.To4(), sub})
		}
	}
	return out, nil
}

func nicRank(n string) int {
	l := strings.ToLower(n)
	for _, s := range []string{"virtual", "vpn", "vmware", "vbox", "vethernet", "wsl", "docker", "tun", "tap", "tailscale", "hyper-v", "zerotier", "loopback", "bridge"} {
		if strings.Contains(l, s) {
			return 2
		}
	}
	for _, s := range []string{"wi-fi", "wlan", "ethernet", "en", "eth", "wl", "无线", "以太网"} {
		if strings.HasPrefix(l, s) {
			return 0
		}
	}
	return 1
}

func selectNIC(devs []nic, want string) (nic, error) {
	ds := append([]nic(nil), devs...)
	sort.SliceStable(ds, func(i, j int) bool {
		a, b := nicRank(ds[i].name), nicRank(ds[j].name)
		if a != b {
			return a < b
		}
		if ds[i].name != ds[j].name {
			return ds[i].name < ds[j].name
		}
		return ds[i].ip.String() < ds[j].ip.String()
	})
	for _, d := range ds {
		if want == "" || d.ip.Equal(net.ParseIP(want)) {
			return d, nil
		}
	}
	return nic{}, errors.New("未找到可用的局域网 IPv4。请连接同一家庭或办公网络；多网卡时用 --lan-ip 指定本机 Wi-Fi / 网线地址。")
}

func parseOrigin(s string, selectedPort int) (*url.URL, int, error) {
	u, e := url.Parse(s)
	bad := errors.New("--viewer-origin requires a plain https origin matching the listening port")
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.RawFragment != "" || u.ForceQuery || strings.ContainsAny(s, "#?\\") {
		return nil, 0, bad
	}
	h := strings.ToLower(u.Hostname())
	if h == "" || len(h) > 253 || strings.HasSuffix(u.Host, ":") {
		return nil, 0, bad
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.To4() == nil || !ip.IsPrivate() {
			return nil, 0, bad
		}
	} else {
		for _, p := range strings.Split(h, ".") {
			if len(p) < 1 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
				return nil, 0, bad
			}
			for _, ch := range p {
				if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
					return nil, 0, bad
				}
			}
		}
	}
	p := 443
	if u.Port() != "" {
		n, e := strconv.Atoi(u.Port())
		if e != nil || n < 1 || n > 65535 {
			return nil, 0, bad
		}
		p = n
	}
	if selectedPort != 0 && selectedPort != p {
		return nil, 0, bad
	}
	u.Host = h
	if p != 443 {
		u.Host = net.JoinHostPort(h, strconv.Itoa(p))
	}
	u.Path = ""
	u.RawPath = ""
	return u, p, nil
}

func newSecret() (string, error) {
	var buf [32]byte
	if _, e := rand.Read(buf[:]); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

func temporaryLeaf(ip net.IP, now time.Time) (tls.Certificate, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return tls.Certificate{}, e
	}
	n, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return tls.Certificate{}, e
	}
	n.Add(n, big.NewInt(1))
	c := &x509.Certificate{SerialNumber: n, Subject: pkix.Name{CommonName: "OpenGV local mirror"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(24 * time.Hour), IPAddresses: []net.IP{ip}, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if e != nil {
		return tls.Certificate{}, e
	}
	leaf, e := x509.ParseCertificate(der)
	if e != nil {
		return tls.Certificate{}, e
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

type endpoint struct {
	listener        net.Listener
	viewerURL, host string
	subnet          *net.IPNet
}

func openEndpoint(o options) (endpoint, error) {
	ds, e := candidates()
	if e != nil {
		return endpoint{}, e
	}
	d, e := selectNIC(ds, o.ip)
	if e != nil {
		return endpoint{}, e
	}
	port := o.port
	var origin *url.URL
	var cert tls.Certificate
	now := time.Now()
	if o.origin == "" {
		cert, e = temporaryLeaf(d.ip, now)
	} else {
		origin, port, e = parseOrigin(o.origin, o.port)
		if e != nil {
			return endpoint{}, e
		}
		if a := net.ParseIP(origin.Hostname()); a != nil && !a.Equal(d.ip) {
			return endpoint{}, errors.New("HTTPS 地址的 IPv4 与选定网卡不一致")
		}
		cert, e = tls.LoadX509KeyPair(o.cert, o.key)
		if e == nil {
			var leaf *x509.Certificate
			leaf, e = x509.ParseCertificate(cert.Certificate[0])
			if e == nil {
				e = leaf.VerifyHostname(origin.Hostname())
				if e == nil && (now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter)) {
					e = errors.New("TLS certificate outside validity period")
				}
			}
		}
	}
	if e != nil {
		return endpoint{}, fmt.Errorf("局域网 TLS 准备失败：%w", e)
	}
	raw, e := net.Listen("tcp4", net.JoinHostPort(d.ip.String(), strconv.Itoa(port)))
	if e != nil {
		return endpoint{}, fmt.Errorf("局域网端口未启动：%w", e)
	}
	h := raw.Addr().String()
	var v string
	if origin == nil {
		q := url.Values{"cert": []string{base64.RawURLEncoding.EncodeToString(cert.Certificate[0])}}
		u := &url.URL{Scheme: "ogvcast", Host: h, Path: "/watch", RawQuery: q.Encode()}
		v = u.String()
	} else {
		h = origin.Host
		origin.Path = "/watch"
		v = origin.String()
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	return endpoint{tls.NewListener(raw, cfg), v, h, d.subnet}, nil
}
