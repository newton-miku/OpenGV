package host

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"opengv/internal/codec"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

const (
	clipDIB         = 8
	clipUnicodeText = 13
	clipDIBV5       = 17

	clipMaxText   = 1 << 20
	clipMaxPNG    = 8 << 20
	clipMaxPixels = 40_000_000
)

// The first known sequence belongs to the start of the connection. Never
// send a pre-existing text or bitmap just because a new controller joined.
// After an unavailable (zero) poll, the next known sequence is a new baseline.
type clipSequence uint32

func (s *clipSequence) changed(seq uint32) bool {
	changed := *s != 0 && seq != 0 && *s != clipSequence(seq)
	*s = clipSequence(seq)
	return changed
}

type clipboardOps struct {
	sequence func() uint32
	has      func(uintptr) bool
	text     func() (string, error)
	image    func() ([]byte, int, int, error)
	setText  func(string) uint32
	setImage func([]byte, int, int) uint32
}

var clipFormatAvailable = windows.NewLazySystemDLL("user32.dll").NewProc("IsClipboardFormatAvailable")

var nativeClipboardOps = clipboardOps{
	sequence: winapi.ClipSeq,
	has: func(format uintptr) bool {
		ok, _, _ := clipFormatAvailable.Call(format)
		return ok != 0
	},
	text:     winapi.ClipReadLocalText,
	image:    winapi.ClipReadLocalImage,
	setText:  winapi.ClipSetText,
	setImage: winapi.ClipSetImage,
}

type clipData struct {
	text string
	pix  []byte // native BGRA; only the TCP protocol supports images
	w, h int
}

type sessionClipboard struct {
	ops     *clipboardOps
	mu      sync.Mutex // protects writes and the cursor, never delayed reads, PNG or network I/O
	applied clipSequence
}

func (s *session) clipboardAllowed() bool {
	if s.limitedAssist || s.stop.Load() {
		return false
	}
	if h := s.h; h != nil && (h.closing.Load() || h.localAssistance || h.webInvite) {
		return false
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return s.inputAllowedLocked()
}

// Both transports call this synchronously after admission and before input.
// A Ctrl+C can change the sequence before the poller is even scheduled.
func (s *session) initClipboard(ops *clipboardOps) bool {
	if !s.clipboardAllowed() {
		return false
	}
	s.clipboard = &sessionClipboard{ops: ops, applied: clipSequence(ops.sequence())}
	return true
}

func (s *session) applyClipboard(v clipData) {
	c := s.clipboard
	if c == nil || (v.pix != nil && s.desktop != nil) {
		return
	}
	if v.pix == nil && (v.text == "" || len(v.text) > clipMaxText ||
		s.desktop != nil && len(v.text) > proto.DesktopClipboardBytes ||
		strings.IndexByte(v.text, 0) >= 0 || !utf8.ValidString(v.text)) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.clipboardAllowed() {
		return
	}
	var written uint32
	if v.pix != nil {
		written = c.ops.setImage(v.pix, v.w, v.h)
	} else {
		written = c.ops.setText(v.text)
	}
	// Only acknowledge our own write. A failed setter must not consume
	// a pending local copy; a later poll handles unavailable sequences.
	if written != 0 {
		c.applied = clipSequence(written)
	}
}

func (s *session) sampleClipboard() (clipSequence, clipData) {
	c := s.clipboard
	if c == nil {
		return 0, clipData{}
	}
	c.mu.Lock()
	if !s.clipboardAllowed() {
		c.mu.Unlock()
		return 0, clipData{}
	}
	// Advance a tentative cursor only. Busy reads retry on the next tick.
	base := c.applied
	next := base
	if !next.changed(c.ops.sequence()) {
		c.applied = next // includes the first usable sequence after an unknown start
		c.mu.Unlock()
		return 0, clipData{}
	}
	c.mu.Unlock()

	// GetClipboardData can synchronously ask the owner to render. Never
	// let this worker hold the control reader behind an unrelated process.
	var v clipData
	hasText := c.ops.has(clipUnicodeText)
	if hasText {
		text, err := c.ops.text()
		if err != nil {
			// Do not turn a transient failure into the lower-priority bitmap.
			return 0, clipData{}
		}
		// A direct account connection may switch to ICE between sampling
		// and writing. Skip one oversized copy, never truncate or disconnect.
		if len(text) <= clipMaxText && (s.desktop == nil || len(text) <= proto.DesktopClipboardBytes) {
			v.text = text
		}
	}
	if v.text == "" {
		if s.desktop == nil && !s.clipboardTextOnly && (c.ops.has(clipDIBV5) || c.ops.has(clipDIB)) {
			var err error
			v.pix, v.w, v.h, err = c.ops.image()
			if err != nil {
				return 0, clipData{}
			}
		} else if !hasText {
			// No supported format visible yet. Retry the cheap format probes
			// without repeatedly opening an empty or file-only clipboard.
			return 0, clipData{}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.applied != base || !s.clipboardAllowed() || c.ops.sequence() != uint32(next) {
		return 0, clipData{}
	}
	if v.text == "" && (v.w <= 0 || v.h <= 0 || v.w > clipMaxPixels/v.h || len(v.pix) != v.w*v.h*4) {
		c.applied = next // stable but outside the text or pixel budget
		return 0, clipData{}
	}
	return next, v
}

// Check again after encoding and waiting behind other control messages.
// Never hold the transport lock waiting for a native clipboard writer.
func (c *sessionClipboard) commit(next clipSequence) bool {
	if !c.mu.TryLock() {
		return false
	}
	defer c.mu.Unlock()
	if c.applied == 0 || c.applied == next || c.ops.sequence() != uint32(next) {
		return false
	}
	c.applied = next
	return true
}

func (s *session) clipTick() error {
	next, v := s.sampleClipboard()
	if next == 0 {
		return nil
	}
	typ, data := uint32(proto.CtrlClipText), []byte(v.text)
	if v.pix != nil {
		png, err := codec.EncodePNG(v.pix, v.w, v.h)
		if err != nil {
			return nil
		}
		if len(png) > clipMaxPNG {
			s.clipboard.commit(next) // don't re-encode an oversized bitmap on every tick
			return nil
		}
		typ, data = proto.CtrlClipImage, png
	}
	payload := proto.Blob(data)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if !s.clipboardAllowed() || !s.clipboard.commit(next) {
		return nil
	}
	return s.sendLocked(typ, payload)
}

func (s *session) clipLoop() {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		if s.stop.Load() || s.clipTick() != nil {
			return
		}
	}
}
