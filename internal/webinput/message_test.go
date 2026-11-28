package webinput_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"opengv/internal/proto"
	"opengv/internal/webinput"
)

func ptr[T any](v T) *T { return &v }

func move(x, y int) webinput.Message {
	return webinput.Message{Type: "input", Kind: "move", X: ptr(x), Y: ptr(y)}
}

func button(name string, down bool, x, y int) webinput.Message {
	return webinput.Message{Type: "input", Kind: "button", X: ptr(x), Y: ptr(y), Button: name, Down: ptr(down)}
}

func wheel(delta, x, y int) webinput.Message {
	return webinput.Message{Type: "input", Kind: "wheel", X: ptr(x), Y: ptr(y), Delta: ptr(delta)}
}

func key(code string, down bool) webinput.Message {
	return webinput.Message{Type: "input", Kind: "key", Code: code, Down: ptr(down)}
}

func reset() webinput.Message { return webinput.Message{Type: "input", Kind: "reset"} }

func TestWireSchema(t *testing.T) {
	all := map[string]any{"type": "input", "kind": "key", "x": 0, "y": 0, "button": "right", "down": false, "delta": -120, "code": "KeyZ"}
	cases := []struct {
		wire string
		want webinput.Message
	}{
		{`{"y":65535,"type":"input","kind":"move","x":0}`, move(0, 65535)},
		{`{"kind":"button","x":2,"y":0,"down":false,"type":"input","button":"middle"}`, button("middle", false, 2, 0)},
		{`{"delta":-240,"type":"input","kind":"wheel","y":1,"x":2}`, wheel(-240, 2, 1)},
		{`{"down":true,"code":"NumpadEnter","type":"input","kind":"key"}`, key("NumpadEnter", true)},
		{`{"kind":"reset","type":"input"}`, reset()},
	}
	for _, tc := range cases {
		t.Run(tc.want.Kind, func(t *testing.T) {
			var m webinput.Message
			if err := json.Unmarshal([]byte(tc.wire), &m); err != nil || !reflect.DeepEqual(m, tc.want) {
				t.Fatalf("decode = %+v, %v; want %+v", m, err, tc.want)
			}
			var fields, roundTrip map[string]any
			if err := json.Unmarshal([]byte(tc.wire), &fields); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(m)
			if err != nil || json.Unmarshal(encoded, &roundTrip) != nil || !reflect.DeepEqual(fields, roundTrip) {
				t.Fatalf("unexpected wire fields: %s; want %s", encoded, tc.wire)
			}
			// Every permitted field is required and non-null. Every non-permitted
			// field must be absent, not merely a zero, empty string or null.
			for field, value := range all {
				if original, exists := fields[field]; exists {
					delete(fields, field)
					rejectFields(t, fields)
					fields[field] = nil
					rejectFields(t, fields)
					fields[field] = original
					continue
				}
				for _, extra := range []any{value, nil, ""} {
					fields[field] = extra
					rejectFields(t, fields)
				}
				delete(fields, field)
			}
		})
	}
}

func rejectFields(t *testing.T, fields map[string]any) {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	rejectJSON(t, string(b))
}

func rejectJSON(t *testing.T, wire string) {
	t.Helper()
	before := key("KeyA", true)
	m := before
	if err := m.UnmarshalJSON([]byte(wire)); err == nil || m != before {
		t.Errorf("accepted invalid JSON or altered the receiver: %q (err=%v)", wire, err)
	}
}

func TestRejectNonCanonicalWireInput(t *testing.T) {
	for _, wire := range []string{
		``, `null`, `[]`, `"input"`, `{}`, `{`, `{"type":"input",}`,
		`{"kind":"reset","type":"input","Type":"input"}`,
		`{"kind":"reset","tYpe":"input"}`,
		`{"kind":"reset","type":"input","state":null}`,
		`{"kind":"reset","kind":"reset","type":"input"}`,
		`{"kind":"reset","type":"connect","\u0074ype":"input"}`,
		`{"kind":"reset","type":"input"} {}`,
		`{"kind":"reset","type":"input"} garbage`,
		`{"kind":"input-mode","type":"input"}`,
		`{"kind":"reset","type":"input-mode"}`,
		`{"kind":"key","type":"input","down":"false","code":"KeyA"}`,
		`{"kind":"key","type":"input","down":0,"code":"KeyA"}`,
		`{"kind":"key","type":"input","down":true,"code":65}`,
		`{"kind":"key","type":"input","down":true,"vk":65}`,
		`{"kind":"move","type":"input","x":"42","y":0}`,
		`{"kind":"move","type":"input","x":{},"y":0}`,
		`{"kind":"move","type":"input","x":0.0,"y":0}`,
		`{"kind":"move","type":"input","x":1e1,"y":0}`,
		`{"kind":"move","type":"input","x":65536,"y":0}`,
		`{"kind":"move","type":"input","x":9223372036854775808,"y":0}`,
		`{"kind":"wheel","type":"input","x":0,"y":0,"delta":0}`,
		`{"kind":"button","type":"input","x":0,"y":0,"down":false,"button":"forward"}`,
		`{"kind":"reset","type":"input","button":""}`,
	} {
		rejectJSON(t, wire)
	}
}

func FuzzInputJSON(f *testing.F) {
	for _, seed := range []string{
		`{"type":"input","kind":"reset"}`, `null`,
		`{"type":"input","kind":"move","x":0,"y":65535}`,
		`{"type":"input","kind":"key","code":"ControlRight","down":true}`,
		`{"type":"input","kind":"key","code":"KeyB","down":false}`,
		`{"type":"input","kind":"button","button":"left","down":true,"x":0,"y":0}`,
		`{"type":"input","kind":"wheel","delta":-360,"x":5,"y":10}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, wire string) {
		var m webinput.Message
		if err := json.Unmarshal([]byte(wire), &m); err != nil {
			return
		}
		var tr webinput.Tracker
		sent := 0
		send := func(e proto.InputEvent) error {
			switch e.Type {
			case proto.InKey, proto.InMouseAbs, proto.InMouseBtn, proto.InMouseWheel:
			default:
				t.Fatalf("not an ordinary input event: %+v", e)
			}
			sent++
			return nil
		}
		if err := tr.Apply(m, send); err != nil {
			t.Fatal(err)
		}
		if err := tr.Reset(send); err != nil || sent > 3 {
			t.Fatalf("invalid event count %d or reset error %v", sent, err)
		}
		before := sent
		if err := tr.Reset(send); err != nil || sent != before {
			t.Fatal("repeated reset was not idempotent")
		}
	})
}
