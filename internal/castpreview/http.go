package castpreview

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxBodyBytes   = 128 << 10
	maxNameRunes   = 64
	maxBearerBytes = 1024
)

type endpoint struct {
	method string
	key    credential
	fields []string
}

// OwnerAPI accepts only the full /api/owner/... paths, never viewer credentials.
func (s *Service) OwnerAPI() http.Handler {
	return s.handler(map[string]endpoint{
		"/api/owner/state":  {http.MethodGet, ownerKey, nil},
		"/api/owner/invite": {http.MethodPost, ownerKey, nil},
		"/api/owner/answer": {http.MethodPost, ownerKey, []string{"round", "sdp"}},
		"/api/owner/stop":   {http.MethodPost, ownerKey, []string{"round"}},
	})
}

// ViewerAPI exchanges an invite for one lease; only the lease can poll or stop.
func (s *Service) ViewerAPI() http.Handler {
	return s.handler(map[string]endpoint{
		"/api/view/join":  {http.MethodPost, inviteKey, []string{"name", "sdp"}},
		"/api/view/state": {http.MethodGet, leaseKey, nil},
		"/api/view/stop":  {http.MethodPost, leaseKey, []string{"round"}},
	})
}

func reply(w http.ResponseWriter, status int, value any) {
	if value == nil {
		value = map[string]string{"error": http.StatusText(status)}
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Service) handler(routes map[string]endpoint) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		path := r.URL.EscapedPath()
		e, ok := routes[path]
		if !ok {
			reply(w, http.StatusNotFound, nil)
			return
		}
		if r.Method != e.method {
			h.Set("Allow", e.method)
			reply(w, http.StatusMethodNotAllowed, nil)
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			reply(w, http.StatusBadRequest, nil)
			return
		}
		if !sameOrigin(r) {
			reply(w, http.StatusForbidden, nil)
			return
		}
		token := bearer(r)
		if token == "" || (e.key != ownerKey && !validTicket(token)) {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		key := sha256.Sum256([]byte(token))
		var body map[string]string
		if r.Method == http.MethodPost {
			// Reject bad tickets before doing bounded JSON/SDP work. apply rechecks them.
			if !s.authorized(e.key, key) {
				reply(w, http.StatusForbidden, nil)
				return
			}
			if !jsonMediaType(r) {
				reply(w, http.StatusUnsupportedMediaType, nil)
				return
			}
			var status int
			body, status = object(w, r, e.fields)
			if status != http.StatusOK {
				reply(w, status, nil)
				return
			}
			if value, present := body["name"]; present {
				name := strings.TrimSpace(value)
				if name == "" || utf8.RuneCountInString(value) > maxNameRunes || strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
					reply(w, http.StatusBadRequest, nil)
					return
				}
				body["name"] = name
			}
			if value, present := body["round"]; present && (value == "" || len(value) > 128) {
				reply(w, http.StatusBadRequest, nil)
				return
			}
			if value, present := body["sdp"]; present {
				direction := "sendonly"
				if e.key == inviteKey {
					direction = "recvonly"
				}
				if !videoSDP(value, direction) {
					reply(w, http.StatusBadRequest, nil)
					return
				}
			}
		} else if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			reply(w, http.StatusBadRequest, nil)
			return
		}
		value, status := s.apply(path, e.key, key, body)
		reply(w, status, value)
	})
}

// Do not infer origins from proxy headers. A same-origin GET fetch commonly omits
// Origin; browser POSTs must positively identify the origin of this listener.
func sameOrigin(r *http.Request) bool {
	site := r.Header.Values("Sec-Fetch-Site")
	if len(site) > 0 && (len(site) != 1 || site[0] != "same-origin") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return r.Method == http.MethodGet
	}
	if len(origins) != 1 || r.Host == "" {
		return false
	}
	scheme, port := "http://", ":80"
	if r.TLS != nil {
		scheme, port = "https://", ":443"
	}
	// Browsers omit the default port when serializing an origin.
	origin, host := origins[0], r.Host
	if strings.EqualFold(origin, scheme+host) {
		return true
	}
	if bare := strings.TrimSuffix(host, port); bare != host {
		return strings.EqualFold(origin, scheme+bare)
	}
	if !strings.Contains(host, ":") || strings.HasSuffix(host, "]") {
		return strings.EqualFold(origin, scheme+host+port)
	}
	return false
}

func bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	token = strings.TrimLeft(token, " ")
	if len(token) == 0 || len(token) > maxBearerBytes {
		return ""
	}
	for i := range len(token) {
		if c := token[i]; c <= 0x20 || c >= 0x7f || c == ',' {
			return ""
		}
	}
	return token
}

func jsonMediaType(r *http.Request) bool {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 || len(r.Header.Values("Content-Encoding")) != 0 {
		return false
	}
	mt, params, err := mime.ParseMediaType(values[0])
	if err != nil || mt != "application/json" {
		return false
	}
	return len(params) == 0 || (len(params) == 1 && strings.EqualFold(params["charset"], "utf-8"))
}

// All POSTs, including the empty invite request, take exactly one UTF-8 JSON
// object. Check the exact case and uniqueness of keys; values must be strings.
func object(w http.ResponseWriter, r *http.Request, fields []string) (map[string]string, int) {
	if r.ContentLength > maxBodyBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	reader := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	if !utf8.Valid(data) {
		return nil, http.StatusBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') {
		return nil, http.StatusBadRequest
	}
	out := make(map[string]string, len(fields))
	for dec.More() {
		k, err := dec.Token()
		field, ok := k.(string)
		if err != nil || !ok || !slices.Contains(fields, field) {
			return nil, http.StatusBadRequest
		}
		if _, duplicate := out[field]; duplicate {
			return nil, http.StatusBadRequest
		}
		v, err := dec.Token()
		value, ok := v.(string)
		if err != nil || !ok {
			return nil, http.StatusBadRequest
		}
		out[field] = value
	}
	t, err = dec.Token()
	if err != nil || t != json.Delim('}') || len(out) != len(fields) {
		return nil, http.StatusBadRequest
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, http.StatusBadRequest
	}
	return out, http.StatusOK
}
