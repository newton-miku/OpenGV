package account

import (
	"bytes"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestAdminVendorAssetsOffline(t *testing.T) {
	s := newWebTestAccount(t)
	get := func(asset string, status int, media string) []byte {
		t.Helper()
		r := httptest.NewRecorder()
		s.ServeHTTP(r, httptest.NewRequest("GET", "/admin/vendor/"+asset, nil))
		if r.Code != status {
			t.Fatalf("%s: %d, want %d", asset, r.Code, status)
		}
		if media != "" {
			h := r.Header()
			if h.Get("Content-Type") != media || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
				t.Errorf("bad response for %s: %v", asset, h)
			}
			csp := h.Get("Content-Security-Policy")
			if !strings.Contains(csp, "style-src 'self'; img-src 'self'") || strings.Contains(csp, "data:") || strings.Contains(csp, "unsafe-inline") {
				t.Errorf("unexpected CSP: %s", csp)
			}
		}
		return r.Body.Bytes()
	}
	css := get("tabler-1.7.5.min.css", 200, "text/css; charset=utf-8")
	for _, class := range []string{".datagrid", ".table", ".form-control", ".btn-primary", "--tblr-"} {
		if !bytes.Contains(css, []byte(class)) {
			t.Fatalf("missing library component %s", class)
		}
	}
	if bytes.Contains(css, []byte("@import")) || bytes.Contains(css, []byte("sourceMappingURL")) {
		t.Fatal("CSS requests an unbundled asset")
	}
	links := regexp.MustCompile(`url\("(controls/[0-9a-f]{20}\.svg)"\)`).FindAllSubmatch(css, -1)
	if len(links) != bytes.Count(css, []byte("url(")) {
		t.Fatal("non-local CSS asset")
	}
	unique := map[string]bool{}
	for _, link := range links {
		unique[string(link[1])] = true
	}
	if len(unique) != 20 {
		t.Fatalf("control icons: %d", len(unique))
	}
	for asset := range unique {
		if !bytes.Contains(get(asset, 200, "image/svg+xml"), []byte("<svg")) {
			t.Fatal("missing control image: " + asset)
		}
	}
	sprite := get("tabler-icons.svg", 200, "image/svg+xml")
	if bytes.Count(sprite, []byte("<symbol ")) != 10 || !bytes.Contains(sprite, []byte(`id="devices"`)) {
		t.Fatal("unexpected navigation sprite")
	}
	for _, name := range []string{"Tabler-Core", "Tabler-Icons", "Bootstrap"} {
		get("licenses/"+name+".txt", 200, "text/plain; charset=utf-8")
	}
	for _, name := range []string{"", "controls/", "licenses/", "tabler-manifest.json", "tabler-1.7.5.min.css.map", "missing.svg", "admin.html"} {
		get(name, 404, "")
	}
	get("../admin.js", 400, "")
}
