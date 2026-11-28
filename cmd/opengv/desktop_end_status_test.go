package main

import (
	"errors"
	"testing"

	"opengv/internal/nat"
)

// A failed direct setup is described with what this host signed: host-only
// means no public mapping was observed locally, not that the peer is at fault.
func TestDirectSetupReason(t *testing.T) {
	cases := []struct {
		name   string
		direct bool
		set    nat.LocalCandidateSet
		want   sessionEndReason
	}{
		{"host only strict", true, nat.LocalCandidateSet{Host: 2, IPv4: 2}, sessionEndICENoReflexive},
		{"reflexive strict", true, nat.LocalCandidateSet{Host: 1, ServerReflexive: 1, IPv4: 2}, sessionEndICESetupFailed},
		{"peer reflexive strict", true, nat.LocalCandidateSet{Host: 1, PeerReflexive: 1, IPv6: 2}, sessionEndICESetupFailed},
		{"relay only strict", true, nat.LocalCandidateSet{Relay: 1, IPv4: 1}, sessionEndICESetupFailed},
		{"host only default", false, nat.LocalCandidateSet{Host: 2, IPv4: 2}, sessionEndICESetupFailed},
		{"nothing gathered", true, nat.LocalCandidateSet{}, sessionEndICESetupFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := directSetupReason(tc.direct, tc.set); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
			if tc.want.notice() == "" {
				t.Fatalf("reason %q has no notice", tc.want)
			}
		})
	}
}

// A missing candidate set keeps its own category even when wrapped as a setup
// failure, and the new category survives the same unwrapping.
func TestDesktopEndBeforeRenderOrder(t *testing.T) {
	noCandidates := &desktopSetupFailure{sessionEndICESetupFailed, nat.ErrDesktopNoCandidates}
	if got := desktopEndBeforeRender(noCandidates); got != sessionEndICENoCandidates {
		t.Fatalf("no candidates mapped to %q", got)
	}
	noReflexive := &desktopSetupFailure{sessionEndICENoReflexive, errors.New("link failed")}
	if got := desktopEndBeforeRender(noReflexive); got != sessionEndICENoReflexive {
		t.Fatalf("no reflexive mapped to %q", got)
	}
	if got := desktopEndBeforeRender(errors.New("unrelated")); got != "" {
		t.Fatalf("unrelated error mapped to %q", got)
	}
}
