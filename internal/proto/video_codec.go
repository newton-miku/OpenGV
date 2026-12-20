package proto

import "encoding/binary"

// Only peers advertising DesktopCodecsV1 (LAN) or explicitly answering
// PublicVideoV1 (admitted public desktop) accept tagged access units.
// AVC retains its Annex B representation, including after a fallback.
const (
	CtrlVideoAVC      = 63
	HEVC         byte = 1
	AV1          byte = 2
)

// A fixed, post-setup CtrlClientInfo reply, not an identity update. Keep
// this distinct from gameLayoutV1. A zero mask still opts into the final
// frame watermark; it never opts into LAN fragment retransmission.
const publicVideoPrefix = `{"publicVideoV1":true,"desktopCodecsV1":`

func PublicVideoReply(mask byte) []byte {
	return Blob(append([]byte(publicVideoPrefix), '0'+(mask&(HEVC|AV1)), '}'))
}

func ParsePublicVideoReply(payload []byte) (byte, bool) {
	const n = len(publicVideoPrefix) + 2
	if len(payload) != 4+n || binary.LittleEndian.Uint32(payload) != uint32(n) ||
		string(payload[4:len(payload)-2]) != publicVideoPrefix || payload[len(payload)-1] != '}' {
		return 0, false
	}
	mask := payload[len(payload)-2] - '0'
	if mask > HEVC|AV1 {
		return 0, false
	}
	return mask, true
}

func PackVideo(codec byte, key bool, data []byte) []byte {
	if codec == 0 {
		return data
	}
	if key {
		codec |= 128
	}
	return append([]byte{'O', 'G', 'V', 1, codec}, data...)
}
func UnpackVideo(data []byte) (codec byte, key bool, body []byte) {
	if len(data) >= 3 && string(data[:3]) == "OGV" {
		if len(data) <= 5 || data[3] != 1 {
			return 0, false, nil
		}
		codec = data[4] & 127
		if codec != HEVC && codec != AV1 {
			return 0, false, nil
		}
		return codec, data[4]&128 != 0, data[5:]
	}
	return 0, HasAnnexBIDR(data), data
}
