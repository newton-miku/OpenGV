package host

import (
	"testing"

	"opengv/internal/proto"
)

// textSession builds a session whose only input surface is the text hook, so a
// test can see exactly what would have been typed on the physical desktop.
func textSession(watchOnly bool) (*session, *[]string) {
	var typed []string
	s := &session{
		watchOnly: watchOnly,
		heldKey:   make(map[heldKeyID]heldKey),
		heldBtn:   make(map[int]bool),
		inputOps: &sessionInputOps{
			text: func(text string) { typed = append(typed, text) },
		},
	}
	return s, &typed
}

func TestTypeTextInjectsControlSessionText(t *testing.T) {
	s, typed := textSession(false)
	s.typeText("中文🙂")
	if len(*typed) != 1 || (*typed)[0] != "中文🙂" {
		t.Fatalf("typed = %q", *typed)
	}
}

func TestTypeTextIgnoresWatchOnlySession(t *testing.T) {
	s, typed := textSession(true)
	s.typeText("hello")
	if len(*typed) != 0 {
		t.Fatalf("watch-only session typed %q", *typed)
	}
}

func TestTypeTextCannotStealAppWindowFocus(t *testing.T) {
	s, typed := textSession(false)
	owner := proto.WindowStream{ID: 11, Stream: 2}
	s.inputOwner = owner
	s.typeText("晚到的桌面提交")
	if len(*typed) != 0 || s.inputOwner != owner || s.videoInput.Load() {
		t.Fatal("desktop text reached or displaced an independent window")
	}
	s.releaseApp(owner)
	s.typeText("桌面")
	if len(*typed) != 1 || (*typed)[0] != "桌面" {
		t.Fatal("desktop text did not resume after focus release")
	}
}

func TestTypeTextIgnoresStoppedInput(t *testing.T) {
	s, typed := textSession(false)
	s.stopInput()
	s.typeText("hello")
	if len(*typed) != 0 {
		t.Fatalf("stopped session typed %q", *typed)
	}
}

// The wire payload is a length-prefixed blob, and the control loop rejects
// anything else before it reaches the desktop.
func TestTextInputPayloadShape(t *testing.T) {
	// Watch-only sessions must not be able to type: the control loop refuses any
	// control outside WatchClientControl, and both whitelists stay text-free.
	if proto.WatchClientControl(proto.CtrlTextInput) || proto.WatchHostControl(proto.CtrlTextInput) {
		t.Fatal("text input leaked into the watch-only whitelist")
	}
	if !proto.ValidTextInput([]byte("中文🙂")) {
		t.Fatal("valid text rejected")
	}
}
