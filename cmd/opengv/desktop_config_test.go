package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"opengv/internal/account"
)

func TestDesktopICEEmptyDefaultsAndExplicitFlags(t *testing.T) {
	fs := flag.NewFlagSet("desktop-test", flag.ContinueOnError)
	f := registerDesktopICEFlags(fs)
	blank, err := f.read()
	if err != nil {
		t.Fatal(err)
	}
	o, err := blank.initialOptions()
	if err != nil || len(o.ICEServers) != 0 {
		t.Fatal("fresh binary contains ICE defaults")
	}
	password := account.NewSecret()
	path := filepath.Join(t.TempDir(), "turn-password")
	if err := os.WriteFile(path, []byte(password+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.Parse([]string{"-desktop-stun", "stun.example:3478", "-desktop-turn", "turn.example:3478", "-desktop-turn-user", "preview-user", "-desktop-turn-password-file", path}); err != nil {
		t.Fatal(err)
	}
	ice, err := f.read()
	if err != nil {
		t.Fatal(err)
	}
	if ice.STUN != "stun.example:3478" || ice.TURN != "turn.example:3478" || ice.TURNUser != "preview-user" || ice.TURNPassword != password {
		t.Fatal("explicit diagnostic flags were not preserved")
	}
	options, err := ice.options()
	if err != nil {
		t.Fatal(err)
	}
	if len(options.ICEServers) != 2 || options.ICEServers[1].Credential != password {
		t.Fatal("the TURN password was not loaded from its configured file")
	}
}

func TestDesktopDirectOnlyStartup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra []string
	}{
		{name: "direct-only"},
		{name: "relay conflict", extra: []string{"-desktop-relay-only"}},
		{name: "loopback conflict", extra: []string{"-desktop-dev-loopback"}},
		{name: "manual STUN conflict", extra: []string{"-desktop-stun", "local.example:3478"}},
		{name: "manual TURN conflict", extra: []string{"-desktop-turn", "local.example:3478"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("desktop-direct-test", flag.ContinueOnError)
			f := registerDesktopICEFlags(fs)
			if err := fs.Parse(append([]string{"-desktop-direct-only"}, tc.extra...)); err != nil {
				t.Fatal(err)
			}
			ice, err := f.read()
			if len(tc.extra) != 0 {
				if err == nil {
					t.Fatal("conflicting startup options were accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(ice, f.value) || reflect.DeepEqual(ice, desktopICE{}) {
				t.Fatal("the explicit direct-only policy was lost")
			}
		})
	}
}

func TestDesktopICEDynamicRelayStartup(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ice       desktopICE
		wantError bool
	}{
		{name: "dynamic", ice: desktopICE{RelayOnly: true}},
		{name: "dynamic with STUN fallback", ice: desktopICE{STUN: "stun.example:3478", RelayOnly: true}},
		{name: "incomplete static credential", ice: desktopICE{TURNUser: "orphaned-user", RelayOnly: true}, wantError: true},
		{name: "incomplete static endpoint", ice: desktopICE{TURN: "turn.example:3478", RelayOnly: true}, wantError: true},
		{name: "invalid STUN", ice: desktopICE{STUN: "missing-port", RelayOnly: true}, wantError: true},
		{name: "loopback without relay", ice: desktopICE{LoopbackOnly: true, RelayOnly: true}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := desktopICEFlags{value: tc.ice}
			got, err := flags.read()
			if tc.wantError {
				if err == nil {
					t.Fatal("invalid static configuration passed startup validation")
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.ice) {
				t.Fatalf("dynamic relay startup changed configuration: %v", err)
			}
			if _, err := got.initialOptions(); err != nil {
				t.Fatalf("parent bootstrap rejected unresolved dynamic configuration: %v", err)
			}
			if _, err := got.options(); err == nil {
				t.Fatal("session validation accepted relay-only before TURN was resolved")
			}
		})
	}
}
