package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"opengv/internal/proto"
)

// Only the Windows client installs these hooks. Tests use in-memory fakes.
var (
	clipboardRead     func() (string, error)
	clipboardWrite    func(uintptr, string) (uint32, error)
	clipboardSequence func() uint32
)

// A completed native read with no transferable bytes, not a busy clipboard.
var errClipboardTooLarge = errors.New("本地剪贴板文本超限")

const (
	maxClipboardBytes     = 1 << 20
	clipboardPollInterval = 700 * time.Millisecond
	clipboardPasteBudget  = 20 * time.Millisecond
)

// Starting an epoch reads a sequence number, not the previous clipboard.
// A fresh object identifies each transition, even between two ticks.
type clipboardEpoch struct {
	off       bool
	start     uint32
	overLimit atomic.Bool // only a verdict, never clipboard contents
}

func (e *clipboardEpoch) enabled() bool { return e == nil || !e.off }
func (e *clipboardEpoch) warned() bool  { return e != nil && e.overLimit.Load() }

func (e *clipboardEpoch) clearWarning() {
	if e != nil {
		e.overLimit.Store(false)
	}
}

func (l *liveLink) clipboardLimit() int {
	if l.desktop != nil {
		return proto.DesktopClipboardBytes
	}
	return maxClipboardBytes
}

func currentClipSequence() uint32 {
	if clipboardSequence != nil && clipboardRead != nil {
		return clipboardSequence()
	}
	return 0
}

// Called only after the transport has established the allowed scope. LAN
// must wait for its first permission report; subsequent stats aren't a new
// connection and cannot silently re-enable a switch the user turned off.
func (l *liveLink) allowClipboard(m *liveSessionModel, on bool) {
	on = on && !l.watchOnly && !l.videoOnly && l.clipCtx != nil && l.clipCtx.Err() == nil &&
		clipboardRead != nil && clipboardWrite != nil
	if on && m.clipboardLimit == 0 && l.presenter.clipEpoch.Load().enabled() {
		l.presenter.clipEpoch.Store(&clipboardEpoch{start: currentClipSequence()})
	}
	m.clipboardLimit = 0
	if on {
		m.clipboardLimit = l.clipboardLimit()
	}
	l.blockClipboard.Store(!on)
	if !on {
		l.clipboardEpoch().clearWarning()
	}
}

func (p *livePresenter) setClipboardSync(on bool) {
	if p.clipEpoch.Load().enabled() == on {
		return
	}
	e := &clipboardEpoch{off: !on}
	if on {
		e.start = currentClipSequence()
	}
	p.clipEpoch.Store(e)
}

func (l *liveLink) clipboardEpoch() *clipboardEpoch {
	if l.presenter == nil {
		return nil
	}
	return l.presenter.clipEpoch.Load()
}

func (l *liveLink) clipboardCurrent(e *clipboardEpoch) bool {
	return e.enabled() && !l.watchOnly && !l.videoOnly && !l.blockClipboard.Load() &&
		(l.clipCtx == nil || l.clipCtx.Err() == nil) && e == l.clipboardEpoch()
}

// Defer once per operation, outside clipMu and native I/O. The UI reads the
// current epoch at apply time, so a queued refresh cannot revive an old copy.
func (l *liveLink) refreshClipboardWarning(e *clipboardEpoch, wasWarned bool) {
	if e.warned() == wasWarned {
		return
	}
	p := l.presenter
	p.mu.Lock()
	if p.closed || p.model.ended || p.model.clipboardLimit == 0 || !l.clipboardCurrent(e) || e.warned() == wasWarned {
		p.mu.Unlock()
		return
	}
	p.afterChangeLocked()
}

// Protected with clipMu together with clipText and native writes.
// A failed remote write must never mark the old local text as a new copy.
type clipboardCursor struct {
	epoch    *clipboardEpoch
	sequence uint32
	seeded   bool
	pending  bool // the worker permits one tentative sample; a peer write cancels it
}

