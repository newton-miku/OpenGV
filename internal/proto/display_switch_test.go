package proto

import (
	"encoding/binary"
	"testing"
)

func TestDisplaySwitchWire(t *testing.T) {
	req := DisplaySwitchRequest{ID: 734, Index: 2}
	b := req.Marshal()
	if got, err := ParseDisplaySwitchRequest(b); err != nil || got != req {
		t.Fatalf("request = %+v, %v", got, err)
	}
	for _, raw := range [][]byte{b[:7], append(b, 0), (DisplaySwitchRequest{Index: 2}).Marshal()} {
		if _, err := ParseDisplaySwitchRequest(raw); err == nil {
			t.Errorf("accepted invalid request %x", raw)
		}
	}
	for _, status := range []uint32{DisplaySwitchApplied, DisplaySwitchRejected, DisplaySwitchRestored} {
		r := DisplaySwitchResult{ID: req.ID, Index: 2, Status: status, Width: 1920, Height: 1080, FirstFrame: 65535}
		if status == DisplaySwitchRejected {
			r.Width, r.Height = 0, 0
		}
		raw := r.Marshal()
		if got, err := ParseDisplaySwitchResult(raw); err != nil || got != r {
			t.Errorf("result = %+v, %v; want %+v", got, err, r)
		}
	}
	good := DisplaySwitchResult{ID: 1, Width: 1920, Height: 1080}.Marshal()
	for _, x := range []struct {
		field int
		val   uint32
	}{{0, 0}, {2, 99}, {3, 0}, {3, 8193}, {4, 1079}, {5, 65536}} {
		bad := append([]byte(nil), good...)
		binary.LittleEndian.PutUint32(bad[x.field*4:], x.val)
		if _, err := ParseDisplaySwitchResult(bad); err == nil {
			t.Errorf("accepted field %d = %d", x.field, x.val)
		}
	}
	if _, err := ParseDisplaySwitchResult(good[:23]); err == nil {
		t.Error("accepted shortened result")
	}
}
