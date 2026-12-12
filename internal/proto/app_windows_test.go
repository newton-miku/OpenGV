package proto

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestAppWindowWire(t *testing.T) {
	key := WindowStream{ID: 0xfabe123456789abc, Stream: 42}
	for _, q := range []AppWindowRequest{{Op: WindowList}, {WindowStream: key, Op: WindowPull}, {WindowStream: key, Op: WindowClose}, {WindowStream: key, Op: WindowBlur}, {WindowStream: key, Op: WindowInput, X: 65535, Y: 421, Event: InputEvent{Type: InMouseBtn, P1: 1, P2: 1}}} {
		b := q.Marshal()
		if got, err := ParseAppWindowRequest(b); err != nil || got != q {
			t.Fatalf("%+v: %v, %v", q, got, err)
		}
		for i := range b {
			if _, err := ParseAppWindowRequest(b[:i]); err == nil {
				t.Fatalf("accepted truncated operation %d at %d", q.Op, i)
			}
		}
		if _, err := ParseAppWindowRequest(append(b, 1)); err == nil {
			t.Fatal("accepted trailing data")
		}
	}
	for _, q := range []AppWindowRequest{{Op: WindowPull}, {WindowStream: key, Op: WindowList}, {WindowStream: key, Op: WindowInput, Event: InputEvent{Type: InMouseRel}}, {WindowStream: key, Op: 99}} {
		if _, err := ParseAppWindowRequest(q.Marshal()); err == nil {
			t.Fatal("accepted invalid request", q)
		}
	}
	f := AppWindowFrame{WindowStream: key, Status: WindowImage, InputBlocked: true, JPEG: []byte{10, 20}}
	if got, err := ParseAppWindowFrame(f.Marshal()); err != nil || !got.InputBlocked || got.WindowStream != key || got.Status != WindowImage || !bytes.Equal(got.JPEG, f.JPEG) {
		t.Fatal(got, err)
	}
	for _, b := range [][]byte{nil, key.header(WindowImage), append(key.header(WindowGone), 1), make([]byte, MaxAppWindowFrame+1)} {
		if _, err := ParseAppWindowFrame(b); err == nil {
			t.Fatal("accepted invalid reply")
		}
	}
	for _, typ := range []uint32{CtrlAppWindowRequest, CtrlAppWindowList, CtrlAppWindowFrame} {
		if WatchClientControl(typ) || WatchHostControl(typ) {
			t.Fatal("watch scope expanded")
		}
	}
}

func TestAppWindowCatalogRejectsAmbiguousSources(t *testing.T) {
	item := AppWindow{ID: 1, Title: "会议纪要", Width: 123, Height: 345}
	for _, l := range []AppWindowList{{Windows: []AppWindow{item, item}}, {Denied: true, Windows: []AppWindow{item}}, {Windows: []AppWindow{{Title: "未标识"}}}} {
		b, _ := json.Marshal(l)
		if _, err := ParseAppWindowList(b); err == nil {
			t.Fatal(l)
		}
	}
}
