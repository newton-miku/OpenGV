package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Use reserved documentation addresses and generated test keys throughout.
func profileTestRequest(s *Server, method, path, token, body, peer string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if peer != "" {
		r.RemoteAddr = peer
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func inventoryDetail(t *testing.T, s *Server, admin, kind, id string) adminProfileDetail {
	t.Helper()
	w := profileTestRequest(s, "GET", "/v1/admin/device-profiles/"+kind+"/"+id, admin, "", "")
	var out adminProfileDetail
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID != id || out.Kind != kind {
		t.Fatalf("%s inventory detail status %d", kind, w.Code)
	}
	return out
}

func TestDeviceProfileAccountHeartbeatIsolationRestart(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	now := s.now()
	s.now = func() time.Time { return now }
	for _, name := range []string{"alice", "bob"} {
		if err := s.AddUser(name, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	c := newTestClient(t, s)
	ainst := NewSecret()
	a := testLogin(t, c, "alice", ainst, "Work PC")
	b := testLogin(t, c, "bob", NewSecret(), "Work PC")
	id := a.Snapshot.DeviceID
	path := "/v1/admin/device-profiles/account/" + id
	if got := inventoryDetail(t, s, admin, "account", id); got.Profile != nil || got.ReportedAt != nil || got.LastActiveIP != "" {
		t.Fatal("legacy enrollment fabricated a profile or heartbeat")
	}
	for _, tok := range []string{"", a.Token, b.Token, NewSecret()} {
		if w := profileTestRequest(s, "GET", path, tok, "", ""); w.Code != 401 || w.Body.Len() != 0 {
			t.Fatalf("device read admin inventory: %d", w.Code)
		}
	}
	for _, bad := range []string{"guest/" + id, "account/bad", "account/000000000", "other/" + id} {
		if w := profileTestRequest(s, "GET", "/v1/admin/device-profiles/"+bad, admin, "", ""); w.Code != 404 {
			t.Fatalf("%s returned %d", bad, w.Code)
		}
	}
	if w := profileTestRequest(s, "GET", path+"?include=all", admin, "", ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := profileTestRequest(s, "PUT", deviceProfilePath, admin, "{}", ""); w.Code != 401 {
		t.Fatal("admin acted as device")
	}
	p := DeviceProfile{Type: "LAPTOP", OS: "Windows", OSVersion: "11 Test", UUID: "97A7AF20-266D-4887-9A1B-3925A4647BE0", Motherboard: "Board <test>", CPU: "Test CPU", GPU: "Test GPU", NICMAC: "02-00-5E-10-00-01", MemoryMiB: 16384}
	want, _ := p.normalized()
	first := now.Add(time.Minute)
	now = first
	if err := c.ReportDeviceProfile(t.Context(), a.Token, p); err != nil {
		t.Fatal(err)
	}
	d := inventoryDetail(t, s, admin, "account", id)
	if d.Profile == nil || *d.Profile != want || d.LastActiveIP != "" || d.ReportedAt == nil || !d.ReportedAt.Equal(first) {
		t.Fatal("unexpected accepted inventory")
	}
	if other := inventoryDetail(t, s, admin, "account", b.Snapshot.DeviceID); other.Profile != nil || other.LastActiveIP != "" {
		t.Fatal("cross-device inventory write")
	}
	key := sha256.Sum256([]byte(a.Token))
	if s.sessions[key].seen.Equal(first) {
		t.Fatal("profile updated online state")
	}
	for _, tc := range []struct{ path, token string }{{"/v1/admin/activity", admin}, {"/v1/admin/history?hours=1", admin}, {"/v1/admin/audit", admin}, {"/v1/devices", a.Token}, {"/v1/client-config", ""}} {
		w := profileTestRequest(s, "GET", tc.path, tc.token, "", "192.0.2.44:38000")
		if w.Code != 200 {
			t.Fatalf("%s: %d", tc.path, w.Code)
		}
		for _, secret := range []string{want.UUID, want.NICMAC, want.GPU, "192.0.2.44", "lastActiveIP", "memoryMiB"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatalf("%s leaked inventory", tc.path)
			}
		}
	}
	d = inventoryDetail(t, s, admin, "account", id)
	if d.LastActiveIP != "192.0.2.44" || !d.ReportedAt.Equal(first) {
		t.Fatal("heartbeat did not preserve inventory timing")
	}
	dbfile := s.path
	oldTime := time.Unix(1500000000, 0)
	if err := os.Chtimes(dbfile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	stat1, _ := os.Stat(dbfile)
	if err := c.ReportDeviceProfile(t.Context(), a.Token, p); err != nil {
		t.Fatal(err)
	}
	if w := profileTestRequest(s, "GET", "/v1/devices", a.Token, "", "192.0.2.44:39002"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	stat2, _ := os.Stat(dbfile)
	if !stat1.ModTime().Equal(stat2.ModTime()) {
		t.Fatal("unchanged heartbeat or inventory rewrote the directory")
	}
	changed := DeviceProfile{OS: "Linux", CPU: "Test replacement"}
	if err := c.ReportDeviceProfile(t.Context(), a.Token, changed); !errors.Is(err, ErrBusy) {
		t.Fatalf("change throttling: %v", err)
	}
	now = now.Add(21 * time.Second)
	s.path = filepath.Join(t.TempDir(), "absent", "dir.json")
	if err := c.ReportDeviceProfile(t.Context(), a.Token, changed); !errors.Is(err, ErrService) {
		t.Fatalf("failed save = %v", err)
	}
	if w := profileTestRequest(s, "GET", "/v1/devices", a.Token, "", "[2001:db8::19]:2034"); w.Code != 200 {
		t.Fatal("inventory failure broke heartbeat", w.Code)
	}
	if got := inventoryDetail(t, s, admin, "account", id); *got.Profile != want || got.LastActiveIP != "192.0.2.44" {
		t.Fatal("uncommitted data published")
	}
	s.path = dbfile
	if err := c.ReportDeviceProfile(t.Context(), a.Token, changed); err != nil {
		t.Fatal(err)
	}
	if w := profileTestRequest(s, "GET", "/v1/devices", a.Token, "", "[2001:db8::19]:2034"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := profileTestRequest(s, "HEAD", "/v1/devices", a.Token, "", "203.0.113.45:90"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	a2 := testLogin(t, c, "alice", ainst, "Renamed")
	if err := c.ReportDeviceProfile(t.Context(), a.Token, changed); !errors.Is(err, ErrSession) {
		t.Fatal("superseded account token retained profile access")
	}
	if err := c.Logout(t.Context(), a2.Token); err != nil {
		t.Fatal(err)
	}
	got := inventoryDetail(t, s, admin, "account", id)
	if got.Profile == nil || *got.Profile != changed || got.LastActiveIP != "2001:db8::19" || !got.ReportedAt.Equal(now) {
		t.Fatal("partial replacement, HEAD, relogin or logout corrupted snapshot")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenServer(filepath.Dir(dbfile))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if w := profileTestRequest(s2, "GET", path, admin, "", ""); w.Code != 401 {
		t.Fatal("stale admin session")
	}
	if err = s2.ConfigureAdmin("admin", "test-only admin password", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", path, nil)
	r.SetBasicAuth("admin", "test-only admin password")
	w := httptest.NewRecorder()
	s2.ServeHTTP(w, r)
	var persisted adminProfileDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &persisted) != nil || !reflect.DeepEqual(got, persisted) {
		t.Fatal("lost enrollment, profile, IP or report time after process restart")
	}
}

func TestDeviceProfileValidationAndLegacyService(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	if err := s.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	c := newTestClient(t, s)
	a := testLogin(t, c, "alice", NewSecret(), "Office")
	for _, body := range []string{
		`{}`,
		`null`,
		`[]`,
		`{"id":"123456789","os":"test"}`,
		`{"lastActiveIP":"192.0.2.3","cpu":"x"}`,
		`{"cpu":"a","cpu":"b"}`,
		`{"os":"a"}{}`,
		`{"CPU":"x"}`,
		`{"cpu":null,"os":"test"}`,
		`{"type":"spaceship"}`,
		`{"uuid":"not-a-uuid"}`,
		`{"nicMAC":"ff:ff:ff:ff:ff:ff"}`,
		`{"memoryMiB":1073741825}`,
		`{"gpu":"a\u0000b"}`,
		`{"cpu":"界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界"}`,
		`{"cpu":"` + string([]byte{0xff}) + `"}`,
		`{"os":"test","guestProof":"bad"}`,
	} {
		if w := profileTestRequest(s, "PUT", deviceProfilePath, a.Token, body, ""); w.Code != 400 {
			t.Fatalf("malformed report: %d", w.Code)
		}
	}
	for _, declared := range []bool{false, true} {
		r := httptest.NewRequest("PUT", deviceProfilePath, strings.NewReader(strings.Repeat(" ", maxProfileRequest+1)))
		if !declared {
			r.ContentLength = -1
		}
		r.Header.Set("Authorization", "Bearer "+a.Token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 413 {
			t.Fatal(w.Code)
		}
	}
	for _, h := range []struct {
		k, v   string
		status int
	}{{"Content-Type", "text/plain", 415}, {"Origin", "https://example.test", 400}, {"Authorization", "Bearer " + NewSecret(), 401}} {
		r := httptest.NewRequest("PUT", deviceProfilePath, strings.NewReader(`{"os":"test"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+a.Token)
		if h.k == "Authorization" {
			r.Header.Add(h.k, h.v)
		} else {
			r.Header.Set(h.k, h.v)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != h.status {
			t.Fatal(h.k, w.Code)
		}
	}
	if got := inventoryDetail(t, s, admin, "account", a.Snapshot.DeviceID); got.Profile != nil || got.LastActiveIP != "" {
		t.Fatal("bad report mutated data")
	}
	for _, status := range []int{404, 405} {
		legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		lc, err := NewClient(legacy.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		key, err := NewViewKey()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range []error{lc.ReportDeviceProfile(t.Context(), a.Token, DeviceProfile{OS: "test"}), lc.ReportGuestDeviceProfile(t.Context(), a.Token, key, DeviceProfile{OS: "test"})} {
			if !errors.Is(e, ErrProfileUnavailable) {
				t.Fatalf("old broker %d: %v", status, e)
			}
		}
		legacy.Close()
	}
}

func TestDeviceProfileGuestCurrentLeasePossessionAndPersistence(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	now := s.now()
	s.now = func() time.Time { return now }
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	c := newTestClient(t, s)
	owner, err := NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	old, err := c.OpenGuestDesktopReceiver(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	p := DeviceProfile{Type: "desktop", OS: "test", GPU: "Test GPU"}
	id := old.DeviceID
	if got := inventoryDetail(t, s, admin, "guest", id); got.Profile != nil || got.LastActiveIP != "" {
		t.Fatal("guest registration invented fields")
	}
	cur, err := c.OpenGuestDesktopReceiver(t.Context(), owner)
	if err != nil || cur.DeviceID != id {
		t.Fatal(err)
	}
	if err = c.ReportGuestDeviceProfile(t.Context(), old.Token, owner, p); !errors.Is(err, ErrSession) {
		t.Fatalf("obsolete guest token: %v", err)
	}
	if err = c.ReportDeviceProfile(t.Context(), cur.Token, p); !errors.Is(err, ErrSession) {
		t.Fatal("guest token alone wrote hardware")
	}
	if err = c.ReportGuestDeviceProfile(t.Context(), cur.Token, other, p); !errors.Is(err, ErrSession) {
		t.Fatal("wrong installation key wrote hardware")
	}
	if got := inventoryDetail(t, s, admin, "guest", id); got.Profile != nil {
		t.Fatal("unexpected guest profile")
	}
	if w := profileTestRequest(s, "GET", "/v1/admin/device-profiles/guest/"+id, cur.Token, "", ""); w.Code != 401 {
		t.Fatal("guest token can read inventory")
	}
	h := sha256.Sum256([]byte(cur.Token))
	until := s.guests.byToken[h].leaseUntil
	now = now.Add(time.Second)
	var k guestProfileKeyResponse
	if err = c.call(t.Context(), "POST", guestProfileKeyPath, cur.Token, nil, &k); err != nil {
		t.Fatal(err)
	}
	proof, ok := guestProfileMAC(owner, k.ServerKey, k.Challenge, h, p)
	if !ok {
		t.Fatal("fixture proof")
	}
	report := profileReport{DeviceProfile: p, GuestProof: proof}
	report.OS = "changed"
	if err = c.call(t.Context(), "PUT", deviceProfilePath, cur.Token, report, nil); !errors.Is(err, ErrSession) {
		t.Fatal("proof accepted different snapshot")
	}
	report.OS = p.OS
	if err = c.call(t.Context(), "PUT", deviceProfilePath, cur.Token, report, nil); err != nil {
		t.Fatal(err)
	}
	if err = c.call(t.Context(), "PUT", deviceProfilePath, cur.Token, report, nil); !errors.Is(err, ErrSession) {
		t.Fatal("replayed proof accepted")
	}
	if s.guests.byToken[h].leaseUntil != until {
		t.Fatal("diagnostics prolonged the guest lease")
	}
	got := inventoryDetail(t, s, admin, "guest", id)
	if got.Profile == nil || *got.Profile != p || got.LastActiveIP != "" {
		t.Fatal("unexpected hardware or upload-sourced IP")
	}
	if w := profileTestRequest(s, "PUT", guestReceiverPath, cur.Token, "", "203.0.113.4:49000"); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if err = c.CloseGuestDesktopReceiver(t.Context(), cur.Token); err != nil {
		t.Fatal(err)
	}
	if err = c.ReportGuestDeviceProfile(t.Context(), cur.Token, owner, p); !errors.Is(err, ErrSession) {
		t.Fatal("closed guest lease has write access")
	}
	entry := inventoryDetail(t, s, admin, "guest", id)
	if entry.LastActiveIP != "203.0.113.4" || entry.Profile == nil || *entry.Profile != p {
		t.Fatal("offline guest detail")
	}
	file := s.guestDeviceBindings.path
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{cur.Token, owner.Public(), proof, k.Challenge, k.ServerKey} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("persisted proof or enrollment material")
		}
	}
	reloaded, err := loadGuestDeviceBindings(file)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := reloaded.inventoryForID(id)
	if !ok || v.Profile == nil || *v.Profile != p || v.LastActiveIP != entry.LastActiveIP {
		t.Fatal("lost guest binding/detail on restart")
	}
	reloaded.ReleaseDeviceID(owner.Public())
	if _, ok := reloaded.inventoryForID(id); ok {
		t.Fatal("guest inventory survived binding retirement")
	}
	fresh, err := loadGuestDeviceBindings(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fresh.inventoryForID(id); ok {
		t.Fatal("retirement did not commit")
	}
}
