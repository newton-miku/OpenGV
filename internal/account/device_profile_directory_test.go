package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func directoryReportFixture() DeviceProfile {
	return DeviceProfile{
		Type: "laptop", OS: "windows", OSVersion: "10.0.26100",
		Motherboard: "Fixture mainboard", CPU: "Fixture CPU", GPU: "Fixture GPU", MemoryMiB: 16384,
		UUID: "12345678-1234-4abc-9abc-123456789abc", NICMAC: "02:00:00:00:00:04",
	}
}

func TestDeviceProfileDirectoryIdentifierOnlyAndLabels(t *testing.T) {
	p := directoryReportFixture()
	source := storedDevice{Inventory: &deviceInventory{Profile: &p, LastActiveIP: "192.0.2.3"}}
	if source.sharedProfile() != nil {
		t.Fatal("legacy diagnostic record made public")
	}
	source.ProfileSharing = ProfileSharing{Enabled: true, Revision: 1}
	if got := source.sharedProfile(); got == nil || got.OSVersion != p.OSVersion || got.CPU != p.CPU {
		t.Fatal("normal OS build or processor suppressed")
	}
	for _, label := range []string{"10.0.26100.1911", "10.0.1.1809", "Intel(R) Core(TM) i7 @ 3.40GHz", "Model:1:2", "A&B <rev 2>"} {
		if sharedProfileText(label) != label {
			t.Fatalf("normal model name or build suppressed: %q", label)
		}
	}
	p = DeviceProfile{UUID: p.UUID, NICMAC: p.NICMAC}
	if got := source.sharedProfile(); got != nil {
		t.Fatal("identifier-only report created a peer profile")
	}
	for _, label := range []string{
		"UUID:" + p.UUID, "MAC=" + p.NICMAC, "NIC:02-00-00-00-00-04", "0200.0000.0004",
		"MAC 020000000004", "adapter 192.0.2.3:47000", "IP:192.0.2.3", "address=[2001:db8::1]:80",
		"fe80::1%6", "IPv6:2001:db8::1", "::ffff:192.0.2.3", "[2001:db8:0:0:8:800:200c:417a]",
	} {
		p.OS, p.OSVersion, p.CPU, p.GPU, p.Motherboard = label, label, label, label, label
		p.MemoryMiB = 8192
		if got := source.sharedProfile(); got == nil || *got != (SharedDeviceProfile{MemoryMiB: 8192}) {
			t.Fatalf("private label survived projection: %q", label)
		}
		row := Device{Profile: &SharedDeviceProfile{OS: "windows", CPU: label}}
		if row.SharedProfile() != nil {
			t.Fatal("untrusted wire description was forwarded by the client")
		}
	}
}

func TestDeviceProfileDirectoryLegacyResponseBudget(t *testing.T) {
	// Stress the legacy limit, including JSON's HTML escaping, the login
	// envelope, a maximum-length name and every optional device property.
	now := time.Now()
	s, devices := fullAccountDirectory(t, now)
	u := s.data.Users["alice"]
	label := strings.Repeat("x", 122) + strings.Repeat("&", 6)
	p := DeviceProfile{Type: "desktop", OS: label, OSVersion: label, CPU: label, GPU: label, Motherboard: label, MemoryMiB: 1 << 30}
	for _, row := range devices {
		key := sha256.Sum256([]byte(row.secret))
		s.sessions[key] = activeSession{device: row.reg, expires: now.Add(time.Hour), filesUntil: now.Add(time.Minute), viewUntil: now.Add(time.Minute)}
		s.byDevice[row.reg] = key
		s.wallpapers[key] = cachedWallpaper{hash: strings.Repeat("a", 64), expires: now.Add(time.Hour)}
		d := row.stored
		d.Name = strings.Repeat("<", 128)
		d.ProfileSharing = ProfileSharing{Enabled: true, Revision: 1}
		d.Inventory = &deviceInventory{Profile: &p, ReportedAt: now.Unix()}
		u.Devices[row.reg.installation] = d
	}
	for _, escaped := range []bool{false, true} {
		if escaped {
			p.CPU, p.GPU = strings.Repeat("<", 128), strings.Repeat("&", 128)
		}
		snap := s.snapshot("alice", devices[0].stored.ID, now)
		if len(snap.Devices) != MaxDevices || !validSnapshot(snap) || snap.Devices[1].Profile == nil || snap.Devices[1].Profile.OSVersion != label {
			t.Fatal("lost directory data at capacity")
		}
		encoded, err := json.Marshal(LoginResult{Token: NewSecret(), ExpiresAt: now.Add(tokenLifetime), Snapshot: snap})
		if err != nil || len(encoded)+1 > maxResponse {
			t.Fatalf("legacy clients cannot log in at capacity: bytes=%d, err=%v", len(encoded), err)
		}
	}
}

