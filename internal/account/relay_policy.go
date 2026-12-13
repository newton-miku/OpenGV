package account

import (
	"errors"
	"net/http"
	"strconv"
)

const (
	relayMaxKbpsHeader = "X-OpenGV-Relay-Max-Kbps"
	minRelayKbps       = 1_000
	maxRelayKbps       = 200_000
	bytesPerKilobit    = 1_000 / 8
)

// RelayBandwidth advertises a per-session ceiling. The embedded relay also
// shares this budget between simultaneous allocations of one principal.
// Its zero value leaves grants unchanged; it does not imply unlimited TURN.
type RelayBandwidth struct{ maxKbps uint32 }

// Kbps is the ceiling announced to a receiver, in decimal kilobits per second.
func (b RelayBandwidth) Kbps() uint32 { return b.maxKbps }

// ParseRelayBandwidth accepts the same unit as coturn max-bps: bytes/second,
// separately for each direction. Reject values outside the supported encoder
// range before rounding. Round down, never above the physical ceiling.
func ParseRelayBandwidth(bytesPerSecond string) (RelayBandwidth, error) {
	n, ok := decimalRelayRate(bytesPerSecond)
	if !ok || (n != 0 && (n < minRelayKbps*bytesPerKilobit || n > maxRelayKbps*bytesPerKilobit)) {
		return RelayBandwidth{}, errors.New("--max-bps 须为十进制字节/秒：0（不宣告）或 125000..25000000（1..200 Mbps）")
	}
	return RelayBandwidth{maxKbps: uint32(n / bytesPerKilobit)}, nil
}

func decimalRelayRate(raw string) (uint64, bool) {
	n, err := strconv.ParseUint(raw, 10, 32)
	return n, err == nil && strconv.FormatUint(n, 10) == raw
}

// The pair handler has checked the exact login and scope and still holds s.mu.
// Only the admitted source of the media gets operator metadata. Never copy a
// request header, invitation body or the controller's declared target here.
func (s *Server) receiverGrantResponse(v *viewExchange, key tokenHash, body any) viewResponse {
	out := viewJSON(body)
	if v.admitted && key == v.receiver {
		out.relayMaxKbps = s.relayBandwidth.Kbps()
	}
	return out
}

// Keep the JSON body byte-compatible with strict old clients. Read only a
// successful broker grant response, never an ICE signal or a peer payload.
func readRelayGrantHeader(h http.Header, output any) error {
	var dst *uint32
	switch v := output.(type) {
	case *DesktopInvitation:
		if !v.Admitted || v.State != ViewAccepted {
			return nil
		}
		dst = &v.RelayMaxKbps
	case *ViewGrant:
		if !v.Sharing || v.State != ViewAccepted {
			return nil
		}
		dst = &v.RelayMaxKbps
	default:
		return nil
	}
	values := h.Values(relayMaxKbpsHeader)
	if len(values) == 0 {
		*dst = 0 // old broker or operator did not announce a cap
		return nil
	}
	if len(values) != 1 {
		return ErrService
	}
	n, ok := decimalRelayRate(values[0])
	if !ok || (n != 0 && (n < minRelayKbps || n > maxRelayKbps)) {
		return ErrService
	}
	*dst = uint32(n)
	return nil
}
