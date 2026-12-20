package proto

import (
	"bytes"
	"testing"
)

func TestPublicVideoReply(t *testing.T) {
	for mask := byte(0); mask <= HEVC|AV1; mask++ {
		wire := PublicVideoReply(mask)
		if got, ok := ParsePublicVideoReply(wire); !ok || got != mask {
			t.Fatalf("%d: %x, decoded %d, %v", mask, wire, got, ok)
		}
		for i := range wire {
			if _, ok := ParsePublicVideoReply(wire[:i]); ok {
				t.Fatal("truncation accepted")
			}
		}
	}
	reply := PublicVideoReply(AV1)
	for _, bad := range [][]byte{
		append(bytes.Clone(reply), 0), append([]byte{0}, reply[1:]...),
		Blob([]byte(`{"gameLayoutV1":true}`)), Blob([]byte(`{"desktopCodecsV1":3}`)),
		Blob([]byte(publicVideoPrefix + "4}")), Blob([]byte(publicVideoPrefix + "-1}")),
		Blob([]byte(publicVideoPrefix + `1,"deviceId":"other"}`)),
		Blob([]byte(publicVideoPrefix + `0,"desktopCodecsV1":2}`)),
	} {
		if _, ok := ParsePublicVideoReply(bad); ok {
			t.Errorf("unexpected opt-in for %q", bad)
		}
	}
}

func TestControlExtensionScopes(t *testing.T) {
	if !ToolHostControl(CtrlTerminalMux) || !ToolClientControl(CtrlTerminalMux) {
		t.Fatal("terminal multiplexer is a bidirectional tool")
	}
	for _, typ := range []uint32{CtrlTerminalMux, CtrlVideoAVC, CtrlStreamSize} {
		if WatchHostControl(typ) || WatchClientControl(typ) {
			t.Errorf("view-only session accepted %d", typ)
		}
	}
}
