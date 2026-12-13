package proto

// Only peers advertising DesktopCodecsV1 accept tagged access units.
// AVC retains its Annex B representation, including after a fallback.
const (
	CtrlVideoAVC      = 63
	HEVC         byte = 1
	AV1          byte = 2
)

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
