package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (s *Server) registerAnnouncements(dir string, origin *http.CrossOriginProtection) error {
	store, err := openAnnouncementStore(filepath.Join(dir, announcementFileName))
	if err != nil {
		return err
	}
	s.notices = store
	s.mux.HandleFunc("GET "+announcementPath, s.publicAnnouncements)
	s.mux.Handle("GET "+adminAnnouncementPath, s.withAdminAuth(http.HandlerFunc(s.adminAnnouncements)))
	for _, rt := range []string{"POST " + adminAnnouncementPath, "PUT " + adminAnnouncementPath + "/{id}", "DELETE " + adminAnnouncementPath + "/{id}"} {
		s.mux.Handle(rt, s.withAdminAuth(origin.Handler(http.HandlerFunc(s.mutateAnnouncement))))
	}
	return nil
}
func noticeNotModified(headers []string, etag string) bool {
	for _, line := range headers {
		for _, tag := range strings.Split(line, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
				return true
			}
		}
	}
	return false
}
func (s *Server) publicAnnouncements(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != announcementPath {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	now := s.now().UTC()
	v := s.notices.public(now)
	w.Header().Set("Date", now.Format(http.TimeFormat))
	w.Header().Set("ETag", v.etag)
	w.Header().Set("Cache-Control", "private, no-cache, must-revalidate")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if noticeNotModified(r.Header.Values("If-None-Match"), v.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = w.Write(v.body)
	}
}
func (s *Server) adminAnnouncements(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != adminAnnouncementPath {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeJSON(w, s.notices.all())
}

// Parse a unique, case-sensitive allowlist. Metadata and read receipts are not accepted.
func readNoticeInput(w http.ResponseWriter, r *http.Request, edit bool) (in announcementInput, ok bool) {
	if m, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || m != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > announcementInputLimit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, announcementInputLimit+1))
	if len(b) > announcementInputLimit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || !utf8.Valid(b) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	invalid := func() (announcementInput, bool) {
		w.WriteHeader(http.StatusBadRequest)
		return announcementInput{}, false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return invalid()
	}
	seen := make(map[string]bool, 4)
	for d.More() {
		k, err := d.Token()
		key, is := k.(string)
		if err != nil || !is || seen[key] {
			return invalid()
		}
		seen[key] = true
		var val json.RawMessage
		if d.Decode(&val) != nil {
			return invalid()
		}
		if key != "expiresAt" && bytes.Equal(val, []byte("null")) {
			return invalid()
		}
		var dst any
		switch key {
		case "title":
			dst = &in.Title
		case "body":
			dst = &in.Body
		case "expiresAt":
			dst = &in.ExpiresAt
		case "version":
			if !edit {
				return invalid()
			}
			dst = &in.Version
		default:
			return invalid()
		}
		if json.Unmarshal(val, dst) != nil {
			return invalid()
		}
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') || d.Decode(new(json.RawMessage)) != io.EOF || !seen["title"] || !seen["body"] || (edit && in.Version == 0) {
		return invalid()
	}
	return in, true
}
func noticeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, errNoticeInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, errNoticeMissing):
		status = http.StatusNotFound
	case errors.Is(err, errNoticeStale):
		status = http.StatusConflict
	case errors.Is(err, errNoticeFull):
		status = http.StatusUnprocessableEntity
	}
	w.WriteHeader(status)
}
func (s *Server) mutateAnnouncement(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := adminAnnouncementPath
	if r.Method != http.MethodPost {
		if !validAnnouncementID(id) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		path += "/" + id
	}
	if r.URL.EscapedPath() != path {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodDelete {
		raw, ok := strings.CutPrefix(r.URL.RawQuery, "version=")
		ver, err := strconv.ParseUint(raw, 10, 64)
		if !ok || err != nil || ver == 0 || strconv.FormatUint(ver, 10) != raw {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err = s.notices.remove(id, ver); err != nil {
			noticeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	in, ok := readNoticeInput(w, r, r.Method == http.MethodPut)
	if !ok {
		return
	}
	// The body may have arrived slowly; do not commit on a since-revoked admin session.
	if !s.requireAdmin(w, r) {
		return
	}
	n, err := s.notices.write(id, in, s.now())
	if err != nil {
		noticeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(n)
}
