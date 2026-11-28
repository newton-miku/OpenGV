package account

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type capacityTestDevice struct {
	secret string
	reg    enrollment
	stored storedDevice
}

func fullAccountDirectory(t *testing.T, now time.Time) (*Server, []capacityTestDevice) {
	t.Helper()
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	u := db.data.Users["alice"]
	u.Devices = make(map[string]storedDevice, MaxDevices)
	devices := make([]capacityTestDevice, MaxDevices)
	for i := range devices {
		secret := NewSecret()
		hash := sha256.Sum256([]byte(secret))
		reg := enrollment{"alice", hex.EncodeToString(hash[:])}
		d := storedDevice{ID: fmt.Sprint(100000000 + i), Name: fmt.Sprintf("Device %02d", i)}
		// The first two rows represent the old on-disk schema, which did
		// not record the last successful login.
		if i >= 2 {
			d.LastLogin = now.Add(-time.Duration(i) * time.Hour).Unix()
		}
		u.Devices[reg.installation] = d
		devices[i] = capacityTestDevice{secret, reg, d}
	}
	if err := db.save(db.data.withUser("alice", u)); err != nil {
		t.Fatal(err)
	}
	return db, devices
}

func TestAccountCapacityReclaimsInactiveHistory(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	db, devices := fullAccountDirectory(t, now)
	db.now = func() time.Time { return now }
	c := newTestClient(t, db)

	anchor := devices[2]
	active := testLogin(t, c, "alice", anchor.secret, anchor.stored.Name)
	if active.Snapshot.DeviceID != anchor.stored.ID || len(active.Snapshot.Devices) != 1 {
		t.Fatalf("hidden enrollments leaked or the known ID changed: %+v", active.Snapshot)
	}
	for _, index := range []int{0, 1, MaxDevices - 1} {
		old := devices[index]
		secret := NewSecret()
		fresh := testLogin(t, c, "alice", secret, "New device")
		if fresh.Snapshot.DeviceID == old.stored.ID {
			t.Fatal("the reclaimed ID was immediately assigned to the new installation")
		}
		saved, err := readDirectory(db.path)
		if err != nil {
			t.Fatal(err)
		}
		rows := saved.Users["alice"].Devices
		if _, found := rows[old.reg.installation]; found || len(rows) != MaxDevices {
			t.Fatalf("wrong record reclaimed at index %d: present=%v length=%d", index, found, len(rows))
		}
		hash := sha256.Sum256([]byte(secret))
		if d := rows[hex.EncodeToString(hash[:])]; d.ID != fresh.Snapshot.DeviceID || d.LastLogin != now.Unix() {
			t.Fatalf("new enrollment was not persisted correctly: %+v", d)
		}
		if d := rows[anchor.reg.installation]; d.ID != anchor.stored.ID || d.LastLogin != now.Unix() {
			t.Fatalf("the retained enrollment was changed or not timestamped: %+v", d)
		}
	}
}

