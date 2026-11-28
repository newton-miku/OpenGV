package main

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestWatchSessionDoesNotFallBackToControl(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	if err := host.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := negotiateSession(client, "fixture password", nil, true, nil)
		_ = client.Close()
		done <- err
	}()
	if err := expectFixtureWord(host, proto.CtrlWatchHello, proto.ProtoVersion); err != nil {
		t.Fatal(err)
	}
	// The old protocol replies with AuthResult rather than WatchReady.
	// Stop on its header, without sending a password or a legacy Hello.
	if err := proto.WriteMsg(host, proto.CtrlAuthResult, nil); err != nil {
		t.Fatal(err)
	}
	if typ, err := proto.ReadType(host); !errors.Is(err, io.EOF) {
		t.Fatalf("watch continued as legacy control: %d, %v", typ, err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "未确认仅观看模式") {
		t.Fatalf("missing clear downgrade error: %v", err)
	}
}

func TestWatchClientRejectsClipboardHeader(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	if err := host.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	l := &liveLink{ctrl: client, watchOnly: true}
	done := make(chan error, 1)
	go func() { done <- l.readControl() }()
	if err := proto.WriteMsg(host, proto.CtrlClipText, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "意外控制消息") {
			t.Fatalf("watch clipboard check: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("watch tried to read the clipboard body")
	}
}
