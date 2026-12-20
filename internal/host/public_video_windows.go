package host

import (
	"opengv/internal/media"
	"opengv/internal/proto"
)

// The typed desktop link exists only after admission. This extension is
// independent of LAN repair, browser invitations and view-only sessions.
func (s *session) supportsPublicVideo() bool {
	return s.desktop != nil && s.desktop.peer != nil && !s.watchOnly && s.h != nil && !s.h.webInvite
}

func (s *session) publicTailEnabled() bool {
	return s.supportsPublicVideo() && s.publicVideo.Load() != 0
}

func (s *session) acceptPublicVideo(b []byte) {
	if mask, ok := proto.ParsePublicVideoReply(b); ok && s.supportsPublicVideo() {
		s.publicVideo.CompareAndSwap(0, 1+uint32(mask))
	}
}

func (s *session) requestPublicAVC() {
	if s.supportsPublicVideo() && s.publicVideo.Load() > 1 && s.onlyAVC.CompareAndSwap(false, true) {
		s.requestIDR.fromPeer()
	}
}

// Only the video worker may change the NVENC profile. Do not block the first
// picture on the reply or tear down an encoder on an idle desktop. Consume a
// nonzero mask once, on a valid texture, and only restart an active AVC NVENC.
// A failed probe/encoder stays on AVC; the MF fallback is never disrupted.
func (s *session) preparePublicCodec(fr media.Frame) bool {
	if !fr.NV12 || s.desktop == nil || s.codecMask != 0 || s.onlyAVC.Load() {
		return false
	}
	offer := s.publicVideo.Load()
	if offer <= 1 {
		return false
	}
	s.codecMask = byte(offer - 1)
	if !s.nvenc || s.activeCodec != 0 {
		return false
	}
	s.resetNVCodec()
	return true
}
