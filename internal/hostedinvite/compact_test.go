package hostedinvite

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"opengv/internal/proto"
)

func TestCompactNegotiationAndConsent(t *testing.T) {
	for _, which := range []string{"denied", "bad-proof", "different-room", "different-ticket"} {
		t.Run(which, func(t *testing.T) {
			var called atomic.Int32
			b := startBroker(t, func(_ context.Context, waiting func()) (Media, error) {
				called.Add(1)
				waiting()
				return nil, errDenied // Local receiver declined. No approve or media activation.
			})
			if b.ws.Request().Header.Get("X-OpenGV-Invite-Format") != "2" || b.ws.Request().URL.RequestURI() != "/v1/host" {
				t.Fatal("missing non-secret header or unexpected request target")
			}
			b.send(t, map[string]string{"type": "prepare2", "room": fixtureRoom})
			m := b.next(t, "register2")
			if !m.is("type", "ticket") {
				t.Fatal("registration contained client-selected room or endpoint secrets")
			}
			r, ticket := fixtureRoom, m.str("ticket")
			if which == "different-room" {
				r = rawURL.EncodeToString(make([]byte, 16))
			}
			if which == "different-ticket" {
				ticket = fixtureTicket
			}
			b.send(t, map[string]any{"type": "created", "room": r, "ticket": ticket, "ttl": 300})
			if strings.HasPrefix(which, "different-") {
				b.ended(t, "invalid", errInvalid)
				if called.Load() != 0 {
					t.Fatal("mismatched registration invoked native acquisition")
				}
				return
			}
			ev := receiveWithin(t, b.events)
			fragment, ok := strings.CutPrefix(ev.URL, fixtureBase)
			if !ok || ev.State != "invited" || ev.Done == nil || !strings.HasPrefix(fragment, "#2.") || len(fragment) != 46 || called.Load() != 0 {
				t.Fatal("unexpected compact invitation or premature local acquisition")
			}
			b.inviteDone = ev.Done
			parts, ok := proto.ParseInviteFragment(fragment)
			payload, encodingOK := tokenBytes(fragment[3:], 32)
			if !ok || !encodingOK || parts.Room != r || parts.Ticket != ticket || r == rawURL.EncodeToString(payload[:16]) || ticket == rawURL.EncodeToString(parts.Key[:]) {
				t.Fatal("registration does not match independent endpoint material")
			}
			clear(payload)
			defer clear(parts.Key[:])
			proof := rawURL.EncodeToString(mac(parts.Key[:], "join", r, ""))
			if which == "bad-proof" {
				proof = rawURL.EncodeToString(mac([]byte(ticket), "join", r, ""))
			}
			b.send(t, map[string]string{"type": "joined", "proof": proof})
			if which == "bad-proof" {
				b.ended(t, "invalid", errInvalid)
				if called.Load() != 0 {
					t.Fatal("unproved compact join invoked native acquisition")
				}
				return
			}
			if ev := receiveWithin(t, b.events); ev.State != "waiting" || ev.URL != "" || called.Load() != 1 {
				t.Fatal("missing local admission phase")
			}
			b.ended(t, "denied", errDenied)
			if end := b.next(t, "end"); !end.is("type", "reason") || end.str("reason") != "denied" {
				t.Fatal("denied session approved or emitted private data")
			}
		})
	}
}
