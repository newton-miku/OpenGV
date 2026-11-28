// Package webinput translates ordinary browser keyboard and pointer input into
// native OpenGV events. It neither opens a connection nor injects OS input.
package webinput

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"opengv/internal/proto"
)

// Message is one browser input event. Pointers distinguish zero/false from a
// missing field. Button and wheel events must include their pointer position.
type Message struct {
	Type   string `json:"type"`
	Kind   string `json:"kind"`
	X      *int   `json:"x,omitempty"`
	Y      *int   `json:"y,omitempty"`
	Button string `json:"button,omitempty"`
	Down   *bool  `json:"down,omitempty"`
	Delta  *int   `json:"delta,omitempty"`
	Code   string `json:"code,omitempty"`
}

var errFields = errors.New("webinput: missing or unexpected input fields")

// UnmarshalJSON accepts one exact, flat input object, not a union of control
// messages. encoding/json's normal case folding, duplicate-name overwrite and
// silent null handling are not suitable at this boundary. No partial message
// is installed on failure.
func (m *Message) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("webinput: expected an input object")
	}
	var next Message
	slots := map[string]any{
		"type": &next.Type, "kind": &next.Kind, "x": &next.X, "y": &next.Y,
		"button": &next.Button, "down": &next.Down, "delta": &next.Delta, "code": &next.Code,
	}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok {
			return errFields
		}
		dst, ok := slots[name]
		if !ok { // Unknown, wrong case, or already consumed.
			return errFields
		}
		delete(slots, name)
		if err := d.Decode(dst); err != nil {
			return errors.New("webinput: incorrect field type")
		}
		// null is not omission. No valid string field can be empty either.
		switch p := dst.(type) {
		case *string:
			if *p == "" {
				return errFields
			}
		case **int:
			if *p == nil {
				return errFields
			}
		case **bool:
			if *p == nil {
				return errFields
			}
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return errFields
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("webinput: trailing input data")
	}
	if _, err := next.translate(); err != nil {
		return err
	}
	*m = next
	return nil
}

type shape struct{ x, y, button, down, delta, code bool }

var shapes = map[string]shape{
	"move":   {x: true, y: true},
	"button": {x: true, y: true, button: true, down: true},
	"wheel":  {x: true, y: true, delta: true},
	"key":    {code: true, down: true},
	"reset":  {},
}

type command struct {
	position proto.InputEvent // sent immediately before a button or wheel
	event    proto.InputEvent // zero only for reset
}

func (m Message) translate() (command, error) {
	var c command
	want, known := shapes[m.Kind]
	if m.Type != "input" || !known {
		return c, errors.New("webinput: unsupported input type or kind")
	}
	got := shape{x: m.X != nil, y: m.Y != nil, button: m.Button != "", down: m.Down != nil, delta: m.Delta != nil, code: m.Code != ""}
	if got != want {
		return c, errFields
	}
	if want.x {
		x, y := *m.X, *m.Y
		if x < 0 || x > 65535 || y < 0 || y > 65535 {
			return c, errors.New("webinput: coordinates must be in 0..65535")
		}
		c.position = proto.InputEvent{Type: proto.InMouseAbs, P1: int32(x), P2: int32(y)}
	}
	switch m.Kind {
	case "move":
		c.event, c.position = c.position, proto.InputEvent{}
	case "button":
		var id int32 // native protocol numbers, not DOM MouseEvent.button
		switch m.Button {
		case "left":
			id = 1
		case "right":
			id = 2
		case "middle":
			id = 3
		default:
			return command{}, errors.New("webinput: unsupported mouse button")
		}
		c.event = proto.InputEvent{Type: proto.InMouseBtn, P1: id, P2: bit(*m.Down)}
	case "wheel":
		switch delta := *m.Delta; delta {
		case -360, -240, -120, 120, 240, 360:
			c.event = proto.InputEvent{Type: proto.InMouseWheel, P1: int32(delta)}
		default:
			return command{}, errors.New("webinput: wheel delta must be one to three signed notches")
		}
	case "key":
		k, ok := physicalKeys[m.Code]
		if !ok {
			return command{}, errors.New("webinput: unsupported physical key")
		}
		c.event = proto.InputEvent{Type: proto.InKey, P1: k.vk, P2: k.scan, P3: bit(*m.Down), P4: k.e0}
	}
	return c, nil
}

func bit(v bool) int32 {
	if v {
		return 1
	}
	return 0
}
