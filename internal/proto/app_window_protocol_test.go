package proto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAppWindowCaptureDenialCompatibility(t *testing.T) {
	for _, v := range []bool{false, true} {
		list := AppWindowList{CaptureDeniedV1: v, Native: true}
		b, _ := json.Marshal(list)
		if got, err := ParseAppWindowList(b); err != nil || got.CaptureDeniedV1 != v {
			t.Fatal("lost optional permission hint")
		}
	}
	if _, err := ParseAppWindowList([]byte(`{"denied":true,"captureDeniedV1":true}`)); err == nil {
		t.Fatal("denied catalog advertised an authorized capability")
	}
	key := WindowStream{ID: 5, Stream: 7}
	b := AppWindowFrame{WindowStream: key, Status: WindowUnavailable, InputBlocked: true}.Marshal()
	if !bytes.Equal(b, key.header(WindowUnavailable|128)) {
		t.Fatal("capture denial changed legacy framing")
	}
	if f, err := ParseAppWindowFrame(b); err != nil || f.Status != WindowUnavailable || !f.InputBlocked || f.Native != nil || len(f.JPEG) != 0 {
		t.Fatal("capture denial should have no payload")
	}
}

func TestAppWindowWire(t *testing.T) {
	key := WindowStream{ID: 0xfabe123456789abc, Stream: 42}
	for _, q := range []AppWindowRequest{{Op: WindowList}, {WindowStream: key, Op: WindowPull}, {WindowStream: key, Op: WindowPullNative, Width: 1280, Height: 800}, {WindowStream: key, Op: WindowClose}, {WindowStream: key, Op: WindowBlur}, {WindowStream: key, Op: WindowInput, X: 65535, Y: 421, Event: InputEvent{Type: InMouseBtn, P1: 1, P2: 1}}} {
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
	for _, q := range []AppWindowRequest{{Op: WindowPull}, {WindowStream: key, Op: WindowList}, {WindowStream: key, Op: WindowInput, Event: InputEvent{Type: InMouseRel}}, {WindowStream: key, Op: WindowPullNative, Width: 1920}, {WindowStream: key, Op: WindowPullNative, Width: 8200, Height: 720}, {WindowStream: key, Op: 99}} {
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
	for _, l := range []AppWindowList{{Windows: []AppWindow{item, item}}, {Denied: true, Windows: []AppWindow{item}}, {Denied: true, TextInput: true}, {Windows: []AppWindow{{Title: "未标识"}}}} {
		b, _ := json.Marshal(l)
		if _, err := ParseAppWindowList(b); err == nil {
			t.Fatal(l)
		}
	}
}

func TestAppWindowNativeInfo(t *testing.T) {
	key := WindowStream{ID: 93, Stream: 3}
	info := &NativeWindowInfo{Width: 1920, Height: 1200, DPI: 144, Title: "示例文档", Icon: make([]byte, AppIconEdge*AppIconEdge*4), Resizable: true}
	info.WindowHints = WindowHints{Cursor: AppCursorText, CaretX: 32, CaretY: 60, CaretH: 23}
	f := AppWindowFrame{WindowStream: key, Native: info, Status: WindowImage, JPEG: []byte{42}}
	b := f.Marshal()
	got, err := ParseAppWindowFrame(b)
	if err != nil || got.Native == nil || got.Native.WindowHints != info.WindowHints || got.Native.Title != info.Title || got.Native.DPI != 144 || !got.Native.Resizable || !bytes.Equal(got.Native.Icon, info.Icon) || !bytes.Equal(got.JPEG, f.JPEG) {
		t.Fatal("native metadata did not survive a round trip", err)
	}
	for _, n := range []int{13, 14, 15, len(b) - 2, len(b) - 1} {
		if _, err := ParseAppWindowFrame(b[:n]); err == nil {
			t.Fatal("accepted truncated metadata", n)
		}
	}
	for _, bad := range []NativeWindowInfo{{Width: 1, Height: 1, DPI: 0}, {Width: 1, Height: 1, DPI: 96, Icon: []byte{0}}, {Width: 40000, Height: 12, DPI: 96}} {
		f.Native = &bad
		if _, err := ParseAppWindowFrame(f.Marshal()); err == nil {
			t.Fatal("bad native info accepted")
		}
	}
	for _, h := range []WindowHints{{Cursor: 255}, {CaretX: 3}, {CaretY: -1, CaretH: 1}, {CaretX: 1920, CaretH: 20}, {CaretY: 1199, CaretH: 2}, {CaretH: -1}, {CaretH: 1201}} {
		bad := *info
		bad.WindowHints = h
		f.Native = &bad
		if _, err := ParseAppWindowFrame(f.Marshal()); err == nil {
			t.Fatal("bad caret/shape accepted", h)
		}
	}
	f.Status, f.JPEG, f.Native = WindowGone, nil, info
	if _, err := ParseAppWindowFrame(f.Marshal()); err == nil {
		t.Fatal("metadata leaked after close")
	}
}

func TestAppWindowTextWire(t *testing.T) {
	key := WindowStream{ID: 1, Stream: 2}
	full := strings.Repeat("🙂", MaxAppWindowTextBytes/4)
	for _, text := range []string{" ", "你好，OpenGV！👋", "e\u0301", full} {
		q := AppWindowRequest{WindowStream: key, Op: WindowText, Text: text}
		got, err := ParseAppWindowRequest(q.Marshal())
		if err != nil || q != got || len(q.Marshal()) > MaxAppWindowRequest {
			t.Fatalf("commit failed (%d bytes): %v", len(text), err)
		}
	}
	for _, text := range []string{"", "a\nb", "\t", "a\x00", "\x7f", "\u0085", "\u2028", "\u2029", "\xff", full + "!", full[:len(full)-1]} {
		q := AppWindowRequest{WindowStream: key, Op: WindowText, Text: text}
		if _, err := ParseAppWindowRequest(q.Marshal()); err == nil || ValidAppWindowText(text) {
			t.Fatalf("invalid commit accepted (%d bytes)", len(text))
		}
	}
	for _, wrong := range []WindowStream{{}, {ID: 1}, {Stream: 2}} {
		if _, err := ParseAppWindowRequest(append(wrong.header(WindowText), 'a')); err == nil {
			t.Fatal("text must identify a stream")
		}
	}
	old, err := ParseAppWindowList([]byte(`{"native":true}`))
	if err != nil || old.TextInput {
		t.Fatal("older host implicitly enabled text")
	}
}
