package proto

import (
	"bytes"
	"testing"
)

func TestVideoRepairWire(t *testing.T) {
	if CtrlVideoRepair != 64 || WatchClientControl(CtrlVideoRepair) || ToolClientControl(CtrlVideoRepair) ||
		WatchHostControl(CtrlVideoRepair) || ToolHostControl(CtrlVideoRepair) {
		t.Fatal("LAN repair must not be a watch, tool or general host message")
	}
	want := VideoRepair{FrameID: 0x1234, FragCount: 256, First: 0, Last: 255}
	raw := want.Marshal()
	if !bytes.Equal(raw, []byte{0x34, 0x12, 0, 1, 0, 0, 0xff, 0}) {
		t.Fatalf("wire %x", raw)
	}
	for _, r := range []VideoRepair{want, {0, 2, 1, 1}, {65535, 256, 254, 255}} {
		if got, err := ParseVideoRepair(r.Marshal()); err != nil || got != r {
			t.Fatal(got, err)
		}
	}
	for _, r := range []VideoRepair{{0, 1, 0, 0}, {0, 0, 0, 0}, {1, 257, 1, 2}, {0, 256, 0, 256}, {0, 3, 2, 1}} {
		if _, err := ParseVideoRepair(r.Marshal()); err == nil || r.Valid() {
			t.Fatal("invalid packet accepted", r)
		}
	}
	for _, b := range [][]byte{nil, raw[:7], append(raw, 0)} {
		if _, err := ParseVideoRepair(b); err == nil {
			t.Fatal("invalid size accepted", len(b))
		}
	}
}
