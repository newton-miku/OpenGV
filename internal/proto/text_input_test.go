package proto

import (
	"bytes"
	"testing"
)

func TestValidTextInputAcceptsUTF8WithinLimit(t *testing.T) {
	for _, s := range []string{"abc", "中文", "a\u0301", "\U0001F600", "emoji \U0001F600 与中文"} {
		if !ValidTextInput([]byte(s)) {
			t.Fatalf("ValidTextInput(%q) = false", s)
		}
	}
}

func TestValidTextInputRejectsEmptyInvalidAndOversized(t *testing.T) {
	if ValidTextInput(nil) || ValidTextInput([]byte{}) {
		t.Fatal("empty text accepted")
	}
	for _, b := range [][]byte{{0xff}, {0x80, 0x80}, {'a', 0xed, 0xa0, 0x80}} {
		if ValidTextInput(b) {
			t.Fatalf("invalid UTF-8 %x accepted", b)
		}
	}
	// A truncated multi-byte rune stays invalid even though the byte count is small.
	if ValidTextInput([]byte{0xe4, 0xb8}) {
		t.Fatal("truncated rune accepted")
	}
	full := bytes.Repeat([]byte{'a'}, MaxTextInputBytes)
	if !ValidTextInput(full) {
		t.Fatal("payload at the limit rejected")
	}
	if ValidTextInput(append(full, 'a')) {
		t.Fatal("payload over the limit accepted")
	}
}
