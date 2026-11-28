package hostedinvite

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

type streamProfile [3]byte

// RFC 6184 Table 5. For example, QA's constrained-baseline SPS may say
// 42c0 while Chrome advertises 42e0: the constraint_set2 flag is not a
// distinguishing bit for this sub-profile. Do not label Main/High as baseline.
func (p streamProfile) class() string {
	x, f := p[0], p[1]
	switch {
	case x == 0x42 && f&0x4f == 0x40, x == 0x4d && f&0x8f == 0x80, x == 0x58 && f&0xcf == 0xc0:
		return "constrained-baseline"
	case x == 0x42 && f&0x4f == 0, x == 0x58 && f&0xcf == 0x80:
		return "baseline"
	case x == 0x4d && f&0xaf == 0:
		return "main"
	case x == 0x64 && f == 0x0c:
		return "constrained-high"
	case x == 0x64 && f == 0:
		return "high"
	}
	return ""
}

func (p streamProfile) validLevel() bool {
	switch p[2] {
	case 10, 11, 12, 13, 20, 21, 22, 30, 31, 32, 40, 41, 42, 50, 51, 52, 60, 61, 62:
		return true
	}
	return false
}

func (p streamProfile) rank() int {
	// Level 1b (constraint_set3 on Baseline/Main/Extended) lies between 1 and 1.1.
	if p[2] == 11 && p[0] != 0x64 && p[1]&0x10 != 0 {
		return 21
	}
	return int(p[2]) * 2
}

// Real IDR access units contain the decoder configuration in front of VCL.
// This is a read-only probe of the Annex B bytes; no conversion or transcoding.
func keyProfile(au []byte) (streamProfile, bool) {
	var p streamProfile
	var sps, pps bool
	start := []byte{0, 0, 1}
	i := bytes.Index(au, start)
	for i >= 0 {
		nal := au[i+3:]
		n := bytes.Index(nal, start)
		if n >= 0 {
			nal = nal[:n]
		}
		if len(nal) == 0 || nal[0]&0x80 != 0 {
			return p, false
		}
		switch nal[0] & 31 {
		case 7:
			if len(nal) < 4 {
				return p, false
			}
			q := streamProfile(nal[1:4])
			if sps && q != p {
				return p, false
			}
			p, sps = q, true
		case 8:
			if len(nal) < 2 {
				return p, false
			}
			pps = true
		case 5:
			return p, len(nal) > 1 && sps && pps && p.class() != "" && p.validLevel()
		case 1, 2, 3, 4:
			return p, false
		}
		if n < 0 {
			break
		}
		i += 3 + n
	}
	return p, false
}

func attr(a []sdp.Attribute, key string) (value string, n int) {
	for _, v := range a {
		if v.Key == key {
			value = v.Value
			n++
		}
	}
	return
}

func attributesOK(a []sdp.Attribute, scope string) bool {
	candidates := 0
	for _, v := range a {
		switch v.Key {
		case "fingerprint", "setup", "ice-options", "ice-ufrag", "ice-pwd", "tls-id", "extmap-allow-mixed":
		case "group", "msid-semantic", "ice-lite":
			if scope != "session" {
				return false
			}
		case "candidate":
			candidates++
			if scope == "session" || candidates > 32 || !candidateOK(v.Value) {
				return false
			}
		case "end-of-candidates", "mid", "bundle-only":
			if scope == "session" {
				return false
			}
		case "recvonly", "rtcp", "rtcp-mux", "rtcp-mux-only", "rtcp-rsize", "rtpmap", "fmtp", "rtcp-fb", "extmap":
			if scope != "video" {
				return false
			}
		// Chrome 158 offers RFC 3611 receiver RTT reporting. It implies
		// neither another stream nor a data-channel capability. Ignore only
		// the single standard value observed, never a URL or vendor extension.
		case "rtcp-xr":
			if scope != "video" || v.Value != "rcvr-rtt=all" {
				return false
			}
			if _, n := attr(a, "rtcp-xr"); n != 1 {
				return false
			}
		case "sctp-port", "max-message-size", "sendrecv":
			if scope != "application" {
				return false
			}
		default:
			return false // no audio/source IDs, simulcast, negotiated channels, service URLs or commands
		}
	}
	return true
}

func candidateOK(value string) bool {
	f := strings.Fields(value)
	if len(f) < 8 || len(f) > 32 || len(f[0]) > 64 || f[1] != "1" || f[6] != "typ" {
		return false
	}
	if !strings.EqualFold(f[2], "udp") && !strings.EqualFold(f[2], "tcp") {
		return false
	}
	port, e := strconv.ParseUint(f[5], 10, 16)
	if e != nil || port == 0 {
		return false
	}
	if addr, e := netip.ParseAddr(f[4]); e != nil {
		if f[7] != "host" || !strings.HasSuffix(f[4], ".local") || !validDNS(f[4]) {
			return false
		}
	} else if addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
		return false
	}
	switch f[7] {
	case "host", "srflx", "relay", "prflx":
		return true
	}
	return false
}

