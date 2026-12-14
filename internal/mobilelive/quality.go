package mobilelive

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"time"

	"opengv/internal/proto"
)

// qualityTimeout bounds one outstanding picture-profile request. A host that never
// answers must not block the control center forever: the pending request is dropped
// so the user can retry, without closing the session. Unlike a display receipt, an
// unanswered optional profile carries no media-ordering risk.
const qualityTimeout = 8 * time.Second

// The desktop client's ceiling rules, reused verbatim so both controllers ask for
// the same thing: a host that never advertised MaxQualityFPS still enforces the
// legacy 144 fps cap, and 2 fps of slack absorbs refresh-rate rounding.
const (
	legacyQualityFPS = 144
	qualityHzSlack   = 2
)

// qualityRequest is one outstanding CtrlQualitySettings request. The host echoes its
// ID, so a late or unrelated receipt can never settle this request.
type qualityRequest struct {
	id               uint32
	kbps, fps, color uint32
	deadline         time.Time
}

// peerQuality is the subset of ident.PeerInfo this session consumes. Every field is
// optional: a host built before 4K240 omits them and keeps the legacy 144 fps ceiling.
type peerQuality struct {
	VideoRatesV1     bool   `json:"videoRatesV1"`
	CaptureFPS10     uint32 `json:"captureFPS10"`
	EncodeFPS10      uint32 `json:"encodeFPS10"`
	SmartMouse       bool   `json:"smartMouseV1"`
	TextInputV1      bool   `json:"textInputV1"`
	GameLayoutV1     bool   `json:"gameLayoutV1"`
	GameTag          string `json:"gameTag,omitempty"`
	RelativeDisplay  uint32 `json:"relativeDisplay"`
	Switch           bool   `json:"displaySwitchV1"`
	Settings         bool   `json:"qualitySettingsV1"`
	MaxQualityFPS    uint32 `json:"maxQualityFps"`
	DisplayRefreshHz uint32 `json:"displayRefreshHz"`
	ActiveVideoKbps  uint32 `json:"activeVideoKbps"`
	ActiveVideoFPS   uint32 `json:"activeVideoFps"`
}

// peerInfo consumes one CtrlPeerInfo blob. A capability claim grants no access, and
// the advertised profile only describes what the host runs right now, never a reply
// to a request of ours.
func (s *Session) peerInfo(payload []byte) bool {
	if len(payload) < 4 || len(payload) > 8196 || binary.LittleEndian.Uint32(payload) != uint32(len(payload)-4) {
		return false
	}
	var peer peerQuality
	if json.Unmarshal(payload[4:], &peer) != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ratesAt = time.Time{}
	// Tolerate short bursts above the negotiated limit, not bogus counters.
	if peer.VideoRatesV1 && s.pending == nil && peer.CaptureFPS10 <= 10000 && peer.EncodeFPS10 <= 10000 {
		s.ratesAt = time.Now()
		s.state.VideoRatesV1 = true
		s.state.CaptureFPS10, s.state.EncodeFPS10 = peer.CaptureFPS10, peer.EncodeFPS10
	}
	s.state.TextInputV1 = peer.TextInputV1
	s.layoutSupported = s.account && peer.GameLayoutV1 && peer.SmartMouse
	s.state.GameTag = ""
	s.state.RelativeDisplay = 0
	if peer.SmartMouse && peer.RelativeDisplay <= uint32(len(s.state.Displays)) {
		s.state.RelativeDisplay = peer.RelativeDisplay
		if peer.RelativeDisplay != 0 {
			s.state.sceneAt = time.Now()
			if len(peer.GameTag) == 32 {
				if _, err := hex.DecodeString(peer.GameTag); err == nil {
					s.state.GameTag = peer.GameTag
				}
			}
		}
	}
	if peer.Switch {
		s.state.SwitchSupported = len(s.state.Displays) > 1
	}
	if peer.Settings {
		s.state.QualitySupported = true
	}
	if peer.MaxQualityFPS != 0 {
		s.state.PeerMaxFPS = min(peer.MaxQualityFPS, proto.MaxQualityFPS)
	}
	if peer.DisplayRefreshHz != 0 {
		s.state.PeerHz = peer.DisplayRefreshHz
	}
	// Seed the shown profile once, and never while our own request is in flight:
	// an announcement describes the host at send time, not after our change settles.
	if s.pendingQuality == nil {
		if peer.ActiveVideoKbps != 0 && s.state.AppliedKbps == 0 {
			s.state.AppliedKbps = peer.ActiveVideoKbps
		}
		if peer.ActiveVideoFPS != 0 && s.state.AppliedFPS == 0 {
			s.state.AppliedFPS = peer.ActiveVideoFPS
		}
	}
	return true
}

