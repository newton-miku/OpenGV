package account

import (
	"golang.org/x/sys/windows/registry"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
)

// Keep explicit Go proxy settings and bypasses authoritative. Only the
// account client uses the current user's manual Windows HTTPS proxy.
func accountTransport() http.RoundTripper {
	for _, name := range []string{"HTTPS_PROXY", "NO_PROXY"} {
		if os.Getenv(name) != "" {
			return nil
		}
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil
	}
	tr := base.Clone()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		if req.URL.Scheme != "https" {
			return http.ProxyFromEnvironment(req)
		}
		key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
		if err != nil {
			return nil, nil
		}
		defer key.Close()
		enabled, _, _ := key.GetIntegerValue("ProxyEnable")
		if enabled == 0 {
			return nil, nil
		}
		proxy, _, _ := key.GetStringValue("ProxyServer")
		bypass, _, _ := key.GetStringValue("ProxyOverride")
		return windowsProxy(req.URL, proxy, bypass), nil
	}
	return tr
}
func windowsProxy(u *url.URL, proxy, bypass string) *url.URL {
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	if host == "localhost" || ip.IsLoopback() {
		return nil
	}
	for _, rule := range strings.Split(strings.ToLower(bypass), ";") {
		rule = strings.TrimSpace(rule)
		if rule == "<local>" && ip == nil && !strings.Contains(host, ".") {
			return nil
		}
		for _, target := range []string{host, strings.ToLower(u.Host), strings.ToLower(u.Scheme + "://" + u.Host)} {
			if match, _ := path.Match(rule, target); match {
				return nil
			}
		}
	}
	if strings.Contains(proxy, "=") {
		var selected string
		for _, entry := range strings.Split(proxy, ";") {
			k, v, _ := strings.Cut(entry, "=")
			if strings.EqualFold(strings.TrimSpace(k), "https") {
				selected = v
				break
			}
		}
		proxy = selected
	}
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return nil
	}
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	p, err := url.Parse(proxy)
	if err != nil || p.Hostname() == "" || p.User != nil || p.Path != "" || p.RawQuery != "" || p.Fragment != "" || (p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5") {
		return nil
	}
	return p
}