func parseOffer(raw string, source streamProfile, info webnative.Info) (webrtc.RTPCodecParameters, error) {
	bad := webrtc.RTPCodecParameters{}
	if source.class() == "" || !source.validLevel() || !validInfo(info) {
		return bad, errInvalid
	}
	video, err := parseRecvOnly(raw)
	if err != nil {
		return bad, err
	}
	return chooseCodec(video, source, info)
}

// Native capture intentionally starts only after authenticating the offer.
// Choose a tier for the worst-case fitted geometry, then verify actual SPS,
// bitrate and frame rate again using the same checks before answering.
func offerTier(raw string) (proto.InviteVideoTier, error) {
	video, err := parseRecvOnly(raw)
	if err != nil {
		return 0, err
	}
	for _, tier := range []proto.InviteVideoTier{proto.Invite1080p60, proto.Invite720p30} {
		s := tier.Settings()
		level := byte(31)
		if tier == proto.Invite1080p60 {
			level = 42
		}
		_, err = chooseCodec(video, streamProfile{0x4d, 0, level}, webnative.Info{Width: s.Width, Height: s.Height, FPS: s.FPS, Kbps: s.Kbps})
		if err == nil {
			return tier, nil
		}
		if err != errMedia {
			return 0, err
		}
	}
	return 0, errMedia
}

func parseRecvOnly(raw string) (*sdp.MediaDescription, error) {
	var bad *sdp.MediaDescription
	if len(raw) == 0 || len(raw) > maxSDP {
		return bad, errInvalid
	}
	lines := 0
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		lines++
		if lines > 1024 || len(line) < 2 || len(line) > 4096 || line[1] != '=' || !strings.ContainsRune("vostmcba", rune(line[0])) || (lines == 1 && line != "v=0") {
			return bad, errInvalid
		}
		for i := range len(line) {
			if line[i] < 0x20 || line[i] > 0x7e {
				return bad, errInvalid
			}
		}
	}
	var d sdp.SessionDescription
	if d.UnmarshalString(raw) != nil || len(d.MediaDescriptions) != 2 || !attributesOK(d.Attributes, "session") {
		return bad, errInvalid
	}
	group, count := attr(d.Attributes, "group")
	bundle := strings.Fields(group)
	if count != 1 || len(bundle) != 3 || bundle[0] != "BUNDLE" || bundle[1] == bundle[2] {
		return bad, errInvalid
	}
	var video, data *sdp.MediaDescription
	mids := map[string]bool{}
	for _, md := range d.MediaDescriptions {
		m := md.MediaName
		if m.Port.Value < 0 || m.Port.Value > 65535 || m.Port.Range != nil || !attributesOK(md.Attributes, m.Media) {
			return bad, errInvalid
		}
		mid, n := attr(md.Attributes, "mid")
		if n != 1 || len(mid) > 32 || mid == "" || mids[mid] || !slices.Contains(bundle[1:], mid) {
			return bad, errInvalid
		}
		mids[mid] = true
		bo, n := attr(md.Attributes, "bundle-only")
		if n > 1 || bo != "" || (m.Port.Value == 0 && (n != 1 || mid == bundle[1])) {
			return bad, errInvalid
		}
		switch m.Media {
		case "video":
			if video != nil || strings.Join(m.Protos, "/") != "UDP/TLS/RTP/SAVPF" || len(m.Formats) == 0 || len(m.Formats) > 64 {
				return bad, errInvalid
			}
			if val, k := attr(md.Attributes, "recvonly"); k != 1 || val != "" {
				return bad, errInvalid
			}
			if val, k := attr(md.Attributes, "rtcp-mux"); k != 1 || val != "" {
				return bad, errInvalid
			}
			video = md
		case "application":
			if data != nil || strings.Join(m.Protos, "/") != "UDP/DTLS/SCTP" || !slices.Equal(m.Formats, []string{"webrtc-datachannel"}) {
				return bad, errInvalid
			}
			v, k := attr(md.Attributes, "sctp-port")
			port, e := strconv.ParseUint(v, 10, 16)
			if k != 1 || e != nil || port == 0 {
				return bad, errInvalid
			}
			v, k = attr(md.Attributes, "sendrecv")
			if k > 1 || v != "" {
				return bad, errInvalid
			}
			data = md
		default:
			return bad, errInvalid
		}
	}
	if video == nil || data == nil {
		return bad, errInvalid
	}
	return video, nil
}

