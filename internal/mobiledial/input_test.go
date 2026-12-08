package mobiledial

import (
	"strings"
	"testing"
)

func TestRequestedDevicePassword(t *testing.T) {
	for _, tc := range []struct {
		label, password string
		valid           bool
	}{
		{"empty", "", false},
		{"spaces-not-trimmed", " pass word ", true},
		{"byte-limit", strings.Repeat("é", 64), true},
		{"over-byte-limit", strings.Repeat("é", 64) + "x", false},
		{"invalid-utf8", "\xff", false},
		{"C0", "a\nt", false},
		{"C1", "a\u0085t", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			_, ok := requestedAccess("password", tc.password)
			if ValidDevicePassword(tc.password) != tc.valid || ok != tc.valid {
				t.Fatal("device password contract did not match request validation")
			}
		})
	}
	for _, method := range []string{"directory", "consent", "unknown"} {
		if _, ok := requestedAccess(method, "not-empty"); ok {
			t.Fatalf("%s silently inferred password approval", method)
		}
	}
}
