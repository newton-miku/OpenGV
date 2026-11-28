package main

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"opengv/internal/proto"
)

type clipboardFixture struct {
	mu      sync.Mutex
	text    string
	applied []string
}

func (f *clipboardFixture) read() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *clipboardFixture) write(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	oldRead, oldWrite := clipboardRead, clipboardWrite
	clipboardRead, clipboardWrite = f.read, f.write
	t.Cleanup(func() { clipboardRead, clipboardWrite = oldRead, oldWrite })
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
}

func TestSyncClipboardSeedsThenForwardsLocalCopy(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	f := &clipboardFixture{text: "seed"}
	withClipboard(t, f)
	l := &liveLink{ctrl: client}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.syncClipboard(ctx) }()

	// The text present at session start is seeded, never shipped.
	if err := host.SetReadDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if typ, err := proto.ReadType(host); err == nil {
		t.Fatalf("seeded clipboard was sent as message %d", typ)
	}
	if err := host.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	f.set("copied")
	typ, err := proto.ReadType(host)
	if err != nil {
		t.Fatalf("local copy was not forwarded: %v", err)
	}
	if typ != proto.CtrlClipText {
		t.Fatalf("forwarded message type = %d, want CtrlClipText", typ)
	}
	body, err := proto.ReadBlob(host, maxClipboardBytes)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "copied" {
		t.Fatalf("forwarded text = %q, want copied", body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("syncClipboard returned %v", err)
	}
	if err := l.send(proto.CtrlClipText, proto.Blob([]byte("x"))); err == nil {
		t.Fatal("send after cancel unexpectedly succeeded")
	}
}

func TestSyncClipboardIgnoresWatchOnly(t *testing.T) {
	f := &clipboardFixture{text: "secret"}
	withClipboard(t, f)
	l := &liveLink{watchOnly: true}
	if err := l.syncClipboard(context.Background()); err != nil {
		t.Fatalf("watch-only sync = %v", err)
	}
	if got := f.writes(); len(got) != 0 {
		t.Fatalf("watch-only session touched the clipboard: %v", got)
	}
}
