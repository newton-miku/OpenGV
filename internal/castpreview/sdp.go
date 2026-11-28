package castpreview

import (
	"strconv"
	"strings"
	"unicode"
)

const maxSDPBytes = 64 << 10

// videoSDP checks only the media policy. JSEP in the two browsers still validates
// codecs, ICE, fingerprints, and the offer/answer pairing. Non-trickle clients
// may still advertise ice-options:trickle after gathering their complete SDP.
func videoSDP(sdp, direction string) bool {
	if len(sdp) == 0 || len(sdp) > maxSDPBytes || (direction != "recvonly" && direction != "sendonly") {
		return false
	}
	var version, media, sessionDir, mediaDir bool
	for raw := range strings.SplitSeq(strings.TrimSuffix(sdp, "\n"), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if len(line) < 2 || line[0] < 'a' || line[0] > 'z' || line[1] != '=' {
			return false
		}
		if strings.IndexFunc(line, func(r rune) bool { return unicode.IsControl(r) || (unicode.IsSpace(r) && r != ' ') }) >= 0 {
			return false
		}
		if !version {
			if line != "v=0" {
				return false
			}
			version = true
			continue
		}
		value := line[2:]
		switch line[0] {
		case 'v':
			return false
		case 'm':
			if media || !activeVideo(value) {
				return false
			}
			media = true
		case 'a':
			name, _, hasValue := strings.Cut(value, ":")
			if name == "" || strings.Contains(name, " ") {
				return false
			}
			switch strings.ToLower(name) {
			case "sendrecv", "sendonly", "recvonly", "inactive":
				// Reject ambiguous scopes/duplicates and malformed variants rather than
				// relying on the browsers choosing the same effective direction.
				if hasValue || name != direction {
					return false
				}
				if media {
					if mediaDir {
						return false
					}
					mediaDir = true
				} else {
					if sessionDir {
						return false
					}
					sessionDir = true
				}
			case "sctp-port", "sctpmap", "dcmap", "dcsa", "max-message-size":
				return false
			}
		}
	}
	// A JSEP browser offers/answers with an explicit media-level direction. Do not
	// accept the implicit sendrecv default or guess how it handles inheritance.
	return media && mediaDir
}

func activeVideo(value string) bool {
	f := strings.Fields(value)
	if len(f) < 4 || f[0] != "video" {
		return false
	}
	port, err := strconv.ParseUint(f[1], 10, 16)
	if err != nil || port == 0 {
		return false
	}
	if f[2] != "UDP/TLS/RTP/SAVPF" && f[2] != "TCP/TLS/RTP/SAVPF" {
		return false
	}
	for _, pt := range f[3:] {
		if _, err := strconv.ParseUint(pt, 10, 7); err != nil {
			return false
		}
	}
	return true
}