func (l *liveLink) resetClipboardCursor(e *clipboardEpoch) {
	if l.clipCursor.epoch != e {
		l.clipCursor, l.clipText = clipboardCursor{epoch: e}, ""
		if e != nil {
			l.clipCursor.sequence = e.start
		}
	}
}

func (l *liveLink) rememberClipboard(text string, seq uint32) {
	l.clipCursor.sequence, l.clipCursor.seeded, l.clipCursor.pending = seq, true, false
	l.clipText = text
}

func (l *liveLink) remoteClipboard(text string) {
	l.applyRemoteClipboard(l.clipboardEpoch(), text)
}

func (l *liveLink) applyRemoteClipboard(e *clipboardEpoch, text string) {
	if clipboardWrite == nil || !l.clipboardCurrent(e) || text == "" || len(text) > l.clipboardLimit() ||
		strings.IndexByte(text, 0) >= 0 || !utf8.ValidString(text) {
		return
	}
	l.clipMu.Lock()
	defer l.refreshClipboardWarning(e, e.warned())
	defer l.clipMu.Unlock()
	if !l.clipboardCurrent(e) {
		return
	}
	l.resetClipboardCursor(e)
	if text == l.clipText && (clipboardSequence == nil || currentClipSequence() == l.clipCursor.sequence) {
		return
	}
	var owner uintptr
	if l.presenter != nil {
		owner = l.presenter.clipOwner
	}
	if !l.clipboardCurrent(e) {
		return
	}
	if seq, err := clipboardWrite(owner, text); err == nil {
		// A UI off/on cycle may straddle this write. Suppress our own
		// sequence, but never rewind a newer (or unknown) admission baseline.
		// Compare modulo 2^32 over the duration of this single native call.
		current := l.clipboardEpoch()
		l.resetClipboardCursor(current)
		if current != e && current != nil && (current.start == 0 || int32(current.start-seq) > 0) {
			return
		}
		l.rememberClipboard(text, seq)
		current.clearWarning()
	}
}

// Reserve one sample for the sole polling worker. The normal Win32 path
// never opens the clipboard just to seed it.
func (l *liveLink) startClipboardRead(ctx context.Context, e *clipboardEpoch) (uint32, bool) {
	l.clipMu.Lock()
	defer l.clipMu.Unlock()
	if ctx.Err() != nil || !l.clipboardCurrent(e) {
		return 0, false
	}
	l.resetClipboardCursor(e)
	c := &l.clipCursor
	seq := currentClipSequence()
	if clipboardSequence != nil {
		// Retire an old warning even if rendering the new copy blocks.
		if seq != c.sequence {
			e.clearWarning()
		}
		if seq == 0 || c.sequence == 0 {
			l.rememberClipboard("", seq)
			return 0, false
		}
		if seq == c.sequence {
			return 0, false
		}
	}
	c.pending = true
	return seq, true
}

func (l *liveLink) sampleClipboard(ctx context.Context, e *clipboardEpoch) (text string, seq uint32, retry bool) {
	defer l.refreshClipboardWarning(e, e.warned())
	seq, ok := l.startClipboardRead(ctx, e)
	if !ok {
		return "", 0, false
	}
	// A delayed-render owner can block GetClipboardData indefinitely.
	// Let incoming control traffic try its bounded write in the meantime.
	text, err := clipboardRead()
	if !l.clipMu.TryLock() {
		return "", 0, true
	}
	defer l.clipMu.Unlock()
	c := &l.clipCursor
	if ctx.Err() != nil || !l.clipboardCurrent(e) || c.epoch != e || !c.pending {
		return "", 0, false
	}
	if (err != nil && err != errClipboardTooLarge) || currentClipSequence() != seq {
		return "", 0, true
	}
	// Without sequence numbers a successful (possibly empty) first read
	// is the only safe baseline. Win32 can identify repeated copies too.
	// Never truncate a paste. An account link can switch to ICE mid-send.
	if err == errClipboardTooLarge || len(text) > l.clipboardLimit() {
		if ctx.Err() != nil || !l.clipboardCurrent(e) {
			return "", 0, false
		}
		if e != nil && seq != 0 {
			e.overLimit.Store(true)
		}
		text = ""
	}
	if text != "" && (clipboardSequence != nil || c.seeded && text != l.clipText) {
		// Keep the last committed cursor until the wire accepts this sample.
		return text, seq, false
	}
	l.rememberClipboard(text, seq)
	return "", 0, false
}