func chooseCodec(video *sdp.MediaDescription, source streamProfile, info webnative.Info) (webrtc.RTPCodecParameters, error) {
	bad := webrtc.RTPCodecParameters{}
	formats := make(map[string]bool)
	types, params := map[string]string{}, map[string]string{}
	for _, pt := range video.MediaName.Formats {
		if _, e := strconv.ParseUint(pt, 10, 7); e != nil || formats[pt] {
			return bad, errInvalid
		}
		formats[pt] = true
	}
	for _, a := range video.Attributes {
		if a.Key != "rtpmap" && a.Key != "fmtp" {
			continue
		}
		pt, val, ok := strings.Cut(a.Value, " ")
		if !ok || val == "" || !formats[pt] {
			return bad, errInvalid
		}
		dst := types
		if a.Key == "fmtp" {
			dst = params
		}
		if dst[pt] != "" {
			return bad, errInvalid
		}
		dst[pt] = val
	}
	for _, pt := range video.MediaName.Formats {
		if !strings.EqualFold(types[pt], "H264/90000") {
			continue
		}
		f, ok := fmtParams(params[pt])
		if !ok {
			return bad, errInvalid
		}
		if f["packetization-mode"] != "1" {
			continue
		}
		pid, err := hex.DecodeString(f["profile-level-id"])
		if err != nil || len(pid) != 3 {
			continue
		}
		remote := streamProfile(pid)
		ceiling, ok := recvLevel(remote, f)
		if !ok || source.class() != remote.class() || source.rank() > ceiling.rank() || !fitsVideo(ceiling, f, info) {
			continue
		}
		n, _ := strconv.Atoi(pt)
		// Preserve the offered, RFC-equivalent subprofile (e.g. native 4d40
		// and browser 4d00 are both Main); describe the real sender LEVEL.
		// Pion matches the first two profile bytes literally, unlike Table 5.
		sending := remote
		sending[2] = source[2]
		if source[2] == 11 && sending[0] != 0x64 {
			sending[1] = sending[1]&^0x10 | source[1]&0x10 // 1.1 vs 1b
		}
		line := "packetization-mode=1;profile-level-id=" + hex.EncodeToString(sending[:])
		if f["level-asymmetry-allowed"] == "1" {
			line += ";level-asymmetry-allowed=1"
		}
		return webrtc.RTPCodecParameters{PayloadType: webrtc.PayloadType(n), RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: line, RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}}}, nil
	}
	return bad, errMedia
}

func fmtParams(line string) (map[string]string, bool) {
	f := map[string]string{}
	for part := range strings.SplitSeq(line, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		k = strings.ToLower(k)
		if !ok || k == "" || v == "" || f[k] != "" {
			return nil, false
		}
		f[k] = v
	}
	return f, true
}

// RFC 6184 §8.1: max-recv-level is profile-iop and level_idc (two hex
// bytes), not a decimal number. Without an explicit receive declaration,
// level-asymmetry-allowed=1 alone never lifts the default receiver ceiling.
func recvLevel(remote streamProfile, f map[string]string) (streamProfile, bool) {
	if !remote.validLevel() || remote.class() == "" {
		return remote, false
	}
	s, hasMax := f["max-recv-level"]
	if !hasMax {
		return remote, true
	}
	b, e := hex.DecodeString(s)
	if e != nil || len(b) != 2 {
		return remote, false
	}
	maxRecv := streamProfile{remote[0], b[0], b[1]}
	if !maxRecv.validLevel() || maxRecv.class() != remote.class() || maxRecv.rank() < remote.rank() {
		return remote, false
	}
	if f["level-asymmetry-allowed"] == "1" {
		return maxRecv, true
	}
	return remote, true // conservative symmetric interoperability
}

// MaxFS / MaxMBPS / MaxBR (kbps for Baseline/Main; High permits more).
// We conservatively use the Main bitrate limit for all accepted profiles.
func fitsVideo(p streamProfile, f map[string]string, info webnative.Info) bool {
	fs, mbps, kbps := 0, 0, 0
	switch p[2] {
	case 10:
		fs, mbps, kbps = 99, 1485, 64
	case 11:
		fs, mbps, kbps = 396, 3000, 192
		if p.rank() == 21 {
			fs, mbps, kbps = 99, 1485, 128
		}
	case 12:
		fs, mbps, kbps = 396, 6000, 384
	case 13, 20:
		fs, mbps, kbps = 396, 11880, 768
		if p[2] == 20 {
			kbps = 2000
		}
	case 21:
		fs, mbps, kbps = 792, 19800, 4000
	case 22:
		fs, mbps, kbps = 1620, 20250, 4000
	case 30:
		fs, mbps, kbps = 1620, 40500, 10000
	case 31:
		fs, mbps, kbps = 3600, 108000, 14000
	case 32:
		fs, mbps, kbps = 5120, 216000, 20000
	case 40, 41:
		fs, mbps, kbps = 8192, 245760, 20000
		if p[2] == 41 {
			kbps = 50000
		}
	case 42:
		fs, mbps, kbps = 8704, 522240, 50000
	default:
		// Our sender never needs more than 4.2. Do not overclaim higher levels.
		if p[2] < 50 || !p.validLevel() {
			return false
		}
		fs, mbps, kbps = 8704, 522240, 50000
	}
	w, h := (info.Width+15)/16, (info.Height+15)/16
	blocks := w * h
	return w*w <= 8*fs && h*h <= 8*fs && blocks <= fs && blocks*info.FPS <= mbps && info.Kbps <= kbps &&
		fitsLimit(f, "max-fs", blocks) && fitsLimit(f, "max-mbps", blocks*info.FPS) && fitsLimit(f, "max-br", info.Kbps)
}

func fitsLimit(f map[string]string, key string, n int) bool {
	s, ok := f[key]
	if !ok {
		return true
	}
	v, e := strconv.ParseUint(s, 10, 32)
	return e == nil && uint64(n) <= v
}
