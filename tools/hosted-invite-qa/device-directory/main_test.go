package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalOrigin(t *testing.T) {
	for _, s := range []string{"http://127.0.0.1:1", "http://127.0.0.1:65535"} {
		if !localOrigin(s) {
			t.Fatal("literal loopback origin rejected")
		}
	}
	for _, s := range []string{"", "http://localhost:9400", "http://[::1]:9400", "http://127.0.0.2:9400",
		"https://127.0.0.1:9400", "http://127.0.0.1", "http://127.0.0.1:0", "http://127.0.0.1:09400",
		"http://127.0.0.1:65536", "http://127.0.0.1:9400/", "http://name@127.0.0.1:9400", "http://127.0.0.1:9400?q=1"} {
		if localOrigin(s) {
			t.Fatal("accepted a noncanonical fixture origin")
		}
	}
}

func TestPrivateCommandBoundary(t *testing.T) {
	const site = "http://127.0.0.1:9400"
	if f, err := fragmentFrom([]byte("null"), site); err != nil || f != "" {
		t.Fatal("explicit null did not select decline")
	}
	// Only parser shapes. These zero-filled placeholders are never published or delivered.
	compact := "#2." + strings.Repeat("A", 43)
	legacy := "#r=" + strings.Repeat("A", 22) + "&t=" + strings.Repeat("A", 43) + "&k=" + strings.Repeat("A", 43)
	for _, want := range []string{compact, legacy} {
		line, _ := json.Marshal(site + "/assist/" + want)
		if got, err := fragmentFrom(line, site); err != nil || got != want {
			t.Fatal("private worker link did not pass through intact")
		}
	}
	for _, bad := range []string{"", "null", compact, "http://127.0.0.1:9401/assist/" + compact,
		site + "/assist/?x=1" + compact, site + "/assist/", site + "/other/" + compact, site + "/assist/" + compact + "extra"} {
		line, _ := json.Marshal(bad)
		if _, err := fragmentFrom(line, site); err != errFixture {
			t.Fatal("invalid private worker link was accepted")
		}
	}
	for _, bad := range []string{"", "true", "42", "{}", "[]", "null null"} {
		if _, err := fragmentFrom([]byte(bad), site); err != errFixture {
			t.Fatal("invalid private command was accepted")
		}
	}
}
