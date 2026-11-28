package account

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	announcementPath       = "/v1/announcements"
	adminAnnouncementPath  = "/v1/admin/announcements"
	announcementFileName   = "announcements.json"
	announcementLimit      = 128
	announcementWireLimit  = 2 << 20
	announcementInputLimit = 32 << 10
)

// Announcement is public, immutable for a given (ID, Version), and plain text.
// Read receipts or device/account identifiers are deliberately absent.
type Announcement struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	PublishedAt time.Time  `json:"publishedAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	Version     uint64     `json:"version"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
}
type announcementList struct {
	Announcements []Announcement `json:"announcements"`
}
type announcementDisk struct {
	Schema        int            `json:"schema"`
	Announcements []Announcement `json:"announcements"`
}
type announcementInput struct {
	Title, Body string
	ExpiresAt   *time.Time
	Version     uint64
}
type announcementView struct {
	etag      string
	body      []byte
	at, until time.Time
}
type announcementStore struct {
	mu   sync.RWMutex
	path string
	rows []Announcement // published snapshots and their pointer fields are immutable
	view announcementView
}

var (
	errNoticeInvalid = errors.New("invalid announcement")
	errNoticeFull    = errors.New("announcement capacity reached")
	errNoticeMissing = errors.New("announcement not found")
	errNoticeStale   = errors.New("announcement version changed")
)

func validAnnouncementID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func noticeText(s string, limit int, multiline bool) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	if multiline {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	}
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > limit {
		return "", false
	}
	for _, c := range s {
		if (unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\t'))) || unicode.Is(unicode.Bidi_Control, c) || (!multiline && (c == '\u2028' || c == '\u2029')) {
			return "", false
		}
	}
	return s, true
}
func (n Announcement) valid() bool {
	t, ok1 := noticeText(n.Title, 96, false)
	b, ok2 := noticeText(n.Body, 2048, true)
	return ok1 && ok2 && t == n.Title && b == n.Body && validAnnouncementID(n.ID) && n.Version > 0 && !n.PublishedAt.IsZero() && !n.UpdatedAt.Before(n.PublishedAt) && (n.ExpiresAt == nil || n.ExpiresAt.After(n.UpdatedAt))
}
func noticeActive(n Announcement, now time.Time) bool {
	return n.ExpiresAt == nil || now.Before(*n.ExpiresAt)
}
func sortNotices(rows []Announcement) {
	slices.SortFunc(rows, func(a, b Announcement) int {
		if c := b.PublishedAt.Compare(a.PublishedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}
func decodeNoticeJSON(b []byte, out any) bool {
	if !utf8.Valid(b) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(json.RawMessage)) == io.EOF
}
func openAnnouncementStore(path string) (*announcementStore, error) {
	s := &announcementStore{path: path, rows: []Announcement{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, announcementWireLimit+1))
	if err != nil {
		return nil, err
	}
	var d announcementDisk
	if len(b) > announcementWireLimit || !decodeNoticeJSON(b, &d) || d.Schema != 1 || d.Announcements == nil || len(d.Announcements) > announcementLimit {
		return nil, errNoticeInvalid
	}
	seen := make(map[string]bool, len(d.Announcements))
	for _, n := range d.Announcements {
		if !n.valid() || seen[n.ID] {
			return nil, errNoticeInvalid
		}
		seen[n.ID] = true
	}
	sortNotices(d.Announcements)
	s.rows = d.Announcements
	return s, nil
}
func (s *announcementStore) commitLocked(rows []Announcement) error {
	sortNotices(rows)
	b, err := json.Marshal(announcementDisk{1, rows})
	if err != nil {
		return err
	}
	if len(b) > announcementWireLimit {
		return errNoticeFull
	}
	if err = writePrivateFile(s.path, b, ".announcements-*.tmp"); err != nil {
		return err
	}
	s.rows = rows
	s.view = announcementView{}
	return nil
}
func (s *announcementStore) write(id string, in announcementInput, now time.Time) (Announcement, error) {
	var n Announcement
	t, ok := noticeText(in.Title, 96, false)
	if !ok {
		return n, errNoticeInvalid
	}
	b, ok := noticeText(in.Body, 2048, true)
	if !ok {
		return n, errNoticeInvalid
	}
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	idIndex := func(x string) int { return slices.IndexFunc(s.rows, func(a Announcement) bool { return a.ID == x }) }
	ix := -1
	if id == "" {
		if in.Version != 0 {
			return n, errNoticeInvalid
		}
		if len(s.rows) >= announcementLimit {
			return n, errNoticeFull
		}
		for {
			var raw [16]byte
			rand.Read(raw[:])
			id = hex.EncodeToString(raw[:])
			if idIndex(id) < 0 {
				break
			}
		}
		n = Announcement{ID: id, Version: 1, PublishedAt: now, UpdatedAt: now}
	} else {
		ix = idIndex(id)
		if ix < 0 {
			return n, errNoticeMissing
		}
		prev := s.rows[ix]
		if in.Version != prev.Version || prev.Version == ^uint64(0) {
			return n, errNoticeStale
		}
		n = prev
		n.Version++
		if now.After(n.UpdatedAt) {
			n.UpdatedAt = now
		}
	}
	n.Title = t
	n.Body = b
	n.ExpiresAt = nil
	if in.ExpiresAt != nil {
		end := in.ExpiresAt.UTC()
		if !end.After(now) || !end.After(n.UpdatedAt) {
			return Announcement{}, errNoticeInvalid
		}
		n.ExpiresAt = &end
	}
	rows := slices.Clone(s.rows)
	if ix < 0 {
		rows = append(rows, n)
	} else {
		rows[ix] = n
	}
	if err := s.commitLocked(rows); err != nil {
		return Announcement{}, err
	}
	return n, nil
}
func (s *announcementStore) remove(id string, version uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ix := slices.IndexFunc(s.rows, func(n Announcement) bool { return n.ID == id })
	if ix < 0 {
		return errNoticeMissing
	}
	if s.rows[ix].Version != version {
		return errNoticeStale
	}
	return s.commitLocked(slices.Delete(slices.Clone(s.rows), ix, ix+1))
}
func (s *announcementStore) all() announcementList {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return announcementList{s.rows}
}
func (v announcementView) current(now time.Time) bool {
	return v.body != nil && !now.Before(v.at) && (v.until.IsZero() || now.Before(v.until))
}

// One response/ETag per active set, shared by all devices. Expiry invalidates it
// on the boundary even without a publish, a timer or any write to disk.
func (s *announcementStore) public(now time.Time) announcementView {
	s.mu.RLock()
	v := s.view
	s.mu.RUnlock()
	if v.current(now) {
		return v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.view.current(now) {
		return s.view
	}
	rows := make([]Announcement, 0, len(s.rows))
	var end time.Time
	for _, n := range s.rows {
		if !noticeActive(n, now) {
			continue
		}
		rows = append(rows, n)
		if n.ExpiresAt != nil && (end.IsZero() || n.ExpiresAt.Before(end)) {
			end = *n.ExpiresAt
		}
	}
	b, err := json.Marshal(announcementList{rows})
	if err != nil {
		panic("invalid in-memory announcement time")
	}
	h := sha256.Sum256(b)
	v = announcementView{etag: "\"ann-" + hex.EncodeToString(h[:]) + "\"", body: b, at: now, until: end}
	s.view = v
	return v
}
