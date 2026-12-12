package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"opengv/internal/proto"
)

// The Win32 clipboard helpers are Windows-only. These hooks keep the shared
// session code portable and make a headless build a no-op instead of a
// build-tagged fork of every call site.
var (
	clipboardRead  func() (string, error)
	clipboardWrite func(string) error
)

const (
	// maxClipboardBytes matches the host's 1 MiB text limit and the wire cap.
	maxClipboardBytes = 1 << 20
	// clipboardPollInterval stays slower than the host's 250ms publisher so a
	// paste that arrives from the peer cannot bounce straight back.
	clipboardPollInterval = 700 * time.Millisecond
)

// remoteClipboard applies text the peer copied to the local clipboard. The
// remembered value also suppresses the poller, so the peer's own paste is not
// echoed back to it.
func (l *liveLink) remoteClipboard(text string) {
	if l.blockClipboard.Load() {
		return
	}
	text = strings.ToValidUTF8(text, "")
	if text == "" || len(text) > maxClipboardBytes {
		return
	}
	l.clipMu.Lock()
	known := text == l.clipText
	l.clipText = text
	l.clipMu.Unlock()
	if known || clipboardWrite == nil {
		return
	}
	_ = clipboardWrite(text)
}

// syncClipboard forwards local clipboard changes to the peer until ctx ends.
// The first read seeds the shared value, so opening a session never ships
// whatever the user happened to have copied earlier.
func (l *liveLink) syncClipboard(ctx context.Context) error {
	if clipboardRead == nil || l.watchOnly || l.videoOnly {
		return nil
	}
	tick := time.NewTicker(clipboardPollInterval)
	defer tick.Stop()
	for l.blockClipboard.Load() {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
	if text, err := clipboardRead(); err == nil {
		l.clipMu.Lock()
		l.clipText = text
		l.clipMu.Unlock()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if l.blockClipboard.Load() {
			return nil
		}
		text, err := clipboardRead()
		if err != nil || text == "" || len(text) > maxClipboardBytes {
			continue
		}
		l.clipMu.Lock()
		known := text == l.clipText
		if !known {
			l.clipText = text
		}
		l.clipMu.Unlock()
		if known {
			continue
		}
		if l.presenter != nil && l.presenter.clipOff.Load() {
			// The switch is off. The value stays remembered, so turning it back on
			// never ships whatever the user copied while the channel was closed.
			continue
		}
		if err := l.send(proto.CtrlClipText, proto.Blob([]byte(text))); err != nil {
			return fmt.Errorf("同步剪贴板：%w", err)
		}
	}
}
