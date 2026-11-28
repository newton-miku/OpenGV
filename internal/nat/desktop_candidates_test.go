package nat

import (
	"strings"
	"testing"
)

// The inventory counts only candidate attributes of one signed description.
// These are the shapes Pion emits; a relay line must never read as direct.
func TestCountLocalCandidates(t *testing.T) {
	sdp := strings.Join([]string{
		"v=0",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
		"a=candidate:1 1 udp 2130706431 192.168.1.20 51234 typ host",
		"a=candidate:2 1 udp 1694498815 203.0.113.9 51234 typ srflx raddr 192.168.1.20 rport 51234",
		"a=candidate:3 1 udp 1694498815 203.0.113.9 60001 typ prflx raddr 192.168.1.20 rport 51234",
		"a=candidate:4 1 udp 16777215 198.51.100.7 49152 typ relay raddr 203.0.113.9 rport 60001",
		"a=candidate:5 1 udp 2130706431 2001:db8::20 51235 typ host",
	}, "\r\n")
	got := countLocalCandidates(sdp)
	want := LocalCandidateSet{Host: 2, ServerReflexive: 1, PeerReflexive: 1, Relay: 1, IPv4: 4, IPv6: 1}
	if got != want {
		t.Fatalf("inventory = %+v, want %+v", got, want)
	}
	if got.Reflexive() != 2 {
		t.Fatalf("reflexive = %d, want 2", got.Reflexive())
	}
}

// A description without candidates, or with an unknown type, adds nothing.
func TestCountLocalCandidatesEmpty(t *testing.T) {
	for _, sdp := range []string{"", "v=0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n"} {
		if got := countLocalCandidates(sdp); got != (LocalCandidateSet{}) {
			t.Fatalf("inventory for %q = %+v", sdp, got)
		}
	}
	unknown := "a=candidate:2 1 udp 1 192.0.2.1 1 typ unknown\r\n"
	if got := countLocalCandidates(unknown); got != (LocalCandidateSet{}) {
		t.Fatalf("unknown candidate type counted: %+v", got)
	}
}
