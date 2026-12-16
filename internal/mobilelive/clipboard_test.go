package mobilelive

import (
	"strings"
	"testing"

	"opengv/internal/proto"
)

// blob frames a clipboard text exactly as the desktop publisher does.
func clipBlob(text string) []byte { return proto.Blob([]byte(text)) }

func presentClipboard(t *testing.T, s *Session) int64 {
	t.Helper()
	feed(t, s, 1, join(sps, pps, idr))
	f := issued(t, s)
	confirm(t, s, f)
	return f.Epoch
}

func TestClipboardIsOffByDefault(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	if s.ClipboardSync().Available || s.SetClipboardSync(true) {
		t.Fatal("account admission without presentation enabled sync")
	}
	presentClipboard(t, s)
	s.receiveClipboard(clipBlob("secret"))
	st := s.ClipboardSync()
	if !st.Available || st.Enabled || st.Received != 0 || st.Pending != 0 || st.Limit != proto.DesktopClipboardBytes {
		t.Fatalf("clipboard off status = %+v", st)
	}
	if s.NextClipboard() != "" {
		t.Fatal("disabled clipboard handed text to Android")
	}
}

func TestClipboardQueueKeepsNewestTexts(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	presentClipboard(t, s)
	if !s.SetClipboardSync(true) {
		t.Fatal("clipboard switch refused on a live session")
	}
	for _, text := range []string{"one", "two", "three", "four", "five", "six"} {
		s.receiveClipboard(clipBlob(text))
	}
	st := s.ClipboardSync()
	if st.Pending != clipboardQueue || st.Received != 6 {
		t.Fatalf("bounded queue status = %+v", st)
	}
	var got []string
	for {
		text := s.NextClipboard()
		if text == "" {
			break
		}
		got = append(got, text)
	}
	if strings.Join(got, ",") != "three,four,five,six" {
		t.Fatalf("queue order = %v, want the newest four in arrival order", got)
	}
}

func TestClipboardSuppressesItsOwnEcho(t *testing.T) {
	s, l := openScript(t, join(sps, pps))
	presentClipboard(t, s)
	s.SetClipboardSync(true)
	s.receiveClipboard(clipBlob("copy"))
	s.receiveClipboard(clipBlob("second"))
	if s.NextClipboard() != "copy" {
		t.Fatal("remote text never reached the Android reader")
	}
	if !s.SendClipboard("copy") { // accepted, but suppressed: applying it changed the local clipboard
		t.Fatal("echo was rejected instead of suppressed")
	}
	if st := s.ClipboardSync(); st.Sent != 0 {
		t.Fatalf("echo counted as a send: %+v", st)
	}
	if s.NextClipboard() != "second" || !s.SendClipboard("second") || len(l.sent) != 0 {
		t.Fatal("suppressed the queue tail instead of the text actually delivered")
	}
	if !s.SendClipboard("local") {
		t.Fatal("local text was not sent")
	}
	if b := l.expect(t, proto.CtrlClipText); func() string {
		text, err := proto.ReadBlob(strings.NewReader(string(b)), MaxClipboardBytes)
		if err != nil {
			t.Fatalf("wire payload is not a clipboard blob: %v", err)
		}
		return string(text)
	}() != "local" {
		t.Fatalf("wire payload = %q", b)
	}
	if st := s.ClipboardSync(); st.Sent != 1 {
		t.Fatalf("send counter = %+v", st)
	}
	s.receiveClipboard(clipBlob("second"))
	if s.NextClipboard() != "second" {
		t.Fatal("an intervening local copy did not release echo suppression")
	}
}

func TestClipboardRejectsUnusableText(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	presentClipboard(t, s)
	s.SetClipboardSync(true)
	if s.SendClipboard("") || s.SendClipboard(strings.Repeat("x", MaxClipboardBytes+1)) || s.SendClipboard("\xff\xfe") || s.SendClipboard("a\x00b") {
		t.Fatal("empty, oversized or invalid UTF-8 text was published")
	}
	s.receiveClipboard([]byte{0xff, 0xff, 0xff}) // not a readable blob
	s.receiveClipboard(clipBlob("\xff\xfe"))     // framed, but not UTF-8
	s.receiveClipboard(clipBlob(""))             // empty text is not a clipboard
	s.receiveClipboard(clipBlob("a\x00b"))
	s.receiveClipboard(append(clipBlob("valid prefix"), 'x'))
	if st := s.ClipboardSync(); st.Rejected != 5 || st.Received != 0 || st.Pending != 0 {
		t.Fatalf("rejection counters = %+v", st)
	}
}

func TestClipboardSwitchOffDropsQueuedText(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	presentClipboard(t, s)
	s.SetClipboardSync(true)
	s.receiveClipboard(clipBlob("pending"))
	if s.ClipboardSync().Pending != 1 {
		t.Fatal("enabled clipboard did not queue text")
	}
	if !s.SetClipboardSync(false) {
		t.Fatal("clipboard switch off refused")
	}
	if st := s.ClipboardSync(); st.Pending != 0 || st.Enabled {
		t.Fatalf("switch-off status = %+v", st)
	}
	if s.NextClipboard() != "" {
		t.Fatal("text queued before opt-out reached Android after it")
	}
}