func (l *liveLink) flushClipboard(ctx context.Context) error {
	_, err := l.flushClipboardEpoch(ctx, l.clipboardEpoch())
	return err
}

// Called only by the single clipboard worker, including paste requests.
func (l *liveLink) flushClipboardEpoch(ctx context.Context, e *clipboardEpoch) (retry bool, err error) {
	if clipboardRead == nil || ctx.Err() != nil || !l.clipboardCurrent(e) {
		return false, nil
	}
	text, seq, retry := l.sampleClipboard(ctx, e)
	if text == "" {
		return retry, nil
	}
	// Under writeMu never queue behind native clipboard I/O. If we lose
	// this race, the next poll samples afresh from the unadvanced cursor.
	accepted := false
	err = l.sendWhen(proto.CtrlClipText, proto.Blob([]byte(text)), func() bool {
		if ctx.Err() != nil || !l.clipboardCurrent(e) || !l.clipMu.TryLock() {
			return false
		}
		defer l.clipMu.Unlock()
		accepted = l.clipCursor.pending && currentClipSequence() == seq &&
			ctx.Err() == nil && l.clipboardCurrent(e)
		return accepted
	})
	if err != nil {
		return false, fmt.Errorf("同步剪贴板：%w", err)
	}
	if accepted {
		l.clipMu.Lock()
		if l.clipCursor.pending { // no peer write replaced it during transport
			l.rememberClipboard(text, seq)
		}
		l.clipMu.Unlock()
	}
	return !accepted, nil
}

type clipboardPaste struct {
	ctx   context.Context
	epoch *clipboardEpoch
	done  chan error
}

// Ask the existing poller for a fresh sample before the V key. Never park
// the input worker in GetClipboardData (e.g. a delayed-render owner), or
// spawn unbounded native calls on repeated paste. A write already on the
// wire finishes in order and uses the normal transport deadline.
func (l *liveLink) beforePaste(ctx context.Context) error {
	e := l.clipboardEpoch()
	if l.clipPastes == nil || !l.clipboardCurrent(e) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, clipboardPasteBudget)
	defer cancel()
	r := clipboardPaste{ctx, e, make(chan error, 1)}
	select {
	case l.clipPastes <- r:
	case <-ctx.Done():
		return nil
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return nil
	}
}

func (l *liveLink) syncClipboard(ctx context.Context) error {
	if clipboardRead == nil || l.watchOnly || l.videoOnly {
		return nil
	}
	tick := time.NewTicker(clipboardPollInterval)
	defer tick.Stop()
	if err := l.flushClipboard(ctx); err != nil {
		return err
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if err := l.flushClipboard(ctx); err != nil {
				return err
			}
		case r := <-l.clipPastes:
			retry, err := l.flushClipboardEpoch(r.ctx, r.epoch)
			if retry && err == nil {
				select {
				case <-r.ctx.Done():
				case <-time.After(2 * time.Millisecond):
					_, err = l.flushClipboardEpoch(r.ctx, r.epoch)
				}
			}
			r.done <- err // buffered: the key may have already timed out
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func clipboardPasteChord(keys map[proto.InputEvent]struct{}) bool {
	ctrl := false
	for key := range keys {
		switch key.P1 {
		case 0x11, 0xa2, 0xa3: // Ctrl
			ctrl = true
		case 0x10, 0xa0, 0xa1: // Ctrl+Shift+V
		default:
			return false
		}
	}
	return ctrl
}