func TestAccountCapacityPreservesUnexpiredLogins(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	db, devices := fullAccountDirectory(t, now)
	db.now = func() time.Time { return now }
	tokens := make([]string, len(devices))
	for i, d := range devices {
		tokens[i] = NewSecret()
		hash := sha256.Sum256([]byte(tokens[i]))
		expires := now.Add(tokenLifetime)
		if i == 2 {
			expires = now.Add(time.Minute)
		}
		db.byDevice[d.reg] = hash
		db.sessions[hash] = activeSession{device: d.reg, expires: expires, seen: now.Add(-onlineFor - time.Second)}
	}
	c := newTestClient(t, db)
	contains := func(s Snapshot, id string) bool {
		return slices.ContainsFunc(s.Devices, func(d Device) bool { return d.ID == id })
	}
	ctx := t.Context()
	fresh := LoginRequest{Username: "alice", Password: accountTestPassword, Installation: NewSecret(), DeviceName: "New device"}
	if _, err := c.Login(ctx, fresh); !errors.Is(err, ErrDeviceLimit) {
		t.Fatalf("full set of live logins should reject a new enrollment: %v", err)
	}
	keep := devices[0]
	relogged := testLogin(t, c, "alice", keep.secret, keep.stored.Name)
	if relogged.Snapshot.DeviceID != keep.stored.ID || len(relogged.Snapshot.Devices) != MaxDevices {
		t.Fatalf("relogin at capacity changed the ID or lost live rows: %+v", relogged.Snapshot)
	}
	stale := devices[1].stored.ID
	i := slices.IndexFunc(relogged.Snapshot.Devices, func(d Device) bool { return d.ID == stale })
	if i < 0 || relogged.Snapshot.Devices[i].Online {
		t.Fatal("unexpired login with a stale heartbeat should stay visible as offline")
	}
	if err := c.Logout(ctx, tokens[1]); err != nil {
		t.Fatal(err)
	}
	replacement, err := c.Login(ctx, fresh)
	if err != nil || len(replacement.Snapshot.Devices) != MaxDevices || contains(replacement.Snapshot, stale) {
		t.Fatalf("logout did not free one slot: %+v, %v", replacement.Snapshot, err)
	}

	// An expired login disappears from its peers before the expired device
	// next contacts the server. It does not keep the last slot occupied.
	db.mu.Lock()
	now = now.Add(time.Minute)
	db.mu.Unlock()
	expired := devices[2].stored.ID
	before, err := c.Devices(ctx, replacement.Token)
	if err != nil || len(before.Devices) != MaxDevices-1 || contains(before, expired) {
		t.Fatalf("expired device remained in peer snapshot: %+v, %v", before, err)
	}
	fresh.Installation = NewSecret()
	after, err := c.Login(ctx, fresh)
	if err != nil || len(after.Snapshot.Devices) != MaxDevices || contains(after.Snapshot, expired) {
		t.Fatalf("expiry did not free one slot: %+v, %v", after.Snapshot, err)
	}
	if _, err := c.Devices(ctx, tokens[2]); !errors.Is(err, ErrSession) {
		t.Fatalf("old token was still usable: %v", err)
	}
}

func TestAccountCapacityFailedSaveLeavesDirectoryAndLoginIntact(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	db, devices := fullAccountDirectory(t, now)
	db.now = func() time.Time { return now }
	c := newTestClient(t, db)
	anchor, oldest := devices[2], devices[0]
	active := testLogin(t, c, "alice", anchor.secret, anchor.stored.Name)

	db.mu.Lock()
	path := db.path
	// The existing database file cannot be a parent directory.
	db.path = filepath.Join(path, "unwritable.json")
	db.mu.Unlock()
	ctx := t.Context()
	for _, req := range []LoginRequest{
		{Username: "alice", Password: accountTestPassword, Installation: NewSecret(), DeviceName: "New device"},
		{Username: "alice", Password: accountTestPassword, Installation: anchor.secret, DeviceName: "Renamed device"},
	} {
		if _, err := c.Login(ctx, req); !errors.Is(err, ErrService) {
			t.Fatalf("failed directory write should fail the login: %v", err)
		}
	}
	got, err := c.Devices(ctx, active.Token)
	if err != nil || len(got.Devices) != 1 || got.Devices[0].Name != anchor.stored.Name {
		t.Fatalf("failed write changed the existing login: %+v, %v", got, err)
	}
	db.mu.Lock()
	db.path = path
	rows := db.data.Users["alice"].Devices
	kept := len(rows) == MaxDevices && rows[oldest.reg.installation] == oldest.stored
	db.mu.Unlock()
	saved, err := readDirectory(path)
	if !kept || err != nil || saved.Users["alice"].Devices[oldest.reg.installation] != oldest.stored {
		t.Fatalf("failed write discarded an existing enrollment: %v", err)
	}
}
