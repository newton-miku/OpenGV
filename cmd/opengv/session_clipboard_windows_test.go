package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Never talk to the user's clipboard. Model sequence-only admission, a
// local change, the Win32 owner and remote writes on the same fake.
func numberedClipboard(t *testing.T) (*liveLink, *clipboardFixture, *decodeWire, *atomic.Uint32) {
	t.Helper()
	f := &clipboardFixture{text: "before admission"}
	withClipboard(t, f)
	var seq atomic.Uint32
	seq.Store(42)
	clipboardSequence = seq.Load
	clipboardWrite = func(owner uintptr, text string) (uint32, error) {
		if owner != 31 {
			return 0, errors.New("wrong owner")
		}
		if err := f.write(text); err != nil {
			return 0, err
		}
		return seq.Add(1), nil
	}
	w := &decodeWire{}
	p := &livePresenter{clipOwner: 31, schedule: func(func()) {}}
	p.model.quality.authorized = true
	l := &liveLink{presenter: p, ctrl: w, clipCtx: t.Context()}
	l.blockClipboard.Store(true)
	return l, f, w, &seq
}

func expectClipboardPayload(t *testing.T, r *bytes.Reader, want string) {
	t.Helper()
	typ, err := proto.ReadType(r)
	if err != nil || typ != proto.CtrlClipText {
		t.Fatalf("clipboard header %d: %v", typ, err)
	}
	data, err := proto.ReadBlob(r, maxClipboardBytes)
	if err != nil || string(data) != want {
		t.Fatalf("clipboard payload %q, err %v, want %q", data, err, want)
	}
}

func TestSyncClipboardRequiresValidScope(t *testing.T) {
	for _, denial := range []string{
		`{"limitedAssist":true,"limitedAssist":false}`,
		`{"limitedAssist":true,"captureFPS10":"unavailable"}`,
		`{"limitedAssist":null,"limitedAssist":true}`,
	} {
		l, f, w, seq := numberedClipboard(t)
		for _, unknown := range []string{"null", "[]", `{"limitedAssist":null}`, `{"limitedAssist":1}`, "{\"name\":\"\xff\"}"} {
			l.applyPeerInfo([]byte(unknown))
			if l.presenter.model.clipboardLimit != 0 || !l.blockClipboard.Load() {
				t.Fatal("admitted unreadable scope")
			}
		}
		l.applyPeerInfo([]byte("{}"))
		if l.presenter.model.clipboardLimit != maxClipboardBytes {
			t.Fatal("lost legacy admission")
		}
		l.applyPeerInfo([]byte(denial))
		l.applyPeerInfo([]byte(`{"limitedAssist":false}`))
		seq.Add(1)
		l.remoteClipboard("restricted")
		if err := l.flushClipboard(t.Context()); err != nil || l.presenter.model.clipboardLimit != 0 ||
			!l.presenter.model.limitedAssist || len(w.snapshot()) != 0 || f.readCount() != 0 || len(f.writes()) != 0 {
			t.Fatal("lost restriction after an optional peer reading", err)
		}
	}
}

