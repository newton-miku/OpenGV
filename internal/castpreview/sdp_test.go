package castpreview

import (
	"strings"
	"testing"
)

const crlf = "\r\n"
const mVideo = "m=video 9 UDP/TLS/RTP/SAVPF 96 97"

// Media-policy fixtures only, not a real endpoint or an ICE connectivity test.
func testSDP(dir string) string {
	return strings.Join([]string{
		"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "t=0 0",
		"a=group:BUNDLE 0", "a=msid-semantic: WMS *", mVideo,
		"c=IN IP4 0.0.0.0", "a=mid:0", "a=" + dir, "a=rtcp-mux",
		"a=rtpmap:96 VP8/90000", "a=rtpmap:97 rtx/90000", "a=fmtp:97 apt=96",
		"a=ice-options:trickle", "a=candidate:1 1 UDP 1 fixture.local 5000 typ host",
		"a=end-of-candidates", "",
	}, crlf)
}

func TestDirectionalVideoPolicy(t *testing.T) {
	offer, answer := testSDP("recvonly"), testSDP("sendonly")
	change := func(from, to string) string { return strings.Replace(offer, from, to, 1) }
	cases := []struct {
		name, sdp, dir string
		want           bool
	}{
		{"viewer offer", offer, "recvonly", true},
		{"owner answer", answer, "sendonly", true},
		{"line feeds", strings.ReplaceAll(offer, crlf, "\n"), "recvonly", true},
		{"no final newline", strings.TrimSuffix(offer, crlf), "recvonly", true},
		{"TCP RTP", change("UDP/TLS/RTP/SAVPF", "TCP/TLS/RTP/SAVPF"), "recvonly", true},
		{"direction repeated at session and media scopes", change(mVideo, "a=recvonly"+crlf+mVideo), "recvonly", true},
		{"wrong answer direction", offer, "sendonly", false},
		{"wrong offer direction", answer, "recvonly", false},
		{"two way", change("a=recvonly", "a=sendrecv"), "recvonly", false},
		{"inactive", change("a=recvonly", "a=inactive"), "recvonly", false},
		{"default sendrecv", change("a=recvonly"+crlf, ""), "recvonly", false},
		{"ambiguous session default", change(mVideo, "a=sendrecv"+crlf+mVideo), "recvonly", false},
		{"same media direction twice", offer + "a=recvonly" + crlf, "recvonly", false},
		{"second media direction", offer + "a=sendonly" + crlf, "recvonly", false},
		{"malformed direction", change("a=recvonly", "a=recvonly:yes"), "recvonly", false},
		{"audio only", change("m=video", "m=audio"), "recvonly", false},
		{"audio appended disabled", offer + "m=audio 0 UDP/TLS/RTP/SAVPF 111" + crlf, "recvonly", false},
		{"second video", offer + mVideo + crlf, "recvonly", false},
		{"application data", offer + "m=application 9 UDP/DTLS/SCTP webrtc-datachannel" + crlf, "recvonly", false},
		{"data attribute", offer + "a=sctp-port:5000" + crlf, "recvonly", false},
		{"data transport", change("UDP/TLS/RTP/SAVPF", "UDP/DTLS/SCTP"), "recvonly", false},
		{"disabled video", change("video 9", "video 0"), "recvonly", false},
		{"bad port", change("video 9", "video 65536"), "recvonly", false},
		{"missing RTP format", change("SAVPF 96 97", "SAVPF"), "recvonly", false},
		{"malformed RTP format", change("SAVPF 96 97", "SAVPF video"), "recvonly", false},
		{"missing video", "v=0" + crlf + "a=recvonly" + crlf, "recvonly", false},
		{"second version", offer + "v=0" + crlf, "recvonly", false},
		{"bad version", change("v=0", "v=1"), "recvonly", false},
		{"bare carriage return", change("a=recvonly", "a=recvonly"+"\r"+"a=sendonly"), "recvonly", false},
		{"control", change("s=-", "s="+"\u0000"), "recvonly", false},
		{"unsupported policy", offer, "sendrecv", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := videoSDP(tc.sdp, tc.dir); got != tc.want {
				t.Fatalf("accepted = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSDPSizeBoundary(t *testing.T) {
	base := testSDP("recvonly") + "i="
	limit := base + strings.Repeat("x", maxSDPBytes-len(base))
	if !videoSDP(limit, "recvonly") || videoSDP(limit+"x", "recvonly") {
		t.Fatal("wrong SDP size boundary")
	}
}
