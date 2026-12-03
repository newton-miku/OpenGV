package account

import (
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"testing"
	"time"
)

func TestReserveGuestDeviceIDOffline(t *testing.T) {
	s, api, _ := setupViewDirectory(t)
	ctx, key := t.Context(), newTestViewKey(t)
	id, err := api.ReserveGuestDeviceID(ctx, key)
	expectViewError(t, ErrDesktopUnavailable, err)
	if id != "" || len(s.guestDeviceBindings.IDsInUse()) != 0 {
		t.Fatal("disabled guest service allocated a device ID")
	}
	expectViewError(t, nil, s.EnableGuestDesktop())
	id, err = api.ReserveGuestDeviceID(ctx, key)
	expectViewError(t, nil, err)
	if !validDeviceID(id) {
		t.Fatalf("invalid public address %q", id)
	}
	again, err := api.ReserveGuestDeviceID(ctx, key)
	expectViewError(t, nil, err)
	other, err := api.ReserveGuestDeviceID(ctx, newTestViewKey(t))
	expectViewError(t, nil, err)
	if again != id || other == id || len(s.guestDeviceBindings.IDsInUse()) != 2 {
		t.Fatal("device IDs were not bound to their individual installations")
	}
	s.mu.RLock()
	offline := len(s.guests.byID) == 0 && len(s.guests.byToken) == 0 && len(s.sessions) == 0
	s.mu.RUnlock()
	if !offline {
		t.Fatal("reservation established a receiver or session")
	}
	if inv, ok := s.guestDeviceBindings.inventoryForID(id); !ok || inv != (deviceInventory{}) {
		t.Fatal("reservation published a peer address or hardware inventory")
	}
	sender := testLogin(t, api, "alice", NewSecret(), "Controller")
	_, err = api.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, id, newTestViewKey(t), "")
	expectViewError(t, ErrDesktopUnavailable, err)
	_, err = api.IncomingDesktopInvitations(ctx, id)
	expectViewError(t, ErrSession, err)
	expectViewError(t, ErrSession, api.RenewGuestDesktopReceiver(ctx, id))

	// Restore the actual durable binding file; an in-memory ID alone is insufficient.
	restored, err := loadGuestDeviceBindings(s.guestDeviceBindings.path)
	expectViewError(t, nil, err)
	if got := restored.byInstall[bindingKey(key.Public())]; got != id {
		t.Fatalf("persisted %q, want %q", got, id)
	}
}

func TestReserveGuestDeviceIDPreservesActiveLease(t *testing.T) {
	s, api, advance := setupViewDirectory(t)
	ctx, key := t.Context(), newTestViewKey(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	guest, err := api.OpenGuestDesktopReceiver(ctx, key)
	expectViewError(t, nil, err)
	owner := sha256.Sum256([]byte(guest.Token))
	sender := testLogin(t, api, "alice", NewSecret(), "Controller")
	invite, err := api.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, guest.DeviceID, newTestViewKey(t), "")
	expectViewError(t, nil, err)
	s.mu.RLock()
	original := *s.guests.byToken[owner]
	s.mu.RUnlock()
	advance(viewReceiverTTL - time.Second)
	id, err := api.ReserveGuestDeviceID(ctx, key)
	expectViewError(t, nil, err)
	s.mu.RLock()
	lease := s.guests.byToken[owner]
	unchanged := len(s.guests.byToken) == 1 && s.guests.byID[id] == owner && lease != nil && *lease == original
	s.mu.RUnlock()
	if id != guest.DeviceID || !unchanged {
		t.Fatal("reservation replaced, registered, or modified an active lease")
	}
	// The directory must reject the public ID even if the caller knows which
	// invitation is pending. Exercise the server, not just the client token guard.
	path := desktopInvitations + "/" + invite.ID
	decision := `{"decision":"accept","publicKey":"` + key.Public() + `"}`
	for suffix, body := range map[string]string{"/decision": decision, "/admit": ""} {
		if w := moderationRequest(s, "POST", path+suffix, id, body); w.Code != 401 {
			t.Fatalf("directory accepted a public ID at %s: HTTP %d", suffix, w.Code)
		}
	}
	rows, err := api.IncomingDesktopInvitations(ctx, guest.Token)
	expectViewError(t, nil, err)
	if len(rows) != 1 || rows[0].ID != invite.ID {
		t.Fatal("reservation canceled or redirected an existing invitation")
	}
	advance(time.Second)
	_, err = api.IncomingDesktopInvitations(ctx, guest.Token)
	expectViewError(t, ErrSession, err) // Displaying the ID did not renew reception.
}

