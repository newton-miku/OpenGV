package nat

import (
	"encoding/binary"
	"testing"

	"opengv/internal/proto"
)

func desktopTextBlob(s string) []byte {
	b := make([]byte, 4+len(s))
	binary.LittleEndian.PutUint32(b, uint32(len(s)))
	copy(b[4:], s)
	return b
}

func desktopInputFrame(typ uint32) []byte {
	b := make([]byte, 20)
	binary.LittleEndian.PutUint32(b, typ)
	return b
}

func TestValidDesktopMessageAcceptsRemoteControls(t *testing.T) {
	for _, typ := range []uint32{proto.InMouseAbs, proto.InMouseRel, proto.InMouseBtn, proto.InMouseWheel, proto.InKey} {
		if !validDesktopMessage(true, proto.CtrlInputEvent, desktopInputFrame(typ)) {
			t.Fatalf("controller input type %d rejected", typ)
		}
	}
	if !validDesktopMessage(true, proto.CtrlClipText, desktopTextBlob("hello")) {
		t.Fatal("controller clipboard text rejected")
	}
	if !validDesktopMessage(true, proto.CtrlTextInput, desktopTextBlob("中文🙂")) {
		t.Fatal("controller text input rejected")
	}
	// Text runs one way only: a host has no text panel to type into.
	if validDesktopMessage(false, proto.CtrlTextInput, desktopTextBlob("text")) {
		t.Fatal("host text input accepted")
	}
	if !validDesktopMessage(true, proto.CtrlSetMouseMode, []byte{1, 0, 0, 0}) {
		t.Fatal("controller mouse mode rejected")
	}
	if !validDesktopMessage(true, proto.CtrlSAS, make([]byte, 4)) {
		t.Fatal("controller secure attention request rejected")
	}
	if !validDesktopMessage(false, proto.CtrlClipText, desktopTextBlob("hello")) {
		t.Fatal("host clipboard text rejected")
	}
	if !validDesktopMessage(false, proto.CtrlSASResult, make([]byte, 4)) {
		t.Fatal("host secure attention result rejected")
	}
	// The file service rides the desktop control channel in both directions.
	if !validDesktopMessage(true, proto.CtrlSvcData, desktopTextBlob("bytes")) {
		t.Fatal("controller file service fragment rejected")
	}
	if !validDesktopMessage(false, proto.CtrlSvcData, desktopTextBlob("bytes")) {
		t.Fatal("host file service fragment rejected")
	}
}

func TestValidDesktopMessageRejectsMalformedRemoteControls(t *testing.T) {
	for _, tt := range []struct {
		name           string
		fromController bool
		typ            uint32
		body           []byte
	}{
		{"secure attention without a payload", true, proto.CtrlSAS, nil},
		{"mouse mode with a long payload", true, proto.CtrlSetMouseMode, make([]byte, 8)},
		{"clipboard with a lying length", true, proto.CtrlClipText, []byte{9, 0, 0, 0, 'x'}},
		{"clipboard without a blob", false, proto.CtrlClipText, []byte{0, 0}},
		{"text input with a lying length", true, proto.CtrlTextInput, []byte{9, 0, 0, 0, 'x'}},
		{"text input past the limit", true, proto.CtrlTextInput, make([]byte, 4+proto.MaxTextInputBytes+1)},
		{"secure attention result with a long payload", false, proto.CtrlSASResult, make([]byte, 8)},
		{"unknown input type", true, proto.CtrlInputEvent, desktopInputFrame(77)},
		{"unknown control", true, 250, nil},
		{"file service fragment with a lying length", false, proto.CtrlSvcData, []byte{9, 0, 0, 0, 'x'}},
		{"file service fragment past the chunk limit", true, proto.CtrlSvcData, make([]byte, 4+desktopToolChunk+1)},
	} {
		if validDesktopMessage(tt.fromController, tt.typ, tt.body) {
			t.Fatalf("%s was accepted", tt.name)
		}
	}
}
