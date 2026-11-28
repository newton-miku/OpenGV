package account

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newAdminActivityTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.now = func() time.Time { return time.Unix(1700000000, 0) }
	s.daily = admissionDaily{}
	s.daily.start(s.now())
	const password = "test-only admin password"
	if err := s.ConfigureAdmin("admin", password, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	body := strings.NewReader(`{"username":"admin","password":"` + password + `"}`)
	r := httptest.NewRequest(http.MethodPost, "/v1/admin/login", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var login AdminLoginResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &login) != nil || login.Token == "" {
		t.Fatalf("test administrator login: status %d", w.Code)
	}
	return s, login.Token
}

func getAdminActivity(s *Server, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/v1/admin/activity", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// Compare the complete JSON tree: an extra field (including a secret), a null
// list, an incorrect value or a change in row order all fail this check.
func checkAdminActivity(t *testing.T, s *Server, token, wantJSON string) {
	t.Helper()
	w := getAdminActivity(s, token)
	if w.Code != http.StatusOK {
		t.Fatalf("GET activity: status %d", w.Code)
	}
	var got, want any
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("activity mismatch:\ngot  %s\nwant %s", w.Body.String(), wantJSON)
	}
}

func TestAdminActivityAuthorizationAndEmptyArrays(t *testing.T) {
	s, token := newAdminActivityTestServer(t)
	deviceToken := NewSecret()
	s.sessions[sha256.Sum256([]byte(deviceToken))] = activeSession{expires: s.now().Add(time.Hour)}
	for _, bad := range []string{"", deviceToken} { // Even a live device session is not an administrator.
		if w := getAdminActivity(s, bad); w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
			t.Fatalf("unprivileged GET activity: status %d, body %q", w.Code, w.Body.String())
		}
	}
	checkAdminActivity(t, s, token, `{"sampledAt":"2023-11-14T22:13:20Z","controllerAdmissions":{"timezone":"UTC+08:00","startedAt":"2023-11-14T22:13:20Z","today":{"date":"2023-11-15","count":0,"partial":true,"capped":false},"yesterday":{"date":"2023-11-14","count":null,"partial":false,"capped":false}},"devices":[],"sessions":[],"onlineDevices":0,"activeRemoteSessions":0}`)
}

// A slow client must not block heartbeat and lease updates while the snapshot
// is being written. There are no competing readers or writers in this fixture.
type adminActivityWriterProbe struct {
	http.ResponseWriter
	check func()
}

func (w adminActivityWriterProbe) Write(p []byte) (int, error) {
	w.check()
	return w.ResponseWriter.Write(p)
}

