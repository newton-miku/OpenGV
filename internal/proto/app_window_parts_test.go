package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// Pin the wire budget independently of the writer and its validator.
const windowPartPayload = 8192 - 12

func TestAppWindowPartsBoundaries(t *testing.T) {
	for _, reply := range []struct {
		typ   uint32
		limit int
	}{{CtrlAppWindowList, 512 << 10}, {CtrlAppWindowFrame, 768 << 10}} {
		var a AppWindowAssembler
		for _, n := range []int{1, windowPartPayload - 1, windowPartPayload, windowPartPayload + 1, 2 * windowPartPayload, reply.limit} {
			data := make([]byte, n)
			for i := range data {
				data[i] = byte(i % 251)
			}
			offset := 0
			err := WriteAppWindowParts(reply.typ, data, func(part []byte) error {
				end := min(offset+windowPartPayload, n)
				if offset >= n || len(part) != 12+end-offset || !ValidAppWindowPart(part) ||
					binary.LittleEndian.Uint32(part) != reply.typ ||
					binary.LittleEndian.Uint32(part[4:]) != uint32(n) ||
					binary.LittleEndian.Uint32(part[8:]) != uint32(offset) ||
					!bytes.Equal(part[12:], data[offset:end]) {
					t.Fatalf("type %d, size %d: bad part at %d (%d bytes)", reply.typ, n, offset, len(part))
				}
				typ, got, err := a.Push(part)
				if end < n {
					if typ != 0 || got != nil {
						t.Fatalf("published partial reply at %d/%d", end, n)
					}
				} else if typ != reply.typ || !bytes.Equal(got, data) {
					t.Fatalf("type %d, size %d: assembled type %d, size %d", reply.typ, n, typ, len(got))
				}
				offset = end
				return err
			})
			if err != nil || offset != n {
				t.Fatalf("type %d: sent %d/%d bytes: %v", reply.typ, offset, n, err)
			}
		}
	}
}

