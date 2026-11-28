package proto

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Same checked-in synthetic fixture used by the WebCrypto viewer tests.
func TestCompactInviteVector(t *testing.T) {
	b, err := os.ReadFile("../../tools/hosted-invite-ui/compact-vector.json")
	var v struct{ Fragment, Room, Ticket, Key string }
	if err != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid shared test vector")
	}
	p, ok := ParseInviteFragment(v.Fragment)
	if !ok || len(v.Fragment) != 46 || p.Room != v.Room || p.Ticket != v.Ticket || base64.RawURLEncoding.EncodeToString(p.Key[:]) != v.Key {
		t.Fatal("compact invite derivation mismatch")
	}
	legacy := "#r=" + v.Room + "&t=" + v.Ticket + "&k=" + v.Key
	if p.LegacyFragment() != legacy {
		t.Fatal("different v1 expansion")
	}
	if old, ok := ParseInviteFragment(legacy); !ok || old != p {
		t.Fatal("different v1 endpoint material")
	}
	for _, invalid := range []string{"", v.Fragment + "=", v.Fragment[:45], v.Fragment[:45] + "x", v.Fragment + "\n", strings.Replace(v.Fragment, ".", "%2E", 1), "#3." + v.Fragment[3:], "?" + v.Fragment[1:], "https://fixture.invalid/" + v.Fragment, v.Fragment + "&k=" + v.Key, legacy + "&t=" + v.Ticket, strings.Replace(legacy, "&t=", "&r=", 1), legacy[:116] + "B"} {
		if _, ok := ParseInviteFragment(invalid); ok {
			t.Fatal("accepted non-canonical fragment")
		}
	}
}

func TestCompactInviteFreshSeeds(t *testing.T) {
	room := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	a, pa, err := NewCompactInvite(room)
	if err != nil {
		t.Fatal("could not create invitation")
	}
	b, pb, err := NewCompactInvite(room) // Fresh S even if a peer repeats R.
	if err != nil || a == b || pa.Room != room || pb.Room != room || pa.Ticket == pb.Ticket || pa.Key == pb.Key {
		t.Fatal("new invitation did not bind fresh private material to its assigned room")
	}
	for fragment, want := range map[string]InviteParts{a: pa, b: pb} {
		got, ok := ParseInviteFragment(fragment)
		if !ok || len(fragment) != 46 || !strings.HasPrefix(fragment, "#2.") || got != want {
			t.Fatal("new invitation does not round trip")
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(a[3:])
	if err != nil || len(raw) != 32 {
		t.Fatal("unexpected compact layout")
	}
	raw[31] ^= 1 // Holding the private S fixed but changing broker R changes T and K.
	other, ok := ParseInviteFragment("#2." + base64.RawURLEncoding.EncodeToString(raw))
	clear(raw)
	if !ok || other.Room == pa.Room || other.Ticket == pa.Ticket || other.Key == pa.Key {
		t.Fatal("token derivation is not bound to the broker room")
	}
	if _, _, err := NewCompactInvite(room + "="); err == nil {
		t.Fatal("accepted invalid room")
	}
}
