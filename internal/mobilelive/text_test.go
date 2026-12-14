package mobilelive

import (
	"bytes"
	"strings"
	"testing"

	"opengv/internal/proto"
)

// controlled opens a session whose first keyframe has been rendered and whose
// keyboard grant is on, which is the state a text panel needs before it sends.
func controlled(t *testing.T) (*Session, *scriptLink, int64) {
	t.Helper()
	s, l := openScript(t, nil)
	feed(t, s, 1, join(sps, pps, idr))
	f := s.NextFrame()
	confirm(t, s, f)
	if !s.SetInput(f.Epoch, true) {
		t.Fatal("control grant refused on a confirmed frame")
	}
	return s, l, f.Epoch
}

func TestSendTextCarriesUTF8BlobOnAControlledSession(t *testing.T) {
	s, l, epoch := controlled(t)
	if !s.SendText(epoch, "中文🙂") {
		t.Fatal("controlled session refused text")
	}
	got := l.expect(t, proto.CtrlTextInput)
	want := proto.Blob([]byte("中文🙂"))
	// 4-byte little-endian length then UTF-8: 中 and 文 are 3 bytes, the emoji 4.
	if !bytes.Equal(got, want) || len(got) != 4+10 {
		t.Fatalf("payload = %x, want %x", got, want)
	}
}

func TestSendTextNeedsControlAndAPresentedEpoch(t *testing.T) {
	s, l := openScript(t, nil)
	// Nothing has been rendered yet, so there is no epoch a host would accept.
	if s.SendText(s.State().Epoch, "hello") {
		t.Fatal("watched session typed text")
	}
	feed(t, s, 1, join(sps, pps, idr))
	f := s.NextFrame()
	confirm(t, s, f)
	// Presented but not granted: this is the watch-only state Android shows.
	if s.SendText(f.Epoch, "hello") {
		t.Fatal("session without the keyboard grant typed text")
	}
	if !s.SetInput(f.Epoch, true) {
		t.Fatal("grant refused")
	}
	if s.SendText(f.Epoch-1, "hello") {
		t.Fatal("stale epoch accepted")
	}
	if n := len(l.sent); n != 0 {
		t.Fatalf("refused text reached the link: %d messages", n)
	}
}

func TestSendTextRejectsInvalidAndOversizedPayloads(t *testing.T) {
	s, l, epoch := controlled(t)
	if s.SendText(epoch, "") {
		t.Fatal("empty text accepted")
	}
	if s.SendText(epoch, string([]byte{0xff, 0xfe})) {
		t.Fatal("invalid UTF-8 accepted")
	}
	if s.SendText(epoch, strings.Repeat("a", proto.MaxTextInputBytes+1)) {
		t.Fatal("oversized text accepted")
	}
	// The exact limit still fits, so a full-length line is typed instead of dropped.
	if !s.SendText(epoch, strings.Repeat("a", proto.MaxTextInputBytes)) {
		t.Fatal("payload at the limit refused")
	}
	if n := len(l.sent); n != 1 {
		t.Fatalf("rejected text reached the link: %d messages", n)
	}
}

func TestLANTextRequiresAdvertisement(t *testing.T) {
	s, l, e := controlled(t)
	s.account = false
	if s.SendText(e, "中文") || len(l.sent) != 0 {
		t.Fatal("old LAN host received unsupported text")
	}
	s.peerInfo(peerAnnounce(`{"textInputV1":true}`))
	if !s.SendText(e, "中文🙂") || !bytes.Equal(l.expect(t, proto.CtrlTextInput), proto.Blob([]byte("中文🙂"))) {
		t.Fatal("LAN text")
	}
}
