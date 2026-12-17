package systemproxy

import (
	"net/url"
	"testing"
)

func TestWindowsProxy(t *testing.T) {
	for _, tc := range []struct{ host, proxy, bypass, want string }{
		{"example.org", "127.0.0.1:7890", "<local>", "http://127.0.0.1:7890"},
		{"example.org", "http=a:80;https=b:81", "", "http://b:81"},
		{"example.org", "http=a:80", "", ""}, {"localhost", "a:80", "", ""}, {"[::1]", "a:80", "", ""}, {"a.example.org", "a:80", "*.EXAMPLE.org", ""}, {"intranet", "a:80", "<local>", ""},
	} {
		u, _ := url.Parse("https://" + tc.host)
		p := windowsProxy(u, tc.proxy, tc.bypass)
		got := ""
		if p != nil {
			got = p.String()
		}
		if got != tc.want {
			t.Errorf("%v got %q", tc, got)
		}
	}
}