func checkDirectoryProfile(t *testing.T, snapshot Snapshot, id string, want *DeviceProfile) {
	t.Helper()
	for _, row := range snapshot.Devices {
		if row.ID == id {
			got := row.SharedProfile()
			if (row.Profile == nil) != (want == nil) || !reflect.DeepEqual(got, want) {
				t.Fatalf("wrong directory summary: got %+v, want %+v", got, want)
			}
			if got != nil {
				got.CPU = "edited by caller"
				if !reflect.DeepEqual(row.SharedProfile(), want) {
					t.Fatal("accessor returned mutable directory storage")
				}
			}
			return
		}
	}
	t.Fatal("device missing from snapshot")
}

func TestDeviceProfileDirectoryOptInAndWithdrawal(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	advance := moderationClock(s)
	for _, user := range []string{"alice", "bob"} {
		if err := s.AddUser(user, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	c := newTestClient(t, s)
	install := NewSecret()
	owner := testLogin(t, c, "alice", install, "PC")
	id := owner.Snapshot.DeviceID
	report := directoryReportFixture()
	if pref := owner.Snapshot.ProfileSharing; pref == nil || *pref != (ProfileSharing{}) {
		t.Fatal("new account enrollment did not start private")
	}
	if err := c.ReportDeviceProfile(ctx, owner.Token, report); err != nil {
		t.Fatal(err)
	}
	const ip = "192.0.2.44"
	if w := profileTestRequest(s, "GET", "/v1/devices", owner.Token, "", ip+":1234"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	diagnostic := inventoryDetail(t, s, admin, "account", id)
	if diagnostic.Profile == nil || *diagnostic.Profile != report || diagnostic.LastActiveIP != ip {
		t.Fatal("incomplete private report fixture")
	}
	viewer := testLogin(t, c, "alice", NewSecret(), "PC")
	checkDirectoryProfile(t, viewer.Snapshot, id, nil)
	read := func(token string) Snapshot {
		t.Helper()
		snap, err := c.Devices(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}

	advance(onlineFor + time.Second)
	on, err := c.SetDeviceProfileSharing(ctx, owner.Token, ProfileSharing{Enabled: true})
	if err != nil || !on.Enabled || on.Revision == 0 {
		t.Fatalf("enable: %+v, %v", on, err)
	}
	peer := read(viewer.Token)
	if peer.ProfileSharing == nil || peer.ProfileSharing.Enabled {
		t.Fatal("the viewer's own switch must be independent")
	}
	for _, row := range peer.Devices {
		if row.ID == id && row.Online {
			t.Fatal("changing visibility renewed presence")
		}
	}
	safe := report
	safe.UUID, safe.NICMAC = "", ""
	checkDirectoryProfile(t, peer, id, &safe)
	next := testLogin(t, c, "alice", NewSecret(), "Third")
	checkDirectoryProfile(t, next.Snapshot, id, &safe)
	other := testLogin(t, c, "bob", install, "PC")
	if len(other.Snapshot.Devices) != 1 || other.Snapshot.ProfileSharing.Enabled {
		t.Fatal("same installation on another account inherited visibility")
	}
	checkDirectoryProfile(t, other.Snapshot, other.Snapshot.DeviceID, nil)

	w := profileTestRequest(s, "GET", "/v1/devices", viewer.Token, "", "192.0.2.45:4321")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), report.GPU) {
		t.Fatalf("missing private snapshot, status %d", w.Code)
	}
	for _, forbidden := range []string{report.UUID, report.NICMAC, ip, install, owner.Token,
		"nicMAC", "uuid", "lastActiveIP", "inventory", "reportedAt", "guestProof", "installation"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatalf("directory disclosed private field or value: %q", forbidden)
		}
	}
	var raw struct {
		Devices []struct {
			ID      string         `json:"id"`
			Profile map[string]any `json:"sharedProfile"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, row := range raw.Devices {
		if row.ID == id && len(row.Profile) != 7 || row.ID != id && row.Profile != nil {
			t.Fatal("directory wire projection did not contain exactly the seven display fields")
		}
	}
	if got := inventoryDetail(t, s, admin, "account", id); !reflect.DeepEqual(got, diagnostic) {
		t.Fatal("permission changed diagnostic fields or timestamps")
	}
	self := read(owner.Token)
	if *self.ProfileSharing != on {
		t.Fatal("owner cannot restore the switch")
	}
	checkDirectoryProfile(t, self, id, nil)

	partial := DeviceProfile{CPU: "Replacement processor"}
	if err := c.ReportDeviceProfile(ctx, owner.Token, partial); err != nil {
		t.Fatal(err)
	}
	checkDirectoryProfile(t, read(viewer.Token), id, &partial)
	// This is still inside the hardware report throttle. A failed withdrawal
	// must not advertise success, and a successful one must take effect now.
	dbfile := s.path
	s.path = filepath.Join(t.TempDir(), "missing", "directory.json")
	off := ProfileSharing{Revision: on.Revision}
	if _, err := c.SetDeviceProfileSharing(ctx, owner.Token, off); !errors.Is(err, ErrService) {
		t.Fatalf("failed commit: %v", err)
	}
	s.path = dbfile
	checkDirectoryProfile(t, read(viewer.Token), id, &partial)
	state, err := c.SetDeviceProfileSharing(ctx, owner.Token, off)
	if err != nil || state.Enabled || state.Revision <= on.Revision {
		t.Fatalf("withdrawal: %+v, %v", state, err)
	}
	checkDirectoryProfile(t, read(viewer.Token), id, nil)
	if _, err := c.SetDeviceProfileSharing(ctx, owner.Token, ProfileSharing{Enabled: true}); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("late enable not rejected: %v", err)
	}
	advance(minProfileChangeInterval)
	if err := c.ReportDeviceProfile(ctx, owner.Token, report); err != nil {
		t.Fatal(err)
	}
	checkDirectoryProfile(t, read(viewer.Token), id, nil)
	if got := inventoryDetail(t, s, admin, "account", id); got.Profile == nil || *got.Profile != report {
		t.Fatal("withdrawal interfered with private reporting")
	}
	again := testLogin(t, c, "alice", install, "Renamed")
	if *again.Snapshot.ProfileSharing != state {
		t.Fatal("sign-in silently reset the preference")
	}
	if _, err := c.SetDeviceProfileSharing(ctx, owner.Token, ProfileSharing{Enabled: true, Revision: state.Revision}); !errors.Is(err, ErrSession) {
		t.Fatalf("old login could modify new preference: %v", err)
	}
}

func TestDeviceProfileDirectoryRestartAndPolicy(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	a := testLogin(t, c, "alice", NewSecret(), "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	p := DeviceProfile{GPU: "Stored GPU"}
	if err := c.ReportDeviceProfile(ctx, a.Token, p); err != nil {
		t.Fatal(err)
	}
	pref, err := c.SetDeviceProfileSharing(ctx, a.Token, ProfileSharing{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.path)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	resumed := newTestClient(t, db)
	check := func(want *DeviceProfile) {
		t.Helper()
		snap, err := resumed.Devices(ctx, b.Token)
		if err != nil {
			t.Fatal(err)
		}
		checkDirectoryProfile(t, snap, a.Snapshot.DeviceID, want)
	}
	check(&p)
	self, err := resumed.Devices(ctx, a.Token)
	if err != nil || self.ProfileSharing == nil || *self.ProfileSharing != pref {
		t.Fatal("preference lost across restart")
	}
	db.mu.Lock()
	db.risk.rules = []riskRule{{Kind: "device", Value: a.Snapshot.DeviceID}}
	db.mu.Unlock()
	check(nil)
	if _, err := resumed.Devices(ctx, a.Token); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("blocked viewer read directory: %v", err)
	}
	off, err := resumed.SetDeviceProfileSharing(ctx, a.Token, ProfileSharing{Revision: pref.Revision})
	if err != nil || off.Enabled {
		t.Fatalf("policy blocked withdrawal: %v", err)
	}
	if _, err := resumed.SetDeviceProfileSharing(ctx, a.Token, ProfileSharing{Enabled: true, Revision: off.Revision}); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("policy allowed new sharing: %v", err)
	}
	db.mu.Lock()
	db.risk.rules = nil
	db.mu.Unlock()
	check(nil)
	stored, err := readDirectory(db.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range stored.Users["alice"].Devices {
		if d.ID == a.Snapshot.DeviceID && (d.ProfileSharing != off || d.Inventory == nil || *d.Inventory.Profile != p) {
			t.Fatal("withdrawal not durable or overwrote the diagnostic report")
		}
	}
}

func TestDeviceProfileDirectoryProtocolIsolation(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	if err := s.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	c := newTestClient(t, s)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	guest, err := c.OpenGuestDesktopReceiver(t.Context(), newTestViewKey(t))
	if err != nil {
		t.Fatal(err)
	}
	const enable = `{"enabled":true,"revision":0}`
	for _, token := range []string{"", NewSecret(), admin, guest.Token} {
		w := profileTestRequest(s, "PUT", profileSharingPath, token, enable, "")
		if w.Code != 401 || w.Body.Len() != 0 {
			t.Fatalf("non-account visibility write: %d", w.Code)
		}
	}
	for _, body := range []string{`{}`, `null`, `{"enabled":true}`, `{"revision":0}`,
		`{"enabled":true,"revision":0,"id":"123456789"}`,
		`{"enabled":true,"revision":0,"uuid":"x"}`,
		`{"enabled":true,"revision":0,"cpu":"x"}`,
		`{"enabled":true,"enabled":false,"revision":0}`,
		`{"Enabled":true,"revision":0}`, `{"enabled":null,"revision":0}`, `{"enabled":"true","revision":0}`,
		`{"enabled":true,"revision":-1}`, enable + `{}`} {
		if w := profileTestRequest(s, "PUT", profileSharingPath, a.Token, body, ""); w.Code != 400 {
			t.Fatalf("invalid preference %q: %d", body, w.Code)
		}
	}
	if w := profileTestRequest(s, "PUT", profileSharingPath+"?id=123456789", a.Token, enable, ""); w.Code != 400 {
		t.Fatal("target override accepted")
	}
	if w := profileTestRequest(s, "PUT", deviceProfilePath, a.Token, `{"cpu":"x","enabled":true}`, ""); w.Code != 400 {
		t.Fatal("diagnostic report changed consent")
	}
	if w := profileTestRequest(s, "PUT", profileSharingPath, a.Token, strings.Repeat(" ", maxProfileRequest+1), ""); w.Code != 413 {
		t.Fatal("unbounded sharing request")
	}
	// An authorized visibility write cannot be retargeted by a guest ID.
	if w := profileTestRequest(s, "PUT", profileSharingPath, a.Token, enable, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if v := inventoryDetail(t, s, admin, "account", a.Snapshot.DeviceID); v.Profile != nil || v.LastActiveIP != "" {
		t.Fatal("switch fabricated an inventory record or heartbeat")
	}
	if w := profileTestRequest(s, "PUT", profileSharingPath, a.Token, `{"enabled":false,"revision":0}`, ""); w.Code != http.StatusConflict {
		t.Fatal("old revision accepted")
	}
}

func TestDeviceProfileDirectoryWireCompatibility(t *testing.T) {
	const prefix = `{"username":"alice","deviceId":"123456789","devices":[{"id":"123456789","name":"Self","online":true},{"id":"234567891","name":"Peer","online":false`
	var legacy Snapshot
	if err := json.Unmarshal([]byte(prefix+`}]}`), &legacy); err != nil || !validSnapshot(legacy) || legacy.ProfileSharing != nil || legacy.Devices[1].SharedProfile() != nil {
		t.Fatal("legacy snapshot did not remain private and usable")
	}
	// Unrecognized wire fields are not part of the typed projection, even if
	// another implementation accidentally serializes its entire diagnostics.
	raw := prefix + `,"sharedProfile":{"cpu":"Example","uuid":"private","nicMAC":"private","lastActiveIP":"private"}}],"profileSharing":{"enabled":false,"revision":0}}`
	var snap Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil || !validSnapshot(snap) {
		t.Fatal("compatible directory with extra fields rejected")
	}
	checkDirectoryProfile(t, snap, "234567891", &DeviceProfile{CPU: "Example"})
	if wire, err := json.Marshal(snap); err != nil || bytes.Contains(wire, []byte("private")) {
		t.Fatal("diagnostic fields retained by directory client")
	}
	for _, p := range []SharedDeviceProfile{{}, {Type: "invalid"}, {GPU: "bad\nvalue"}, {CPU: strings.Repeat("x", 129)}, {MemoryMiB: 1<<30 + 1}} {
		snap.Devices[1].Profile = &p
		if validSnapshot(snap) {
			t.Fatal("client accepted invalid profile")
		}
	}
	snap.Devices[1].Profile = nil
	snap.Devices[0].Profile = &SharedDeviceProfile{CPU: "Self"}
	if validSnapshot(snap) {
		t.Fatal("broker projected the caller's own hardware")
	}
}

func TestDeviceProfileDirectorySharingReceipts(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{404, "", ErrProfileUnavailable},
		{405, "", ErrProfileUnavailable},
		{204, "", ErrService},
		{200, `{"revision":2}`, ErrService},
		{200, `{"enabled":true,"revision":2}`, ErrService},
		{200, `{"enabled":false,"revision":0}`, ErrService},
		{200, `{"enabled":false,"revision":4}`, ErrService},
		{200, `{"enabled":true,"enabled":false,"revision":2}`, ErrService},
		{200, `{"enabled":false,"revision":2}`, nil},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if r.URL.Path != profileSharingPath || r.Method != http.MethodPut || r.URL.RawQuery != "" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["enabled"] != false || body["revision"] != float64(1) {
				t.Error("withdrawal should send only the switch and revision")
			}
			w.WriteHeader(tc.status)
			if tc.body != "" {
				_, _ = w.Write([]byte(tc.body))
			}
		}))
		client, err := NewClient(srv.URL, true)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		result, err := client.SetDeviceProfileSharing(t.Context(), NewSecret(), ProfileSharing{Revision: 1})
		srv.Close()
		if !errors.Is(err, tc.want) || err == nil && result != (ProfileSharing{Revision: 2}) {
			t.Fatalf("receipt %d %q: %+v, %v", tc.status, tc.body, result, err)
		}
	}
}
