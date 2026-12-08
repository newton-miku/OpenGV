package proto

import "unicode/utf8"

// ValidTextInput reports whether one CtrlTextInput payload may be injected.
// The length bound is checked on the encoded bytes, not on runes: the host
// message carries UTF-8, and truncating it mid-rune would be a different
// string. An empty payload is rejected as well: there is nothing to type.
func ValidTextInput(b []byte) bool {
	return len(b) > 0 && len(b) <= MaxTextInputBytes && utf8.Valid(b)
}
