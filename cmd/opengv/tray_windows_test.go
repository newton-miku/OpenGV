package main

import (
	"testing"

	"github.com/egoist/mygo"
)

type trayBoundsStub struct{ rect mygo.Rectangle }

func (i *trayBoundsStub) Bounds() mygo.Rectangle { return i.rect }
func (i *trayBoundsStub) Destroy()               {}

type trayStatusStub struct {
	trayBoundsStub
	registered bool
}

func (i *trayStatusStub) OpenGVTrayRegistered() bool { return i.registered }

func TestResidentTrayCloseWithoutIcon(t *testing.T) {
	var absent *residentTray
	if absent.closeAction() != closeNormally || (&residentTray{}).closeAction() != closeNormally {
		t.Fatal("synchronous failure must allow an ordinary close")
	}
	plain := &trayBoundsStub{}
	resident := &residentTray{tray: plain}
	for _, rect := range []mygo.Rectangle{{}, {Width: 16}, {Height: 16}} {
		plain.rect = rect
		if resident.closeAction() != minimizeToTaskbar {
			t.Fatal("an unverified icon cannot be the only way back")
		}
	}
	plain.rect = mygo.Rectangle{X: -16, Width: 16, Height: 16}
	if resident.closeAction() != hideToTray {
		t.Fatal("an icon on a secondary monitor is valid")
	}
}

func TestResidentTrayRegistrationChanges(t *testing.T) {
	icon := &trayStatusStub{}
	resident := &residentTray{tray: icon}
	for _, registered := range []bool{false, true, false, true} {
		icon.registered = registered
		// The collapsed overflow has no bounds. A stale rectangle alone
		// must not override a more recent refusal after Explorer restarts.
		icon.rect = mygo.Rectangle{}
		expect := hideToTray
		if !registered {
			icon.rect = mygo.Rectangle{Width: 16, Height: 16}
			expect = minimizeToTaskbar
		}
		if resident.closeAction() != expect {
			t.Fatalf("registration=%v, expected action %d", registered, expect)
		}
		resident.quitting = true
		if resident.closeAction() != closeNormally {
			t.Fatal("explicit quit must not be intercepted")
		}
		resident.quitting = false
	}
}
