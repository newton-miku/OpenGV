package accountsession

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

func canonicalOrigin(raw string) (string, error) {
	bad := errors.New("invalid account session origin")
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" ||
		u.RawPath != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", bad
	}
	host := strings.ToLower(u.Hostname())
	ip, _ := netip.ParseAddr(host)
	if ip.IsValid() {
		if ip.Zone() != "" {
			return "", bad
		}
		host = ip.String()
	}
	defaultPort := 443
	switch u.Scheme {
	case "https":
	case "http":
		if !ip.IsLoopback() {
			return "", bad
		}
		defaultPort = 80
	default:
		return "", bad
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", bad
		}
		if number != defaultPort {
			return u.Scheme + "://" + net.JoinHostPort(host, strconv.Itoa(number)), nil
		}
	}
	if ip.Is6() {
		host = "[" + host + "]"
	}
	return u.Scheme + "://" + host, nil
}