// fpsLimitLocked is the highest cadence this host can honour. mu must be held.
func (s *Session) fpsLimitLocked() uint32 {
	limit := uint32(legacyQualityFPS)
	if s.state.PeerMaxFPS != 0 {
		limit = min(s.state.PeerMaxFPS, proto.MaxQualityFPS)
	}
	if s.state.PeerHz != 0 {
		limit = min(limit, s.state.PeerHz)
	}
	return limit
}

// clampQualityFPS asks for what the host can actually run instead of a value the
// desktop client would also have refused to send. The requested value is kept in
// State.Requested*, so the UI can show a downgrade instead of pretending.
func clampQualityFPS(fps, limit uint32) uint32 {
	if fps == 0 || fps <= limit+qualityHzSlack {
		return fps
	}
	return limit
}

// RequestQuality sends one picture-profile request and reports only that the request
// was written. State.Applied* changes solely on the host receipt: a written request is
// not evidence that the encoder accepted it.
func (s *Session) RequestQuality(epoch int64, kbps, fps, color uint32) bool {
	if !proto.ValidQualityKbps(kbps) || !proto.ValidQualityFPS(fps) || !proto.ValidQualityColor(color) {
		return false
	}
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() || s.state.Epoch != epoch || !s.state.QualitySupported || s.pendingQuality != nil {
		s.mu.Unlock()
		return false
	}
	fps = clampQualityFPS(fps, s.fpsLimitLocked())
	s.state.RequestedKbps, s.state.RequestedFPS, s.state.RequestedColor = kbps, fps, color
	s.qualityID++
	if s.qualityID == 0 {
		s.qualityID++
	}
	id := s.qualityID
	s.pendingQuality = &qualityRequest{id: id, kbps: kbps, fps: fps, color: color, deadline: time.Now().Add(qualityTimeout)}
	s.mu.Unlock()
	req := proto.QualitySettings{ID: id, Kbps: kbps, FPS: fps, Color: color}
	if err := s.write(proto.CtrlQualitySettings, req.Marshal()); err != nil {
		s.mu.Lock()
		if q := s.pendingQuality; q != nil && q.id == id {
			s.pendingQuality = nil
		}
		s.mu.Unlock()
		return false
	}
	return true
}

// qualityApplied records the profile the host actually applied. Kbps==0 means the
// host refused the bitrate while cadence and colour still applied, so the previous
// bitrate stays displayed instead of a fabricated zero.
func (s *Session) qualityApplied(st proto.QualitySettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q := s.pendingQuality; q != nil {
		if q.id != st.ID {
			return // receipt for a request this session no longer tracks
		}
		s.pendingQuality = nil
	}
	if st.Kbps != 0 {
		s.state.AppliedKbps = st.Kbps
	}
	s.state.AppliedFPS = st.FPS
	s.state.AppliedColor = st.Color
}

// A host without qualitySettingsV1 gets no profile request at all: the legacy
// 8-byte exchange cannot express a cadence or colour, so silently dropping those
// two knobs would misreport what the session runs. The UI marks quality unsupported
// instead, and State.QualitySupported stays false.

// qualityExpired drops a request the host never answered so the next attempt can be
// made. It never invents an applied value.
func (s *Session) qualityExpired(now time.Time) {
	if q := s.pendingQuality; q != nil && !now.Before(q.deadline) {
		s.pendingQuality = nil
	}
}
