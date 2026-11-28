package invitesignal

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestCompactOptInKeepsLegacyCreation(t *testing.T) {
	for _, tc := range []struct {
		name, capability string
		enabled          bool
	}{
		{"old-host-enabled-broker", "", true},
		{"new-host-default-broker", "2", false},
		{"unsupported-format", "3", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			c.CompactInvites = tc.enabled
			x := startLocal(t, c, true)
			h := x.dialFormat(t, host, tc.capability)
			send(t, h, outbound{Type: "create"})
			m := readKind(t, h, "created")
			if !canonicalToken(m.Room, 16) || !canonicalToken(m.Ticket, 32) {
				t.Fatal("legacy create shape changed")
			}
			_ = joinWS(t, x, h, m)
		})
	}
}

func TestCompactRegisteredOnceAndSameViewerGate(t *testing.T) {
	c := testConfig()
	c.CompactInvites = true
	x := startLocal(t, c, true)
	registration := outbound{Type: "register2", Ticket: fixtureToken(32, 2)}
	h := x.dialFormat(t, host, "2")
	send(t, h, outbound{Type: "create"})
	fresh := readKind(t, h, "prepare2")
	if !canonicalToken(fresh.Room, 16) || fresh != (outbound{Type: "prepare2", Room: fresh.Room}) {
		t.Fatal("prepare must contain only the broker-assigned room")
	}
	send(t, h, registration)
	created := readKind(t, h, "created")
	if created.Room != fresh.Room || created.Ticket != registration.Ticket || created.TTL <= 0 {
		t.Fatal("wrong confirmation")
	}
	x.b.mu.Lock()
	r := x.b.rooms[created.Room]
	digestOnly := r != nil && r.ticket == sha256.Sum256([]byte(registration.Ticket))
	x.b.mu.Unlock()
	if !digestOnly {
		t.Fatal("room did not retain the expected ticket digest")
	}
	v := joinWS(t, x, h, created) // Original owner still receives the one-time claim.
	replay := x.dial(t, viewer)
	send(t, replay, outbound{Type: "join", Room: created.Room, Ticket: created.Ticket, Proof: fixtureToken(32, 3)})
	expectWSend(t, replay, "invalid")
	send(t, h, outbound{Type: "end", Reason: "denied"})
	expectWSend(t, h, "denied")
	expectWSend(t, v, "denied")
	// Old invite material cannot be re-registered after the original room dies.
	h2 := x.dialFormat(t, host, "2")
	send(t, h2, outbound{Type: "create"})
	replacement := readKind(t, h2, "prepare2")
	if !canonicalToken(replacement.Room, 16) || replacement.Room == created.Room {
		t.Fatal("broker reused a closed room ID")
	}
	send(t, h2, registration) // Even submitting the exact same old ticket cannot choose old R.
	second := readKind(t, h2, "created")
	if second.Room != replacement.Room || second.Ticket != created.Ticket {
		t.Fatal("replacement registration did not use the new broker-assigned room")
	}
	stale := x.dial(t, viewer)
	send(t, stale, outbound{Type: "join", Room: created.Room, Ticket: created.Ticket, Proof: fixtureToken(32, 3)})
	expectWSend(t, stale, "invalid")
	chooser := x.dialFormat(t, host, "2")
	send(t, chooser, outbound{Type: "create"})
	readKind(t, chooser, "prepare2")
	send(t, chooser, outbound{Type: "register2", Room: created.Room, Ticket: created.Ticket})
	expectWSend(t, chooser, "invalid") // Not even the owner may specify a room ID.
	_ = joinWS(t, x, h2, second)
}

func TestCompactRegisterRequiresExactPhaseAndSchema(t *testing.T) {
	c := testConfig()
	c.CompactInvites = true
	x := startLocal(t, c, true)
	m := outbound{Type: "register2", Ticket: fixtureToken(32, 2)}
	for _, side := range []role{host, viewer} {
		p := x.dialFormat(t, side, "2")
		send(t, p, m) // Without a successful create → prepare2, register2 is invalid.
		expectWSend(t, p, "invalid")
	}
	for _, extra := range []string{"room", "seed", "key", "proof", "url"} {
		body, err := json.Marshal(map[string]string{"type": "register2", "ticket": m.Ticket, extra: "synthetic"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeMessage(body); err != errInvalid {
			t.Fatal("registration accepted an additional field")
		}
	}
}

func TestCompactPrepareCannotExtendFirstDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := stateSetup(t, testConfig())
		defer x.close()
		p := x.socket(t, host, "127.0.0.1")
		p.compact = true
		time.Sleep(firstFrameTTL / 2)
		x.b.handle(p, inbound{kind: "create"})
		pull(t, p, "prepare2")
		time.Sleep(firstFrameTTL / 2)
		synctest.Wait()
		expectEnd(t, p, "expired")
		if len(x.b.rooms) != 0 {
			t.Fatal("prepare issued a room without registration")
		}
	})
}