func TestReserveGuestDeviceIDConcurrentWithExplicitOpen(t *testing.T) {
	s, api, advance := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	ctx, key := t.Context(), newTestViewKey(t)
	// Four simultaneous calls fit the real per-peer burst. Only one requests reception.
	start := make(chan struct{})
	type result struct {
		id, token string
		err       error
	}
	out := make(chan result, 4)
	for i := range 4 {
		go func() {
			<-start
			if i == 0 {
				lease, err := api.OpenGuestDesktopReceiver(ctx, key)
				out <- result{lease.DeviceID, lease.Token, err}
				return
			}
			id, err := api.ReserveGuestDeviceID(ctx, key)
			out <- result{id: id, err: err}
		}()
	}
	close(start)
	var id, token string
	for range 4 {
		r := <-out
		expectViewError(t, nil, r.err)
		if !validDeviceID(r.id) || (id != "" && id != r.id) {
			t.Fatal("concurrent registration and reservation received different IDs")
		}
		id = r.id
		if r.token != "" {
			token = r.token
		}
	}
	s.mu.RLock()
	onlyExplicit := len(s.guests.byToken) == 1 && s.guests.byID[id] == sha256.Sum256([]byte(token))
	s.mu.RUnlock()
	if !ValidSecret(token) || !onlyExplicit || len(s.guestDeviceBindings.IDsInUse()) != 1 {
		t.Fatal("concurrent reservation altered the receiver lease or binding")
	}
	_, err := api.ReserveGuestDeviceID(ctx, newTestViewKey(t))
	expectViewError(t, ErrBusy, err) // Registration and reservations share this budget.
	expectViewError(t, nil, api.CloseGuestDesktopReceiver(ctx, token))
	advance(10 * time.Second)
	again, err := api.ReserveGuestDeviceID(ctx, key)
	expectViewError(t, nil, err)
	s.mu.RLock()
	offline := len(s.guests.byToken) == 0 && len(s.guests.byID) == 0
	s.mu.RUnlock()
	if again != id || !offline {
		t.Fatal("redisplaying the ID after explicit close recreated a lease")
	}
}

func TestReserveGuestDeviceIDCapacity(t *testing.T) {
	s, api, advance := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	ctx, existing := t.Context(), newTestViewKey(t)
	// Exercise admission at capacity without making thousands of registrations.
	s.mu.Lock()
	now := s.now()
	for i := range maxGuestReceivers {
		var key tokenHash
		binary.BigEndian.PutUint32(key[:4], uint32(i))
		s.guests.byToken[key] = &guestReceiverLease{expires: now.Add(guestLifetime), leaseUntil: now.Add(viewReceiverTTL)}
	}
	s.mu.Unlock()
	_, err := api.ReserveGuestDeviceID(ctx, existing)
	expectViewError(t, ErrBusy, err)
	if len(s.guestDeviceBindings.IDsInUse()) != 0 {
		t.Fatal("allocated while live-receiver capacity was exhausted")
	}
	advance(viewReceiverTTL)
	id, err := api.ReserveGuestDeviceID(ctx, existing)
	expectViewError(t, nil, err)
	s.mu.RLock()
	unreaped := len(s.guests.byToken) == maxGuestReceivers
	s.mu.RUnlock()
	if !unreaped {
		t.Fatal("reservation reaped leases rather than just counting live receivers")
	}
	bindings := s.guestDeviceBindings
	bindings.mu.Lock()
	for i := 1; i < maxDeviceBindings; i++ {
		// Fixture addresses are distinct and skip the actual random ID.
		n := 100000000 + i
		if strconv.Itoa(n) >= id {
			n++
		}
		bindings.byInstall[bindingKey(strconv.Itoa(i))] = strconv.Itoa(n)
	}
	bindings.mu.Unlock()
	again, err := api.ReserveGuestDeviceID(ctx, existing)
	expectViewError(t, nil, err)
	if again != id {
		t.Fatal("binding at capacity did not return the existing ID")
	}
	_, err = api.ReserveGuestDeviceID(ctx, newTestViewKey(t))
	expectViewError(t, ErrService, err)
	if len(bindings.IDsInUse()) != maxDeviceBindings {
		t.Fatal("allocation overflowed persistent binding capacity")
	}
}
