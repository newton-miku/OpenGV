package main

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/proto"
)

type clipboardFixture struct {
	mu       sync.Mutex
	text     string
	reads    int
	failures int
	applied  []string
}

func (f *clipboardFixture) read() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.reads <= f.failures {
		return "", errors.New("clipboard busy")
	}
	return f.text, nil
}

func (f *clipboardFixture) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *clipboardFixture) write(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text = s
	f.applied = append(f.applied, s)
	return nil
}

func (f *clipboardFixture) set(s string) {
	f.mu.Lock()
	f.text = s
	f.mu.Unlock()
}

func (f *clipboardFixture) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.applied...)
}

// The hooks are process-wide; every test restores them.
func withClipboard(t *testing.T, f *clipboardFixture) {
	t.Helper()
	oldRead, oldWrite, oldSequence := clipboardRead, clipboardWrite, clipboardSequence
	clipboardRead, clipboardSequence = f.read, nil
	clipboardWrite = func(_ uintptr, s string) (uint32, error) { return 0, f.write(s) }
	t.Cleanup(func() { clipboardRead, clipboardWrite, clipboardSequence = oldRead, oldWrite, oldSequence })
}

func TestRemoteClipboardAppliesOnceAndSuppressesEcho(t *testing.T) {
	f := &clipboardFixture{}
	withClipboard(t, f)
	l := &liveLink{}
	l.remoteClipboard("hello")
	l.remoteClipboard("hello")
	if got := f.writes(); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("local clipboard writes = %v, want exactly one hello", got)
	}
	l.clipMu.Lock()
	known := l.clipText
	l.clipMu.Unlock()
	if known != "hello" {
		t.Fatalf("remembered text = %q, want hello", known)
	}
	l.remoteClipboard(string(make([]byte, maxClipboardBytes+1)))
	if got := f.writes(); len(got) != 1 {
		t.Fatalf("oversized text was applied: %v", got)
	}
	l.presenter = &livePresenter{}
	l.presenter.setClipboardSync(false)
	l.remoteClipboard("from peer while disabled")
	if got := f.writes(); len(got) != 1 {
		t.Fatal("disabled synchronization still wrote to the clipboard")
	}
	l.presenter.setClipboardSync(true)
	l.remoteClipboard("fresh remote copy")
	if got := f.writes(); len(got) != 2 || got[1] != "fresh remote copy" {
		t.Fatal("remote synchronization did not resume")
	}
}

func TestSyncClipboardSeedsThenForwardsLocalCopy(t *testing.T) {
	for _, tc := range []struct {
		name, seed string
		failures   int
	}{
		{"immediate", "seed", 0},
		{"busy once", "before session", 1},
		{"busy repeatedly", "before session", 3},
		{"empty on recovery", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkClipboardForwarding(t, tc.seed, tc.failures)
			})
		})
	}
}

func checkClipboardForwarding(t *testing.T, seed string, failures int) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	f := &clipboardFixture{text: seed, failures: failures}
	withClipboard(t, f)
	l := &liveLink{ctrl: client, presenter: &livePresenter{}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- l.syncClipboard(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("syncClipboard returned %v", err)
		}
	}()

	quiet := func(d time.Duration) {
		t.Helper()
		if err := host.SetReadDeadline(time.Now().Add(d)); err != nil {
			t.Fatal(err)
		}
		if typ, err := proto.ReadType(host); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected no clipboard traffic, got type %d, err %v", typ, err)
		}
	}
	// Stop halfway between the first successful read and the next tick.
	// The very next copy must already be eligible for forwarding.
	quiet(time.Duration(failures)*clipboardPollInterval + clipboardPollInterval/2)
	if got := f.readCount(); got != failures+1 {
		t.Fatalf("read count = %d, want %d", got, failures+1)
	}
	l.clipMu.Lock()
	baseline := l.clipText
	l.clipMu.Unlock()
	if baseline != seed {
		t.Fatalf("baseline = %q, want %q", baseline, seed)
	}
	copyAndExpect := func(text string) {
		t.Helper()
		f.set(text)
		if err := host.SetReadDeadline(time.Now().Add(2 * clipboardPollInterval)); err != nil {
			t.Fatal(err)
		}
		if typ, err := proto.ReadType(host); err != nil || typ != proto.CtrlClipText {
			t.Fatalf("local copy: type %d, err %v", typ, err)
		}
		body, err := proto.ReadBlob(host, maxClipboardBytes)
		if err != nil || string(body) != text {
			t.Fatalf("forwarded text = %q, want %q, err %v", body, text, err)
		}
	}
	copyAndExpect("copied")
	quiet(clipboardPollInterval + clipboardPollInterval/2)
	l.remoteClipboard("peer copy")
	quiet(clipboardPollInterval)
	l.presenter.setClipboardSync(false)
	f.set("copied while off")
	quiet(clipboardPollInterval)
	l.presenter.setClipboardSync(true)
	quiet(clipboardPollInterval)
	copyAndExpect("copied after enabling")
	l.presenter.setClipboardSync(false)
	f.set("disabled for less than a poll")
	l.presenter.setClipboardSync(true)
	quiet(2 * clipboardPollInterval)
	l.presenter.setClipboardSync(true) // idempotent refresh is not a new baseline
	copyAndExpect("new local copy")
}

func TestSyncClipboardCancelWhileSeeding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &clipboardFixture{text: "before session", failures: 3}
		withClipboard(t, f)
		l := &liveLink{}
		l.blockClipboard.Store(true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- l.syncClipboard(ctx) }()
		synctest.Wait()
		time.Sleep(2 * clipboardPollInterval)
		synctest.Wait()
		if f.readCount() != 0 {
			t.Fatal("accessed clipboard before LAN permission")
		}
		l.blockClipboard.Store(false)
		time.Sleep(clipboardPollInterval)
		synctest.Wait()
		if f.readCount() != 1 {
			t.Fatal("expected one failed read after permission")
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil || f.readCount() != 1 {
				t.Fatalf("cancel during retry: reads=%d, err=%v", f.readCount(), err)
			}
		default:
			t.Fatal("cancellation waited for another tick")
		}
	})
}

func TestSyncClipboardIgnoresWatchOnly(t *testing.T) {
	f := &clipboardFixture{text: "secret"}
	withClipboard(t, f)
	for _, l := range []*liveLink{{watchOnly: true}, {videoOnly: true}} {
		if err := l.syncClipboard(t.Context()); err != nil {
			t.Fatalf("read-only sync = %v", err)
		}
	}
	if f.readCount() != 0 || len(f.writes()) != 0 {
		t.Fatal("read-only session touched the clipboard")
	}
}
