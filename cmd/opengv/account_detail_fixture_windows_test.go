//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/ident"
	"opengv/internal/nat"
)

// startDetailFixture is the second login for the native account-window test.
// Emit generated video only. A temporary directory synchronizes the UI probe
// and receiver without adding any test-only commands to the shipped client.
func startDetailFixture(t *testing.T, parent context.Context, api *account.Client, seed account.LoginResult, gates string) func() {
	t.Helper()
	idr := encodeMyGoFixture(t, 640, 480)
	ctx, stop := context.WithCancel(parent)
	ready, negotiated, frames := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	receiverDone := make(chan error, 1)
	r := desktopReceiver{api: api, login: desktopLogin{seed.Token, seed.Snapshot.DeviceID}, mode: account.DesktopAsk,
		decisions: make(chan desktopDecision, 1), options: nat.ProbeOptions{LoopbackOnly: true},
		authorize: func(c context.Context) (func(), error) { return func() {}, c.Err() },
		serve: func(c context.Context, p *nat.DesktopPeer, id, name string, _ uint32, _ desktopExtraConsent) error {
			if id != seed.Snapshot.DeviceID {
				return errors.New("detail fixture: unexpected receiver")
			}
			return serveMyGoDesktopVideo(c, p, idr, 640, 480, ident.PeerInfo{DeviceID: id, DeviceName: name, OS: "Windows fixture", Version: "detail-test", Encoder: "H.264"}, nil, negotiated, frames, nil)
		},
	}
	go func() {
		receiverDone <- r.run(ctx, func(s desktopReceiverState, displayed chan struct{}) {
			once.Do(func() { close(ready) })
			if s.request != nil {
				_ = s.request.Decide(!s.request.ByID && !s.request.WatchOnly && !s.request.FilesOnly)
			}
			if displayed != nil {
				close(displayed)
			}
		})
	}()
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		select {
		case <-negotiated:
		case <-ctx.Done():
			return
		}
		if err := os.WriteFile(filepath.Join(gates, "negotiated"), nil, 0600); err != nil {
			t.Errorf("signal negotiated: %v", err)
			stop()
			return
		}
		tick := time.NewTicker(30 * time.Millisecond)
		defer tick.Stop()
		for _, step := range []string{"send-frame", "end-session"} {
			for {
				if _, err := os.Stat(filepath.Join(gates, step)); err == nil {
					break
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Errorf("read fixture gate: %v", err)
					stop()
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
			if step == "send-frame" {
				close(frames)
			} else {
				stop()
			}
		}
	}()
	cleanup := func() {
		stop()
		<-syncDone
		select {
		case err := <-receiverDone:
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, account.ErrSession) {
				t.Errorf("detail fixture receiver: %v", err)
			}
		case <-time.After(8 * time.Second):
			t.Error("detail receiver did not exit")
		}
	}
	select {
	case <-ready:
	case err := <-receiverDone:
		stop()
		<-syncDone
		t.Fatalf("start detail receiver: %v", err)
	case <-ctx.Done():
		cleanup()
		t.Fatal(ctx.Err())
	}
	return cleanup
}
