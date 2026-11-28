//go:build windows || linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"errors"
	"testing"
)

func TestSessionRoleSharedAndExclusive(t *testing.T) {
	dir := t.TempDir()
	open := func(incoming bool) func() {
		t.Helper()
		release, err := acquireSessionRoleIn(dir, incoming)
		if err != nil {
			t.Fatalf("acquire incoming=%t: %v", incoming, err)
		}
		t.Cleanup(release)
		return release
	}
	busy := func(incoming bool) {
		t.Helper()
		release, err := acquireSessionRoleIn(dir, incoming)
		if release != nil {
			release()
		}
		if !errors.Is(err, errSessionRoleBusy) {
			t.Fatalf("acquire incoming=%t while busy: got %v", incoming, err)
		}
	}

	first, second := open(false), open(false)
	busy(true)
	first()
	first()
	busy(true)
	second()

	incoming := open(true)
	busy(false)
	busy(true)
	incoming()
	open(false)()
}
