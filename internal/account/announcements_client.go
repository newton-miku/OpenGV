package account

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

var ErrAnnouncementsUnavailable = errors.New("此服务版本尚未提供公告")

type AnnouncementFeed struct {
	Announcements []Announcement
	ETag          string
	ServerTime    time.Time
	NotModified   bool
}

func validNoticeETag(tag string) bool {
	if len(tag) < 2 || len(tag) > 96 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for _, b := range []byte(tag[1 : len(tag)-1]) {
		if b < 0x21 || b > 0x7e || b == '"' || b == ',' {
			return false
		}
	}
	return true
}

// FetchAnnouncements makes a single public, conditional GET. No credential,
// installation ID, local read marker or per-item request leaves the device.
func (c *Client) FetchAnnouncements(ctx context.Context, etag string) (AnnouncementFeed, error) {
	var out AnnouncementFeed
	if etag != "" && !validNoticeETag(etag) {
		return out, ErrService
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+announcementPath, nil)
	if err != nil {
		return out, ErrService
	}
	r.Header.Set("Accept", "application/json")
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	resp, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, ErrService
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return out, ErrAnnouncementsUnavailable
	case http.StatusNotModified, http.StatusOK:
	default:
		return out, ErrService
	}
	serverTime, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return out, ErrService
	}
	tag := resp.Header.Get("ETag")
	if !validNoticeETag(tag) {
		return out, ErrService
	}
	out.ETag = tag
	out.ServerTime = serverTime.UTC()
	if resp.StatusCode == http.StatusNotModified {
		if etag == "" || etag != tag {
			return AnnouncementFeed{}, ErrService
		}
		out.NotModified = true
		return out, nil
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(media, "application/json") || resp.ContentLength > announcementWireLimit {
		return AnnouncementFeed{}, ErrService
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, announcementWireLimit+1))
	if err != nil {
		if ctx.Err() != nil {
			return AnnouncementFeed{}, ctx.Err()
		}
		return AnnouncementFeed{}, ErrService
	}
	var list announcementList
	if len(b) > announcementWireLimit || !decodeNoticeJSON(b, &list) || list.Announcements == nil || len(list.Announcements) > announcementLimit {
		return AnnouncementFeed{}, ErrService
	}
	seen := make(map[string]bool, len(list.Announcements))
	out.Announcements = make([]Announcement, 0, len(list.Announcements))
	for _, n := range list.Announcements {
		if !n.valid() || seen[n.ID] {
			return AnnouncementFeed{}, ErrService
		}
		seen[n.ID] = true
		if noticeActive(n, out.ServerTime) {
			out.Announcements = append(out.Announcements, n)
		}
	}
	sortNotices(out.Announcements)
	return out, nil
}
