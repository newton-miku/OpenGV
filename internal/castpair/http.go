package castpair

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxSignalBody = 256 << 10

func responseHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}
func fail(w http.ResponseWriter, status int) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
}

func headerOne(h http.Header, name string) (string, bool) {
	v := h.Values(name)
	if len(v) != 1 || v[0] == "" {
		return "", false
	}
	return v[0], true
}

func bearerChars(token string) bool {
	if len(token) == 0 || len(token) > 256 {
		return false
	}
	for _, c := range []byte(token) {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func bearer(r *http.Request) (string, bool) {
	v, ok := headerOne(r.Header, "Authorization")
	scheme, token, split := strings.Cut(v, " ")
	return token, ok && split && strings.EqualFold(scheme, "Bearer") && bearerChars(token)
}

func loopbackHost(host string) bool {
	if len(host) == 0 || len(host) > 128 {
		return false
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name = host
		if name == "[::1]" {
			name = "::1"
		} else if strings.Contains(name, ":") {
			return false
		}
	} else {
		n, err := strconv.ParseUint(port, 10, 16)
		if n == 0 || err != nil || strconv.FormatUint(n, 10) != port {
			return false
		}
	}
	if name == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(name)
	return err == nil && a.Zone() == "" && a.IsLoopback()
}

// A loopback peer and literal local Host prevent DNS rebinding. Browser writes
// require the actual origin; an absent Origin is normal only on same-origin GET.
func localRequest(r *http.Request) bool {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !from.Addr().Unmap().IsLoopback() || !loopbackHost(r.Host) {
		return false
	}
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 && (len(sites) != 1 || sites[0] != "same-origin") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return r.Method == http.MethodGet
	}
	if len(origins) != 1 {
		return false
	}
	scheme, defaultPort := "http", ":80"
	if r.TLS != nil {
		scheme, defaultPort = "https", ":443"
	}
	host := strings.TrimSuffix(r.Host, defaultPort)
	return origins[0] == scheme+"://"+host || origins[0] == scheme+"://"+r.Host
}

func cleanTarget(r *http.Request) bool {
	u := r.URL
	return u != nil && !u.IsAbs() && u.Opaque == "" && u.Host == "" && u.User == nil && u.RawPath == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && (r.RequestURI == "" || r.RequestURI == u.Path)
}

func isJSON(h http.Header) bool {
	v, ok := headerOne(h, "Content-Type")
	if !ok || len(v) > 128 || len(h.Values("Content-Encoding")) != 0 {
		return false
	}
	typ, params, err := mime.ParseMediaType(v)
	if err != nil || typ != "application/json" {
		return false
	}
	return len(params) == 0 || len(params) == 1 && strings.EqualFold(params["charset"], "utf-8")
}

// Only protocol objects with the expected, distinct keys and string/bool values
// are accepted. Reject duplicate keys and trailing values instead of guessing.
func object(data []byte, allowed ...string) (map[string]any, bool) {
	if !utf8.Valid(data) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, false
	}
	m := make(map[string]any, len(allowed))
	for d.More() {
		t, e = d.Token()
		k, ok := t.(string)
		if e != nil || !ok {
			return nil, false
		}
		if _, ok = m[k]; ok {
			return nil, false
		}
		declared := false
		for _, a := range allowed {
			if k == a {
				declared = true
				break
			}
		}
		if !declared {
			return nil, false
		}
		t, e = d.Token()
		if e != nil {
			return nil, false
		}
		switch t.(type) {
		case string, bool:
			m[k] = t
		default:
			return nil, false
		}
	}
	if t, e = d.Token(); e != nil || t != json.Delim('}') {
		return nil, false
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, false
	}
	return m, true
}

func bounded(r io.Reader, n int64) ([]byte, bool) {
	b, e := io.ReadAll(io.LimitReader(r, n+1))
	return b, e == nil && int64(len(b)) <= n
}

func body(w http.ResponseWriter, r *http.Request, n int64, keys ...string) ([]byte, map[string]any, int) {
	if !isJSON(r.Header) {
		return nil, nil, http.StatusUnsupportedMediaType
	}
	if r.ContentLength > n {
		return nil, nil, http.StatusRequestEntityTooLarge
	}
	if r.Body == nil {
		return nil, nil, http.StatusBadRequest
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer rc.SetReadDeadline(time.Time{})
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, n))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			return nil, nil, http.StatusRequestEntityTooLarge
		}
		return nil, nil, http.StatusBadRequest
	}
	m, ok := object(b, keys...)
	if !ok || len(m) != len(keys) {
		return nil, nil, http.StatusBadRequest
	}
	for _, k := range keys {
		if _, ok := m[k].(string); !ok {
			return nil, nil, http.StatusBadRequest
		}
	}
	return b, m, http.StatusOK
}

func route(w http.ResponseWriter, r *http.Request, method string) bool {
	responseHeaders(w)
	if !cleanTarget(r) || method == "" {
		fail(w, http.StatusNotFound)
		return false
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		fail(w, http.StatusMethodNotAllowed)
		return false
	}
	if !localRequest(r) {
		fail(w, http.StatusForbidden)
		return false
	}
	if method == http.MethodGet && (r.ContentLength != 0 || len(r.TransferEncoding) != 0) {
		fail(w, http.StatusBadRequest)
		return false
	}
	return true
}