func TestAppWindowPartsWriterErrors(t *testing.T) {
	for _, bad := range []struct {
		typ  uint32
		size int
	}{
		{CtrlAppWindowRequest, 1}, {CtrlAppWindowPart, 1}, {0xffffffff, 1},
		{CtrlAppWindowList, 0}, {CtrlAppWindowFrame, 0},
		{CtrlAppWindowList, MaxAppWindowList + 1}, {CtrlAppWindowFrame, MaxAppWindowFrame + 1},
	} {
		err := WriteAppWindowParts(bad.typ, make([]byte, bad.size), func([]byte) error {
			t.Fatalf("sent invalid reply type %d, size %d", bad.typ, bad.size)
			return nil
		})
		if err == nil {
			t.Fatalf("accepted type %d, size %d", bad.typ, bad.size)
		}
	}
	stop := errors.New("stop on second write")
	calls := 0
	err := WriteAppWindowParts(CtrlAppWindowFrame, make([]byte, 2*windowPartPayload+1), func([]byte) error {
		calls++
		if calls == 2 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || calls != 2 {
		t.Fatalf("send failure: %d calls, err=%v", calls, err)
	}
}

func windowPartFixture(typ, total, at uint32, size int) []byte {
	b := make([]byte, 12+size)
	binary.LittleEndian.PutUint32(b, typ)
	binary.LittleEndian.PutUint32(b[4:], total)
	binary.LittleEndian.PutUint32(b[8:], at)
	return b
}

func TestAppWindowPartsMalformed(t *testing.T) {
	const frame, p = CtrlAppWindowFrame, windowPartPayload
	for name, part := range map[string][]byte{
		"empty":           nil,
		"short header":    make([]byte, 11),
		"no payload":      windowPartFixture(frame, 1, 0, 0),
		"nested part":     windowPartFixture(CtrlAppWindowPart, 1, 0, 1),
		"request":         windowPartFixture(CtrlAppWindowRequest, 1, 0, 1),
		"unknown type":    windowPartFixture(0xffffffff, 1, 0, 1),
		"zero total":      windowPartFixture(frame, 0, 0, 1),
		"list too large":  windowPartFixture(CtrlAppWindowList, MaxAppWindowList+1, 0, p),
		"frame too large": windowPartFixture(frame, MaxAppWindowFrame+1, 0, p),
		"overflow":        windowPartFixture(frame, 0xffffffff, 0, p),
		"unaligned":       windowPartFixture(frame, p+1, 1, p),
		"past end":        windowPartFixture(frame, p, p, 1),
		"wrapped offset":  windowPartFixture(frame, 1, 0xffffffff, 2),
		"oversize part":   windowPartFixture(frame, p+1, 0, p+1),
		"short middle":    windowPartFixture(frame, 3*p, p, p-1),
		"short final":     windowPartFixture(frame, p+2, p, 1),
		"trailing bytes":  windowPartFixture(frame, p+1, p, 2),
	} {
		var a AppWindowAssembler
		typ, data, err := a.Push(part)
		if ValidAppWindowPart(part) || err == nil || typ != 0 || data != nil {
			t.Errorf("accepted malformed part: %s", name)
		}
	}
}

func TestAppWindowAssemblerRejectsDiscontinuity(t *testing.T) {
	const p, total = windowPartPayload, 2*windowPartPayload + 1
	first := windowPartFixture(CtrlAppWindowFrame, total, 0, p)
	middle := windowPartFixture(CtrlAppWindowFrame, total, p, p)
	last := windowPartFixture(CtrlAppWindowFrame, total, 2*p, 1)
	for name, seq := range map[string][][]byte{
		"out of order":      {middle},
		"missing middle":    {first, last},
		"duplicate first":   {first, first},
		"duplicate middle":  {first, middle, middle},
		"interleaved reply": {first, windowPartFixture(CtrlAppWindowList, 2, 0, 2)},
		"type changed":      {first, windowPartFixture(CtrlAppWindowList, total, p, p)},
		"total changed":     {first, windowPartFixture(CtrlAppWindowFrame, p+1, p, 1)},
	} {
		var a AppWindowAssembler
		for i, part := range seq {
			if !ValidAppWindowPart(part) {
				t.Fatalf("%s: part %d must be valid in isolation", name, i)
			}
			typ, data, err := a.Push(part)
			if (err != nil) != (i == len(seq)-1) || typ != 0 || data != nil {
				t.Errorf("%s at %d: type=%d, size=%d, err=%v", name, i, typ, len(data), err)
			}
		}
	}
}

func TestAppWindowAssemblerDropsInterruptedReply(t *testing.T) {
	const p, n = windowPartPayload, windowPartPayload + 1
	first := windowPartFixture(CtrlAppWindowFrame, n, 0, p)
	tail := windowPartFixture(CtrlAppWindowFrame, n, p, 1)
	for _, bad := range [][]byte{nil, first, windowPartFixture(CtrlAppWindowList, n, p, 1), windowPartFixture(CtrlAppWindowFrame, n+1, p, 2)} {
		var a AppWindowAssembler
		if _, _, err := a.Push(first); err != nil {
			t.Fatal(err)
		}
		for _, part := range [][]byte{bad, tail} {
			if typ, data, err := a.Push(part); err == nil || typ != 0 || data != nil || a.buf != nil {
				t.Fatal("interrupted reply retained or published")
			}
		}
		fresh := windowPartFixture(CtrlAppWindowList, 1, 0, 1)
		if typ, data, err := a.Push(fresh); err != nil || typ != CtrlAppWindowList || len(data) != 1 {
			t.Fatal("new reply did not start cleanly")
		}
	}
}

func TestAppWindowPartsLegacyWire(t *testing.T) {
	if CtrlAppWindowRequest != 60 || CtrlAppWindowList != 61 || CtrlAppWindowFrame != 62 || CtrlAppWindowPart != 65 ||
		WatchClientControl(CtrlAppWindowPart) || WatchHostControl(CtrlAppWindowPart) {
		t.Fatal("changed AppWindow control IDs or watch-only scope")
	}
	// A V1 catalog without capability flags and a V1 frame without native metadata.
	list := []byte(`{"windows":[{"id":7,"title":"old","width":640,"height":480}]}`)
	frame := []byte{7, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, 0x81, 10, 20}
	var lan bytes.Buffer
	var a AppWindowAssembler
	for _, reply := range []struct {
		typ  uint32
		body []byte
	}{{CtrlAppWindowList, list}, {CtrlAppWindowFrame, frame}} {
		if err := WriteMsg(&lan, reply.typ, Blob(reply.body)); err != nil {
			t.Fatal(err)
		}
		typ, err := ReadType(&lan)
		if err != nil || typ != reply.typ {
			t.Fatalf("legacy type=%d, err=%v", typ, err)
		}
		body, err := ReadBlob(&lan, len(reply.body))
		if err != nil || lan.Len() != 0 || !bytes.Equal(body, reply.body) {
			t.Fatalf("legacy blob: %v", err)
		}
		// ICE carries the same inner bytes, not a second LAN length prefix.
		err = WriteAppWindowParts(typ, body, func(part []byte) error {
			gotType, got, err := a.Push(part)
			if gotType != typ || !bytes.Equal(got, body) {
				t.Fatalf("ICE disagrees with LAN on type %d", typ)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if l, err := ParseAppWindowList(list); err != nil || len(l.Windows) != 1 || l.Windows[0].ID != 7 || l.Native || l.TextInput {
		t.Fatalf("legacy catalog: %+v, %v", l, err)
	}
	if f, err := ParseAppWindowFrame(frame); err != nil || f.ID != 7 || f.Stream != 3 || !f.InputBlocked || f.Status != WindowImage || f.Native != nil || !bytes.Equal(f.Marshal(), frame) {
		t.Fatalf("legacy frame: %+v, %v", f, err)
	}
}