func TestAdminActivityReleasesLockBeforeWriting(t *testing.T) {
	s, token := newAdminActivityTestServer(t)
	r := httptest.NewRequest(http.MethodGet, "/v1/admin/activity", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	w := adminActivityWriterProbe{recorder, func() {
		if !s.mu.TryLock() {
			t.Fatal("server lock still held while writing activity JSON")
		}
		s.mu.Unlock()
	}}
	s.ServeHTTP(w, r)
	if recorder.Code != http.StatusOK || recorder.Body.Len() == 0 {
		t.Fatal("expected a snapshot written to the response")
	}
}

func TestAdminActivityDevicePresenceAndDesktopSignals(t *testing.T) {
	s, token := newAdminActivityTestServer(t)
	now := s.now()
	later, leaseEnd := now.Add(time.Hour), now.Add(viewReceiverTTL)
	type endpoint struct {
		id  string
		key tokenHash
	}
	device := func(id, name, account string, slot byte, seen, expires time.Time) endpoint {
		e := endpoint{id, tokenHash{slot}}
		en := enrollment{account, "private-installation-" + id}
		u := s.data.Users[account]
		if u.Devices == nil {
			u.Devices = make(map[string]storedDevice)
		}
		record := storedDevice{ID: id, Name: name}
		if name == "Control" {
			record.LastLogin = now.Unix() - 3600 // known login remains visible apart from heartbeat
		} else if name == "Stale" {
			record.LastLogin = now.Unix() + 60 // do not report an impossible future login
		}
		u.Devices[en.installation] = record
		s.data.Users[account] = u
		if slot != 0 {
			s.byDevice[en] = e.key
			s.sessions[e.key] = activeSession{device: en, seen: seen, expires: expires,
				desktopMode: DesktopAsk, desktopUntil: seen.Add(viewReceiverTTL)}
		}
		return e
	}
	a := device("400000001", "Control", "alice", 1, now, later)
	b := device("100000002", "Desk", "alice", 2, now, later)
	stale := device("300000003", "Stale", "bob", 3, now.Add(-onlineFor), later)
	expired := device("500000005", "Expired", "bob", 4, now, now)
	device("600000006", "Logged out", "alice", 0, now, later)

	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	guest := func(id string, slot byte, expires, until time.Time) endpoint {
		e := endpoint{id, tokenHash{slot}}
		s.guests.byToken[e.key] = &guestReceiverLease{id: id, idKey: "private-id-key", expires: expires, leaseUntil: until}
		s.guests.byID[id] = e.key
		return e
	}
	guest("200000004", 5, later, leaseEnd) // Same public ID, previous live lease.
	g := guest("200000004", 6, later, leaseEnd)
	guest("700000007", 7, later, now)
	guest("800000008", 8, now, leaseEnd)

	signal := func(id string, from, to endpoint, state ViewState) *viewExchange {
		v := &viewExchange{kind: scopeDesktop, desktop: DesktopAsk, access: DesktopDirectory, viewer: from.key, receiver: to.key,
			invitation: ViewInvitation{ID: id, Viewer: ViewDevice{ID: from.id}, Receiver: ViewDevice{ID: to.id}, State: state, ExpiresAt: later},
			offer:      "private-offer", answer: "private-answer", passwordBox: "private-password-box", viewerKey: "private-viewer-key"}
		if _, ok := s.guests.byToken[to.key]; ok {
			v.access, v.idKey = DesktopIDAsk, "private-id-key"
		}
		s.viewInvites[id] = v
		return v
	}
	signal("admitted", a, b, ViewAccepted).admitted = true
	signal("accepted", b, a, ViewAccepted)
	signal("waiting", b, g, ViewPending)
	signal("declined", a, g, ViewDeclined)
	signal("not-desktop-view", a, b, ViewAccepted).kind = scopeView
	signal("not-desktop-files", a, b, ViewAccepted).kind = scopeFiles
	signal("expired-invite", a, b, ViewAccepted).invitation.ExpiresAt = now
	signal("expired-controller", expired, b, ViewPending)
	signal("expired-lease", a, stale, ViewPending)
	signal("replaced-id-key", a, g, ViewPending).idKey = "old-private-key"
	nInvites, nLeases := len(s.viewInvites), len(s.guests.byToken)
	const want = `{
		"sampledAt":"2023-11-14T22:13:20Z",
		"controllerAdmissions":{"timezone":"UTC+08:00","startedAt":"2023-11-14T22:13:20Z","today":{"date":"2023-11-15","count":0,"partial":true,"capped":false},"yesterday":{"date":"2023-11-14","count":null,"partial":false,"capped":false}},
		"devices": [
			{"id":"100000002","name":"Desk","account":"alice","online":true},
			{"id":"200000004","name":"设备 200000004","account":"","online":true},
			{"id":"300000003","name":"Stale","account":"bob","online":false},
			{"id":"400000001","name":"Control","account":"alice","online":true,"lastLoginAt":"2023-11-14T21:13:20Z"},
			{"id":"500000005","name":"Expired","account":"bob","online":false},
			{"id":"600000006","name":"Logged out","account":"alice","online":false}
		],
		"sessions": [
			{"controller":"100000002","target":"200000004","state":"pending","active":false},
			{"controller":"100000002","target":"400000001","state":"accepted","active":false},
			{"controller":"400000001","target":"100000002","state":"admitted","active":false},
			{"controller":"400000001","target":"200000004","state":"declined","active":false}
		],
		"onlineDevices": 3,
		"activeRemoteSessions": 0
	}`
	checkAdminActivity(t, s, token, want)
	// No broker poll/reap occurred. At the exact lease deadline invitations
	// disappear even though their own TTL and the account heartbeats are live.
	s.now = func() time.Time { return leaseEnd }
	w := getAdminActivity(s, token)
	var out adminActivitySnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Sessions == nil || len(out.Sessions) != 0 || out.OnlineDevices != 2 || len(out.Devices) != 5 {
		t.Errorf("snapshot at lease deadline: %s", w.Body.String())
	}
	if len(s.viewInvites) != nInvites || len(s.guests.byToken) != nLeases {
		t.Fatal("activity GET modified broker state")
	}
}
