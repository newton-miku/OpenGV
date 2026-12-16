package nat

import (
	"encoding/binary"
	"testing"

	"github.com/pion/webrtc/v4"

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

// Account clipboard updates are optional. Never truncate a UTF-8 body or
// lose the next reliable control message over an old, over-budget copy.
func TestDesktopPeerClipboardBudget(t *testing.T) {
	t.Run("reassembled direct payload", func(t *testing.T) {
		for _, viewer := range []bool{false, true} {
			p := &DirectPeer{controller: viewer, messages: make(chan DesktopMessage, 3)}
			header := proto.U32(proto.CtrlClipText)
			oversize := proto.Blob(make([]byte, proto.DesktopClipboardBytes+1))
			p.deliver(header, oversize)
			if err := p.WriteControl(t.Context(), proto.CtrlClipText, oversize); err != ErrDirectMessageTooLarge {
				t.Fatalf("oversized direct write: %v", err)
			}
			p.deliver(header, proto.Blob(make([]byte, proto.DesktopClipboardBytes)))
			p.deliver(header, proto.Blob([]byte("ok")))
			if len(p.messages) != 2 || len((<-p.messages).Payload) != 4+proto.DesktopClipboardBytes || string((<-p.messages).Payload[4:]) != "ok" {
				t.Fatal("direct and ICE disagree on the clipboard budget")
			}
		}
	})
	packet := func(typ uint32, body []byte) webrtc.DataChannelMessage {
		data := make([]byte, 5+len(body))
		data[0] = desktopControl
		binary.LittleEndian.PutUint32(data[1:], typ)
		copy(data[5:], body)
		return webrtc.DataChannelMessage{Data: data}
	}
	for _, ctrl := range []bool{false, true} {
		peer := func() *DesktopPeer {
			return &DesktopPeer{controller: ctrl, done: make(chan struct{}), messages: make(chan DesktopMessage, 2)}
		}
		p := peer()
		p.granted.Store(true)
		ok := proto.Blob(make([]byte, proto.DesktopClipboardBytes))
		if len(packet(proto.CtrlClipText, ok).Data) != desktopMaxControl {
			t.Fatal("clipboard budget disagrees with the control envelope")
		}
		p.receiveControl(packet(proto.CtrlClipText, ok))
		for _, n := range []int{8193, 61432, 61433, 1 << 20} {
			body := proto.Blob(make([]byte, n))
			p.receiveControl(packet(proto.CtrlClipText, body))
			if p.WriteControl(t.Context(), proto.CtrlClipText, body) != errDesktopMessage {
				t.Fatal("allowed outbound text beyond the ICE budget", n)
			}
		}
		keepalive := uint32(proto.CtrlPing)
		if ctrl {
			keepalive = proto.CtrlPong
		}
		p.receiveControl(packet(keepalive, nil))
		if p.check(t.Context()) != nil || len(p.messages) != 2 {
			t.Fatal("lost connection or queued oversized text")
		}
		if msg := <-p.messages; msg.Type != proto.CtrlClipText || len(msg.Payload) != len(ok) {
			t.Fatal("lost in-budget text")
		}
		if msg := <-p.messages; msg.Type != keepalive {
			t.Fatal("lost message following skipped copy")
		}
		for _, kind := range []string{"before grant", "string", "other type", "bad blob", "over legacy limit"} {
			q := peer()
			q.granted.Store(kind != "before grant")
			m := packet(proto.CtrlClipText, proto.Blob(make([]byte, 8193)))
			switch kind {
			case "string":
				m.IsString = true
			case "other type":
				binary.LittleEndian.PutUint32(m.Data[1:], keepalive)
			case "bad blob":
				m.Data[5]++
			case "over legacy limit":
				m = packet(proto.CtrlClipText, proto.Blob(make([]byte, 1<<20+1)))
			}
			q.receiveControl(m)
			if q.check(t.Context()) != ErrDesktopClosed || len(q.messages) != 0 {
				t.Fatal("relaxed desktop admission:", kind)
			}
		}
	}
}
