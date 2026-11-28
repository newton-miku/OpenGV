package invitesignal

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// Encodes only short synthetic text fragments with a fixed fixture masking key.
func maskedFixture(op byte, final bool, text string) []byte {
	if len(text) > 125 {
		panic("fixture too long")
	}
	if final {
		op |= 0x80
	}
	key := [4]byte{1, 3, 5, 7}
	b := []byte{op, 0x80 | byte(len(text))}
	b = append(b, key[:]...)
	for i, c := range []byte(text) {
		b = append(b, c^key[i%4])
	}
	return b
}
func consumeFixture(b []byte, n int) error {
	g := &frameGate{r: bytes.NewReader(b), limit: n}
	_, e := io.Copy(io.Discard, g)
	return e
}
func TestBoundedFrameEnvelopeAndSlidingWindow(t *testing.T) {
	legal := append(maskedFixture(1, false, "ab"), maskedFixture(9, true, "heartbeat")...)
	legal = append(legal, maskedFixture(0, true, "cd")...)
	if consumeFixture(legal, 4) != nil || !errors.Is(consumeFixture(legal, 3), errInvalid) {
		t.Fatal("fragmented size must be cumulative")
	}
	for _, b := range [][]byte{maskedFixture(0, true, "x"), append(maskedFixture(1, false, "x"), maskedFixture(1, true, "y")...), maskedFixture(2, true, "data"), maskedFixture(9, false, ""), maskedFixture(8, true, "x"), {0xc1, 0x80}, {0x81, 0}, {0x89, 0xfe, 0, 126}, {0x81, 0xff, 0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}} {
		if !errors.Is(consumeFixture(b, 4096), errInvalid) {
			t.Error("invalid frame envelope accepted")
		}
	}
	control := bytes.Repeat(maskedFixture(10, true, ""), 9)
	if !errors.Is(consumeFixture(control, 16), errBusy) {
		t.Fatal("control burst not bounded")
	}
	fragments := append(maskedFixture(1, false, ""), bytes.Repeat(maskedFixture(0, false, ""), 256)...)
	if !errors.Is(consumeFixture(fragments, 16), errInvalid) {
		t.Fatal("excess fragment count")
	}
	var win burstWindow
	start := time.Now()
	for i := range 8 {
		if !win.allow(start.Add(time.Duration(i) * 100 * time.Millisecond)) {
			t.Fatal("short burst rejected")
		}
	}
	if win.allow(start.Add(4999*time.Millisecond)) || !win.allow(start.Add(5*time.Second)) || win.allow(start.Add(5050*time.Millisecond)) {
		t.Fatal("incorrect sliding window")
	}
}
func TestRawIngressBudget(t *testing.T) {
	r := &budgetReader{r: strings.NewReader("0123456789"), left: 5}
	b, e := io.ReadAll(r)
	if !errors.Is(e, errBusy) || string(b) != "01234" {
		t.Fatal("budget leaked bytes")
	}
}