func TestSyncClipboardSequenceEpoch(t *testing.T) {
	l, f, w, seq := numberedClipboard(t)
	flush := func() {
		t.Helper()
		if err := l.flushClipboard(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	change := func(s string) { f.set(s); seq.Add(1) }
	flush()
	change("before permission")
	l.applyPeerInfo([]byte("{}"))
	if l.presenter.model.clipboardLimit != maxClipboardBytes || f.readCount() != 0 {
		t.Fatal("permission should only snapshot sequence")
	}
	change("first")
	l.applyPeerInfo([]byte("{}")) // stats cannot consume that first copy
	f.failures = 1
	flush()
	if len(w.snapshot()) != 0 {
		t.Fatal("busy read sent something")
	}
	flush()
	flush()
	change("first") // repeated local copy, not an echo
	flush()
	l.remoteClipboard("remote")
	flush()
	l.presenter.setClipboardSync(false)
	change("must stay local")
	l.presenter.setClipboardSync(true)
	flush()
	l.presenter.setClipboardSync(false)
	change("must also stay local")
	l.presenter.setClipboardSync(true)
	change("immediate")
	flush()
	seq.Store(0)
	flush()
	change("unavailable")
	flush()
	change("recovered")
	flush()
	l.applyPeerInfo([]byte(`{"limitedAssist":true}`))
	l.applyPeerInfo([]byte("{}"))
	change("restricted")
	l.remoteClipboard("not allowed")
	flush()
	if l.presenter.model.clipboardLimit != 0 || len(f.writes()) != 1 {
		t.Fatal("unexpected permissions or remote write")
	}
	r := bytes.NewReader(w.snapshot())
	for _, s := range []string{"first", "first", "immediate", "recovered"} {
		expectClipboardPayload(t, r, s)
	}
	if r.Len() != 0 {
		t.Fatal("old, disabled or remote content sent")
	}
}

func TestRemoteClipboardFailedWriteDoesNotPublishLocal(t *testing.T) {
	f := &clipboardFixture{text: "private baseline"}
	withClipboard(t, f)
	l := &liveLink{ctrl: &decodeWire{}, presenter: &livePresenter{}}
	if err := l.flushClipboard(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := clipboardWrite
	clipboardWrite = func(uintptr, string) (uint32, error) { return 0, errors.New("busy") }
	l.remoteClipboard("different")
	if err := l.flushClipboard(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(l.ctrl.(*decodeWire).snapshot()) != 0 || l.clipText != "private baseline" {
		t.Fatal("failed write changed baseline")
	}
	clipboardWrite = w
	l.remoteClipboard("different")
	if len(f.writes()) != 1 {
		t.Fatal("retry was suppressed")
	}
}

func TestRemoteClipboardCopyOnClose(t *testing.T) {
	for _, local := range []string{"peer", "different local text"} {
		t.Run(local, func(t *testing.T) {
			l, f, w, seq := numberedClipboard(t)
			l.applyPeerInfo([]byte("{}"))
			write := clipboardWrite
			clipboardWrite = func(owner uintptr, text string) (uint32, error) {
				written, err := write(owner, text)
				f.set(local)
				seq.Add(1) // local copy after CloseClipboard but before the call returns
				return written, err
			}
			l.remoteClipboard("peer")
			for range 2 {
				if err := l.flushClipboard(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			r := bytes.NewReader(w.snapshot())
			expectClipboardPayload(t, r, local)
			if r.Len() != 0 || len(f.writes()) != 1 {
				t.Fatal("expected one peer write and one local copy")
			}
		})
	}
}

func TestRemoteClipboardWriteAcrossEpoch(t *testing.T) {
	for _, when := range []string{"before write", "after close"} {
		t.Run(when, func(t *testing.T) {
			l, f, w, seq := numberedClipboard(t)
			seq.Store(^uint32(0) - 1)
			l.applyPeerInfo([]byte("{}"))
			write := clipboardWrite
			clipboardWrite = func(owner uintptr, text string) (uint32, error) {
				if when == "before write" {
					l.presenter.setClipboardSync(false)
					l.presenter.setClipboardSync(true)
				}
				written, err := write(owner, text)
				if when == "after close" {
					l.presenter.setClipboardSync(false)
					f.set("private")
					seq.Store(1) // the newer baseline can wrap past the writer
					l.presenter.setClipboardSync(true)
				}
				return written, err
			}
			l.remoteClipboard("peer")
			if err := l.flushClipboard(t.Context()); err != nil || len(w.snapshot()) != 0 || f.readCount() != 0 {
				t.Fatalf("read or forwarded remote/disabled text: %v", err)
			}
		})
	}
}

func TestSyncClipboardBusyWriterRetriesFreshSample(t *testing.T) {
	for _, next := range []string{"original", "newer"} {
		t.Run(next, func(t *testing.T) {
			l, f, w, seq := numberedClipboard(t)
			l.applyPeerInfo([]byte("{}"))
			f.set("original")
			seq.Add(1)
			read := make(chan struct{})
			clipboardRead = func() (string, error) {
				close(read)
				return f.read()
			}
			l.writeMu.Lock()
			done := make(chan error, 1)
			go func() { done <- l.flushClipboard(t.Context()) }()
			<-read
			l.clipMu.Lock() // simulate a stalled native writer after sampling
			l.writeMu.Unlock()
			select {
			case err := <-done:
				l.clipMu.Unlock()
				if err != nil || len(w.snapshot()) != 0 {
					t.Fatalf("unexpected send during contention: %v", err)
				}
			case <-time.After(2 * time.Second):
				l.clipMu.Unlock()
				<-done
				t.Fatal("held the wire waiting for the native writer")
			}
			clipboardRead = f.read
			clipboardWrite = func(uintptr, string) (uint32, error) { return 0, errors.New("busy") }
			l.remoteClipboard("failed write")
			if next != "original" {
				f.set(next)
				seq.Add(1)
			}
			if err := l.flushClipboard(t.Context()); err != nil {
				t.Fatal(err)
			}
			r := bytes.NewReader(w.snapshot())
			expectClipboardPayload(t, r, next)
			if r.Len() != 0 {
				t.Fatal("sent more than the fresh sample")
			}
		})
	}
}

type failingClipboardWire struct{ *decodeWire }

func (failingClipboardWire) SetWriteDeadline(time.Time) error { return errors.New("wire unavailable") }

func TestSyncClipboardRetryAfterWireFailure(t *testing.T) {
	l, f, w, seq := numberedClipboard(t)
	l.applyPeerInfo([]byte("{}"))
	f.set("retry")
	seq.Add(1)
	l.ctrl = failingClipboardWire{w}
	if err := l.flushClipboard(t.Context()); err == nil || len(w.snapshot()) != 0 {
		t.Fatal("expected failure before the first byte")
	}
	l.ctrl = w
	if err := l.flushClipboard(t.Context()); err != nil {
		t.Fatal(err)
	}
	expectClipboardPayload(t, bytes.NewReader(w.snapshot()), "retry")
}

func TestSyncClipboardDelayedReadYieldsToPeer(t *testing.T) {
	for _, mode := range []string{"numbered", "without sequence", "cancel", "toggle"} {
		t.Run(mode, func(t *testing.T) {
			l, f, w, seq := numberedClipboard(t)
			if mode == "without sequence" {
				clipboardSequence = nil
				clipboardWrite = func(_ uintptr, text string) (uint32, error) { return 0, f.write(text) }
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			l.clipCtx = ctx
			l.applyPeerInfo([]byte("{}"))
			if err := l.flushClipboard(ctx); err != nil {
				t.Fatal(err)
			}
			f.set("stale sample")
			seq.Add(1)
			reading, release := make(chan struct{}), make(chan struct{})
			clipboardRead = func() (string, error) {
				text, err := f.read()
				close(reading)
				<-release
				return text, err
			}
			done := make(chan error, 1)
			go func() { done <- l.flushClipboard(ctx) }()
			<-reading
			switch mode {
			case "cancel":
				cancel()
			case "toggle":
				l.presenter.setClipboardSync(false)
				l.presenter.setClipboardSync(true)
			default:
				wrote := make(chan struct{})
				go func() { l.remoteClipboard("incoming"); close(wrote) }()
				select {
				case <-wrote:
				case <-time.After(2 * time.Second):
					close(release)
					<-done
					<-wrote
					t.Fatal("control reader parked behind delayed render")
				}
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			clipboardRead = f.read
			if err := l.flushClipboard(ctx); err != nil || len(w.snapshot()) != 0 {
				t.Fatalf("stale or echoed clipboard sample: err=%v bytes=%d", err, len(w.snapshot()))
			}
			if mode == "numbered" || mode == "without sequence" {
				if writes := f.writes(); len(writes) != 1 || writes[0] != "incoming" {
					t.Fatal("incoming copy not applied once")
				}
			}
		})
	}
}

func TestSyncClipboardStaleOperations(t *testing.T) {
	for _, mode := range []string{"toggle", "cancel", "permission", "copy during read", "copy after read"} {
		t.Run(mode, func(t *testing.T) {
			l, f, w, seq := numberedClipboard(t)
			l.applyPeerInfo([]byte("{}"))
			old := l.clipboardEpoch()
			f.set("copied")
			seq.Add(1)
			read := make(chan struct{})
			clipboardRead = func() (string, error) {
				text, err := f.read()
				if mode == "copy during read" {
					seq.Add(1)
				}
				close(read)
				return text, err
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			l.clipCtx = ctx
			l.writeMu.Lock()
			done := make(chan error, 1)
			go func() { done <- l.flushClipboard(ctx) }()
			<-read
			// Wait until the copy has been sampled. The sender cannot yet
			// own the wire. Switching the UI must not wait on that wire.
			l.clipMu.Lock()
			switch mode {
			case "toggle":
				l.presenter.setClipboardSync(false)
				l.presenter.setClipboardSync(true)
			case "permission":
				l.applyPeerInfo([]byte(`{"limitedAssist":true}`))
			case "cancel":
				cancel()
			case "copy after read":
				f.set("newer")
				seq.Add(1)
			}
			l.clipMu.Unlock()
			l.writeMu.Unlock()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if mode == "toggle" || mode == "permission" || mode == "cancel" {
				l.applyRemoteClipboard(old, "old incoming")
			}
			if len(w.snapshot()) != 0 || len(f.writes()) != 0 {
				t.Fatal("an operation survived its authorization, sequence or session")
			}
		})
	}
}

// The helper below starts the real poller but advances only virtual time.
func runPastePoller(t *testing.T, l *liveLink) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	l.clipCtx = ctx
	l.clipPastes = make(chan clipboardPaste)
	done := make(chan error, 1)
	go func() { done <- l.syncClipboard(ctx) }()
	synctest.Wait()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestSyncClipboardBeforePaste(t *testing.T) {
	for _, mode := range []string{"on", "off", "briefly busy", "still busy", "disabled in retry", "over limit"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, f, w, seq := numberedClipboard(t)
				l.applyPeerInfo([]byte("{}"))
				l.presenter.setClipboardSync(mode != "off")
				wantText, reads := true, 1
				switch mode {
				case "off":
					wantText, reads = false, 0
				case "briefly busy":
					f.failures, reads = 1, 2
				case "still busy":
					f.failures, reads, wantText = 10, 2, false
				case "disabled in retry":
					f.failures, wantText = 1, false
				case "over limit":
					wantText = false
					clipboardRead = func() (string, error) {
						_, _ = f.read()
						return "", errClipboardTooLarge
					}
				}
				stop := runPastePoller(t, l)
				defer stop()
				f.set("new")
				seq.Add(1)
				q := newLiveInputQueue(1)
				q.count = 2
				q.items[0].event = proto.InputEvent{Type: proto.InKey, P1: 0xa2, P3: 1}
				q.items[1].event = proto.InputEvent{Type: proto.InKey, P1: 'V', P3: 1}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- q.run(ctx, l) }()
				synctest.Wait()
				if mode == "disabled in retry" {
					l.presenter.setClipboardSync(false)
					l.presenter.setClipboardSync(true)
					seq.Add(1)
				}
				time.Sleep(3 * time.Millisecond)
				synctest.Wait()
				cancel()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				r := bytes.NewReader(w.snapshot())
				for _, k := range []int32{0xa2, 'V'} {
					if k == 'V' && wantText {
						expectClipboardPayload(t, r, "new")
					}
					typ, err := proto.ReadType(r)
					if err != nil || typ != proto.CtrlInputEvent {
						t.Fatalf("key %d: %d %v", k, typ, err)
					}
					b, err := proto.ReadN(r, 20)
					if err != nil {
						t.Fatal(err)
					}
					ev, err := proto.ParseInputEvent(b)
					if err != nil || ev.P1 != k || ev.P3 != 1 {
						t.Fatalf("wrong event %+v: %v", ev, err)
					}
				}
				if r.Len() != 0 || f.readCount() != reads {
					t.Fatal("unexpected clipboard traffic or read count", r.Len(), f.readCount())
				}
				if l.clipboardEpoch().warned() != (mode == "over limit") {
					t.Fatal("wrong copy warning before paste")
				}
			})
		})
	}
}

func TestSyncClipboardDelayedOwnerDoesNotBlockKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, f, w, seq := numberedClipboard(t)
		l.applyPeerInfo([]byte("{}"))
		hold := make(chan struct{})
		clipboardRead = func() (string, error) {
			<-hold
			return f.read()
		}
		stop := runPastePoller(t, l)
		defer stop()
		f.set("rendered too late")
		seq.Add(1)
		start := time.Now()
		for range 2 {
			if err := l.beforePaste(l.clipCtx); err != nil {
				t.Error(err)
			}
		}
		if elapsed := time.Since(start); elapsed != 2*clipboardPasteBudget {
			t.Errorf("delayed owner budget %v", elapsed)
		}
		close(hold)
		synctest.Wait()
		if len(w.snapshot()) != 0 || f.readCount() != 1 {
			t.Fatal("queued extra native read or sent expired paste")
		}
		time.Sleep(clipboardPollInterval)
		synctest.Wait()
		// The routine poll may still send a fresh sample, exactly once.
		r := bytes.NewReader(w.snapshot())
		expectClipboardPayload(t, r, "rendered too late")
		if r.Len() != 0 || f.readCount() != 2 {
			t.Fatal("bad recovery after a delayed render")
		}
	})
}

func TestSyncClipboardPasteChord(t *testing.T) {
	for _, c := range []struct {
		keys []int32
		want bool
	}{
		{[]int32{0x11}, true}, {[]int32{0xa3, 0x10}, true}, {[]int32{0xa2, 0xa1}, true},
		{nil, false}, {[]int32{0x10}, false}, {[]int32{0x11, 0x12}, false},
		{[]int32{0x11, 0x5b}, false}, {[]int32{0x11, 'A'}, false},
	} {
		keys := map[proto.InputEvent]struct{}{}
		for _, k := range c.keys {
			keys[proto.InputEvent{Type: proto.InKey, P1: k}] = struct{}{}
		}
		if clipboardPasteChord(keys) != c.want {
			t.Error(c.keys)
		}
	}
}

type viewerClipboardDesktop struct {
	nat.DesktopLink
	wire *decodeWire
}

func (d viewerClipboardDesktop) WriteControl(_ context.Context, typ uint32, data []byte) error {
	return proto.WriteMsg(d.wire, typ, data)
}

func TestSyncClipboardTransportLimit(t *testing.T) {
	for _, account := range []bool{true, false} {
		l, f, w, seq := numberedClipboard(t)
		limit := maxClipboardBytes
		if account {
			l.desktop = viewerClipboardDesktop{wire: w}
			limit = 8192
		}
		l.allowClipboard(&l.presenter.model, true)
		if l.presenter.model.clipboardLimit != limit {
			t.Fatal("UI disagrees with the active route limit")
		}
		for _, text := range []string{"invalid\xfftext", "null\x00text", strings.Repeat("x", limit+1)} {
			l.remoteClipboard(text)
		}
		if len(f.writes()) != 0 {
			t.Fatal("applied a damaged or oversized text")
		}
		for _, n := range []int{8192, 8193, 61432, 61433, maxClipboardBytes, maxClipboardBytes + 1, 5} {
			text := "文" + strings.Repeat("x", n-len("文"))
			f.set(text)
			seq.Add(1)
			before := len(w.snapshot())
			if err := l.flushClipboard(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := l.flushClipboard(t.Context()); err != nil {
				t.Fatal(err)
			}
			r := bytes.NewReader(w.snapshot()[before:])
			if l.clipboardEpoch().warned() != (n > limit) || n > limit && l.clipText != "" {
				t.Fatalf("wrong warning or retained oversized text: account=%t bytes=%d", account, n)
			}
			if n <= limit {
				expectClipboardPayload(t, r, text)
			}
			if r.Len() != 0 {
				t.Fatalf("account=%t length=%d remaining bytes=%d", account, n, r.Len())
			}
		}
		if f.readCount() != 7 {
			t.Error("retried an oversized text")
		}
	}
}

func TestClipboardWarningLifetime(t *testing.T) {
	l, f, w, seq := numberedClipboard(t)
	p := l.presenter
	l.allowClipboard(&p.model, true)
	var refreshes int
	p.schedule = func(fn func()) {
		if !l.clipMu.TryLock() {
			t.Fatal("posted UI while holding the clipboard lock")
		}
		l.clipMu.Unlock()
		refreshes++
		fn()
	}
	p.apply = func(liveSessionModel, liveFrame) []byte { return nil }
	clipboardRead = func() (string, error) {
		_, _ = f.read()
		return "", errClipboardTooLarge
	}
	check := func(want bool) {
		t.Helper()
		if err := l.flushClipboard(t.Context()); err != nil || l.clipboardEpoch().warned() != want || len(w.snapshot()) != 0 {
			t.Fatalf("warning=%t, want %t, err=%v", l.clipboardEpoch().warned(), want, err)
		}
	}
	check(false) // admission baseline
	seq.Add(1)
	check(true)
	check(true)
	if refreshes != 1 || f.readCount() != 1 {
		t.Fatal("repeated an unchanged warning or retried native overflow")
	}
	seq.Add(1)
	check(true)
	if refreshes != 1 {
		t.Fatal("flashed the same warning on another oversized copy")
	}
	l.remoteClipboard("peer")
	check(false)
	if refreshes != 2 || len(f.writes()) != 1 {
		t.Fatal("successful remote write did not retire the warning")
	}
	seq.Add(1)
	check(true)
	p.setClipboardSync(false)
	check(false)
	p.setClipboardSync(true)
	check(false)
	seq.Add(1)
	check(true)
	l.allowClipboard(&p.model, false)
	check(false)
}

func TestClipboardWarningIgnoresStaleRead(t *testing.T) {
	for _, mode := range []string{"newer copy", "remote write", "toggle", "permission", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			l, _, w, seq := numberedClipboard(t)
			l.allowClipboard(&l.presenter.model, true)
			old := l.clipboardEpoch()
			seq.Add(1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clipboardRead = func() (string, error) {
				switch mode {
				case "newer copy":
					seq.Add(1)
				case "remote write":
					l.remoteClipboard("peer")
				case "toggle":
					l.presenter.setClipboardSync(false)
					l.presenter.setClipboardSync(true)
				case "permission":
					l.allowClipboard(&l.presenter.model, false)
				case "timeout":
					cancel()
				}
				return "", errClipboardTooLarge
			}
			if err := l.flushClipboard(ctx); err != nil || old.warned() || l.clipboardEpoch().warned() || len(w.snapshot()) != 0 {
				t.Fatal("published a stale sample", err)
			}
		})
	}
}
