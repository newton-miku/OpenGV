package nat

import (
	"errors"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// A separate authenticated domain makes a strict desktop offer unusable by
// a peer that only understands the default desktop transport.
const desktopDirectSignalDomain = "OpenGV paired desktop direct / 1"

var (
	ErrDesktopICEPolicyMismatch = errors.New("desktop ICE connection policy mismatch")
	ErrDesktopNonDirectPath     = errors.New("desktop ICE connection does not use a direct UDP path")
	errDesktopDirectOptions     = errors.New("direct-only desktop requires STUN without TURN")
)

func desktopSignalDomainFor(directOnly bool) string {
	if directOnly {
		return desktopDirectSignalDomain
	}
	return desktopSignalDomain
}

func validateDirectDesktopOptions(options ProbeOptions) error {
	if options.RelayOnly {
		return errDesktopDirectOptions
	}
	count := 0
	for _, server := range options.ICEServers {
		if server.Username != "" || server.Credential != nil {
			return errDesktopDirectOptions
		}
		for _, url := range server.URLs {
			address, ok := strings.CutPrefix(url, "stun:")
			if !ok || address == "" {
				return errDesktopDirectOptions
			}
			count++
		}
	}
	if count == 0 {
		return errDesktopDirectOptions
	}
	return nil
}

// ValidateDesktopOffer checks the invitation-bound offer before the receiver
// fetches discovery servers or requests relay credentials. It does no I/O.
func ValidateDesktopOffer(key ProbeKey, offer string, directOnly bool) error {
	_, err := openDesktopSignal(key, offer, "offer", "", directOnly)
	return err
}

func openDesktopSignal(key ProbeKey, signal, kind, id string, directOnly bool) (probeSignal, error) {
	now := time.Now()
	remote, err := openPairedSignal(key, desktopSignalDomainFor(directOnly), signal, kind, id, now)
	if err != nil {
		// Distinguish an authenticated policy mismatch from invalid signaling.
		if _, otherErr := openPairedSignal(key, desktopSignalDomainFor(!directOnly), signal, kind, id, now); otherErr == nil {
			return probeSignal{}, ErrDesktopICEPolicyMismatch
		}
		return probeSignal{}, err
	}
	if !desktopOnlySDP(remote.SDP) {
		return probeSignal{}, errDesktopMessage
	}
	if directOnly {
		if err := validateDirectDesktopSDP(remote.SDP); err != nil {
			return probeSignal{}, err
		}
	}
	return remote, nil
}

func validateDirectDesktopSDP(raw string) error {
	desc := webrtc.SessionDescription{SDP: raw}
	parsed, err := desc.Unmarshal()
	if err != nil || len(parsed.MediaDescriptions) != 1 {
		return errDesktopMessage
	}
	// The paired data channel uses candidates in its sole media section.
	for _, attr := range parsed.Attributes {
		if attr.Key == "candidate" {
			return errDesktopMessage
		}
	}
	count := 0
	for _, attr := range parsed.MediaDescriptions[0].Attributes {
		if attr.Key != "candidate" {
			continue
		}
		candidate, err := ice.UnmarshalCandidate(attr.Value)
		if err != nil {
			return errDesktopMessage
		}
		if !candidate.NetworkType().IsUDP() || candidate.Type() == ice.CandidateTypeRelay {
			return ErrDesktopNonDirectPath
		}
		count++
	}
	if count == 0 {
		return ErrDesktopNoCandidates
	}
	return nil
}

func desktopDirectPair(pair *webrtc.ICECandidatePair) bool {
	direct := func(c *webrtc.ICECandidate) bool {
		if c == nil || c.Protocol != webrtc.ICEProtocolUDP {
			return false
		}
		switch c.Typ {
		case webrtc.ICECandidateTypeHost, webrtc.ICECandidateTypeSrflx, webrtc.ICECandidateTypePrflx:
			return true
		default:
			return false
		}
	}
	return pair != nil && direct(pair.Local) && direct(pair.Remote)
}
