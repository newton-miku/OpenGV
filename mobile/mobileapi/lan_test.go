package mobileapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// A phone that never logged in is a supported controller: it may still join a
// host on the local network, but it must not pretend to have a directory.
func TestLANClientHasNoAccountPath(t *testing.T) {
	c, err := NewLANClient()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Devices(); err == nil {
		t.Fatal("a LAN client reported a device directory")
	}
	if _, err := c.Connect("123456789", "password", "123456"); !errors.Is(err, errNoAccount) {
		t.Fatalf("account connect on a LAN client: %v", err)
	}
}

// Validation happens before anything leaves the phone, so a typo never opens a
// connection or leaves a half-built attempt behind.
func TestLANConnectRejectsBadAddressOrPassword(t *testing.T) {
	c, err := NewLANClient()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, tc := range []struct{ name, addr, password string }{
		{"empty address", "", "secret"},
		{"url instead of address", "https://example.test", "secret"},
		{"empty password", "192.168.1.8:47000", ""},
		{"control character", "192.168.1.8:47000", "sec\x00ret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if id, err := c.ConnectLAN(tc.addr, tc.password, "phone", false); err == nil || id != 0 {
				t.Fatalf("accepted %q/%q: id=%d err=%v", tc.addr, tc.password, id, err)
			}
		})
	}
	c.mu.Lock()
	left := c.attempt
	c.mu.Unlock()
	if left != nil {
		t.Fatalf("a rejected request left an attempt behind: %+v", left)
	}
}

// The label the host shows is a display name only; it never carries the password.
func TestLANIdentityIsBoundedAndPrintable(t *testing.T) {
	b := lanIdentity("  Pixel\t9  ", false)
	var peer struct {
		Binding  bool `json:"mediaBindingV1"`
		Smart    bool `json:"smartMouseV1"`
		Layout   bool `json:"gameLayoutV1"`
		TextOnly bool `json:"clipboardTextOnly"`
	}
	if err := json.Unmarshal(b, &peer); err != nil || !peer.Binding || !peer.Smart || !peer.Layout || strings.Contains(string(lanIdentity("viewer", true)), "gameLayoutV1") || strings.Contains(string(lanIdentity("viewer", true)), "smartMouseV1") {
		t.Fatal("LAN controller must advertise media binding to the desktop host")
	}
	if !peer.TextOnly || strings.Contains(string(lanIdentity("viewer", true)), "clipboardTextOnly") {
		t.Fatal("only the LAN controller should request text instead of images")
	}
	text := string(b)
	if !strings.Contains(text, "Pixel9") || strings.Contains(text, "\t") {
		t.Fatalf("identity keeps its printable name: %s", text)
	}
	if got := len(lanIdentity(strings.Repeat("名", 200), false)); got > 512 {
		t.Fatalf("identity grew past its bound: %d", got)
	}
	if !strings.Contains(string(lanIdentity("   ", false)), "控制端") {
		t.Fatal("an empty device name must fall back to a label")
	}
}

func TestPlatformIdentity(t *testing.T) {
	for target, label := range map[string]string{"android": "Android", "ios": "iOS", "darwin": "macOS", "ohos": "HarmonyOS", "linux": "OpenGV"} {
		var info lanPeerInfo
		if json.Unmarshal(platformIdentity("", true, target), &info) != nil || info.OS != label || info.DeviceName != label+" 控制端" || info.SmartMouseV1 || info.GameLayoutV1 {
			t.Fatal(target, info)
		}
	}
}

func TestLANNameLimitPreservesCharacters(t *testing.T) {
	var info lanPeerInfo
	prefix := strings.Repeat("a", maxLANNameBytes-1)
	if json.Unmarshal(platformIdentity(prefix+"手机", true, "ios"), &info) != nil || info.DeviceName != prefix {
		t.Fatal("split UTF-8 device name")
	}
}
