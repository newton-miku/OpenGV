package account

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func moderationStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d", w.Code, want)
	}
}

func moderationClock(s *Server) func(time.Duration) {
	var shift atomic.Int64
	start := s.now().UTC().Truncate(time.Second)
	s.now = func() time.Time { return start.Add(time.Duration(shift.Load())) }
	return func(by time.Duration) { shift.Add(int64(by)) }
}

func moderationRequest(s *Server, method, path, token, body string) *httptest.ResponseRecorder {
	return profileTestRequest(s, method, path, token, body, "192.0.2.10:32100")
}

func TestRiskBrokerRules(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	advance := moderationClock(s)
	for _, name := range []string{"alice", "bob"} {
		if err := s.AddUser(name, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	c := newTestClient(t, s)
	ctx := t.Context()
	install := NewSecret()
	alice := testLogin(t, c, "alice", install, "Alice PC")
	bob := testLogin(t, c, "bob", NewSecret(), "Bob PC")
	moderationStatus(t, moderationRequest(s, "GET", adminRiskRulesPath, alice.Token, ""), 401)
	moderationStatus(t, moderationRequest(s, "POST", adminRiskRulesPath, "", `{"kind":"account","value":"alice"}`), 401)
	moderationStatus(t, moderationRequest(s, "POST", adminRiskRulesPath, admin, `{"kind":"device","value":"123"}`), 400)
	create := func(body string) riskRule {
		t.Helper()
		w := moderationRequest(s, "POST", adminRiskRulesPath, admin, body)
		moderationStatus(t, w, 201)
		var row riskRule
		if json.Unmarshal(w.Body.Bytes(), &row) != nil || !validRiskID(row.ID) {
			t.Fatal("invalid created rule")
		}
		return row
	}
	remove := func(row riskRule) {
		t.Helper()
		moderationStatus(t, moderationRequest(s, "DELETE", adminRiskRulesPath+"/"+row.ID, admin, ""), 204)
	}
	blocked := func(w *httptest.ResponseRecorder) {
		t.Helper()
		moderationStatus(t, w, 403)
		if w.Header().Get(riskPolicyHeader) != "blocked" || w.Body.Len() != 0 {
			t.Fatal("denial must be generic")
		}
	}
	if err := c.SetDesktopReceiver(ctx, alice.Token, DesktopAsk); err != nil {
		t.Fatal(err)
	}
	row := create(`{"kind":"account","value":" Alice ","reason":"fixture note"}`)
	if row.Value != "alice" {
		t.Fatal("account rule not normalized")
	}
	moderationStatus(t, moderationRequest(s, "POST", adminRiskRulesPath, admin, `{"kind":"account","value":"alice"}`), 409)
	blocked(moderationRequest(s, "GET", "/v1/devices", alice.Token, ""))
	if _, err := c.Login(ctx, LoginRequest{"alice", accountTestPassword, install, "Alice PC"}); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("blocked login: %v", err)
	}
	if _, err := c.Devices(ctx, bob.Token); err != nil {
		t.Fatal(err)
	}
	moderationStatus(t, moderationRequest(s, "GET", announcementPath, "", ""), 200)
	remove(row)
	if _, err := c.Devices(ctx, alice.Token); err != nil {
		t.Fatal("lifting a rule should preserve the login", err)
	}
	s.mu.RLock()
	for en, key := range s.byDevice {
		if en.username == "alice" && s.sessions[key].desktopMode != DesktopOff {
			t.Error("lifting a rule silently restored receiving")
		}
	}
	s.mu.RUnlock()
	row = create(`{"kind":"device","value":"` + alice.Snapshot.DeviceID + `"}`)
	blocked(moderationRequest(s, "GET", "/v1/devices", alice.Token, ""))
	if _, err := c.Devices(ctx, bob.Token); err != nil {
		t.Fatal(err)
	}
	remove(row)
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	guestKey := newTestViewKey(t)
	guest, err := c.OpenGuestDesktopReceiver(ctx, guestKey)
	if err != nil {
		t.Fatal(err)
	}
	row = create(`{"kind":"device","value":"` + guest.DeviceID + `"}`)
	if _, err := c.OpenGuestDesktopReceiver(ctx, guestKey); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("guest ID rule: %v", err)
	}
	moderationStatus(t, moderationRequest(s, "PUT", guestReceiverPath, guest.Token, ""), 401)
	remove(row)
	reopened, err := c.OpenGuestDesktopReceiver(ctx, guestKey)
	if err != nil || reopened.DeviceID != guest.DeviceID {
		t.Fatal("guest binding was lost", err)
	}
	end := s.now().Add(time.Minute)
	row = create(`{"kind":"ip","value":"192.0.2.93/24","expiresAt":"` + end.Format(time.RFC3339) + `"}`)
	if row.Value != "192.0.2.0/24" {
		t.Fatal("CIDR not normalized")
	}
	blocked(moderationRequest(s, "GET", "/v1/devices", bob.Token, ""))
	blocked(moderationRequest(s, "PUT", desktopInvitations+"/pending/presence", bob.Token, ""))
	moderationStatus(t, profileTestRequest(s, "GET", "/v1/devices", bob.Token, "", "198.51.100.24:32100"), 200)
	advance(time.Minute)
	moderationStatus(t, moderationRequest(s, "GET", "/v1/devices", bob.Token, ""), 200)
	var got riskList
	w := moderationRequest(s, "GET", adminRiskRulesPath, admin, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Rules) != 1 || got.Rules[0].ID != row.ID {
		t.Fatal("expired rule disappeared from the admin list")
	}
	restored, err := openRiskRuleStore(s.risk.path)
	if err != nil || len(restored.rules) != 1 || restored.rules[0].prefix.String() != row.Value {
		t.Fatal("rule did not persist with compiled address", err)
	}
	remove(row)
}

func TestAnnouncementLifecycleAndAnonymousFeed(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	advance := moderationClock(s)
	c := newTestClient(t, s)
	fetch := func(tag string) AnnouncementFeed {
		t.Helper()
		f, err := c.FetchAnnouncements(t.Context(), tag)
		if err != nil || f.ETag == "" || f.ServerTime.IsZero() {
			t.Fatal("public feed", err)
		}
		return f
	}
	write := func(method, path, body string, code int) Announcement {
		t.Helper()
		w := moderationRequest(s, method, path, admin, body)
		moderationStatus(t, w, code)
		var out Announcement
		if code < 300 && code != 204 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal("bad announcement response")
		}
		return out
	}
	moderationStatus(t, moderationRequest(s, "GET", adminAnnouncementPath, "", ""), 401)
	moderationStatus(t, moderationRequest(s, "POST", announcementPath, "", `{"read":true}`), 405)
	moderationStatus(t, moderationRequest(s, "GET", announcementPath+"?deviceId=123456789", "", ""), 400)
	initial := fetch("")
	if len(initial.Announcements) != 0 || !fetch(initial.ETag).NotModified {
		t.Fatal("empty feed conditional GET")
	}
	write("POST", adminAnnouncementPath, `{"title":"Title","body":"Text","read":true}`, 400)
	end := s.now().Add(time.Minute)
	n := write("POST", adminAnnouncementPath, `{"title":"Maintenance","body":"第一行\n第二行 <example>","expiresAt":"`+end.Format(time.RFC3339)+`"}`, 201)
	if n.Version != 1 || n.ExpiresAt == nil || !n.ExpiresAt.Equal(end) {
		t.Fatal("wrong first version or expiry")
	}
	path := adminAnnouncementPath + "/" + n.ID
	f := fetch(initial.ETag)
	if f.NotModified || len(f.Announcements) != 1 || f.Announcements[0].Body != "第一行\n第二行 <example>" || !fetch(f.ETag).NotModified {
		t.Fatal("published payload or validator changed")
	}
	advance(time.Second)
	revised := write("PUT", path, `{"title":"Updated","body":"Text","version":1,"expiresAt":"`+end.Format(time.RFC3339)+`"}`, 200)
	if revised.Version != 2 || revised.ID != n.ID || !revised.PublishedAt.Equal(n.PublishedAt) {
		t.Fatal("wrong edit metadata")
	}
	write("PUT", path, `{"title":"Stale","body":"Text","version":1}`, 409)
	write("DELETE", path+"?version=1", "", 409)
	updated := fetch(f.ETag)
	if updated.NotModified || len(updated.Announcements) != 1 || updated.Announcements[0].Version != 2 {
		t.Fatal("edit was not visible")
	}
	restored, err := openAnnouncementStore(s.notices.path)
	if err != nil || len(restored.all().Announcements) != 1 || restored.public(s.now()).etag != updated.ETag {
		t.Fatal("announcement did not persist", err)
	}
	advance(59 * time.Second)
	expired := fetch(updated.ETag)
	if expired.NotModified || len(expired.Announcements) != 0 {
		t.Fatal("expiry boundary did not change feed")
	}
	if len(s.notices.all().Announcements) != 1 {
		t.Fatal("public expiry should not alter admin history")
	}
	permanent := write("POST", adminAnnouncementPath, `{"title":"Permanent","body":"Text","expiresAt":null}`, 201)
	live := fetch(expired.ETag)
	if len(live.Announcements) != 1 || live.Announcements[0].ID != permanent.ID || strings.Contains(live.ETag, permanent.ID) {
		t.Fatal("unexpected permanent feed")
	}
	write("DELETE", adminAnnouncementPath+"/"+permanent.ID+"?version="+strconv.FormatUint(permanent.Version, 10), "", 204)
	if got := fetch(live.ETag); got.NotModified || len(got.Announcements) != 0 {
		t.Fatal("withdrawal not reflected")
	}
}

func TestAnnouncementClientUsesPublicConditionalGET(t *testing.T) {
	var calls atomic.Int32
	old := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != announcementPath || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("If-None-Match") != `"current"` || r.ContentLength != 0 {
			t.Error("unexpected announcement request")
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer old.Close()
	c, err := NewClient(old.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = old.Client().Transport
	if _, err := c.FetchAnnouncements(t.Context(), `"current"`); !errors.Is(err, ErrAnnouncementsUnavailable) || calls.Load() != 1 {
		t.Fatal("old service did not stop at a single public request", err)
	}
}
