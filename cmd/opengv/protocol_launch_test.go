package main

import (
	"reflect"
	"testing"
)

func TestDesktopProtocolStartupArguments(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"-demo"}, {"-web-invite-config", "profile.json"}} {
		got, err := desktopStartupArgs(args)
		if err != nil || !reflect.DeepEqual(got, args) {
			t.Fatal("ordinary command-line options changed")
		}
	}
	got, err := desktopStartupArgs([]string{"--open-url", "opengv://open"})
	if err != nil || len(got) != 0 {
		t.Fatal("the registered command must dispatch only a normal main-window launch")
	}
	for _, args := range [][]string{
		{"--open-url"}, {"opengv://open"}, {"--open-url", ""},
		{"--open-url", "OPENGV://OPEN"}, {"--open-url", "opengv://open/"},
		{"--open-url", "opengv://open:443"}, {"--open-url", "opengv://open@host"},
		{"--open-url", "opengv://%6fpen"}, {"--open-url", " opengv://open"},
		{"--open-url", "opengv://open?device=12345678"}, {"--open-url", "opengv://open#invite"},
		{"--open-url", `C:\Windows\example.exe`}, {"--open-url", "https://example.invalid"},
		{"--open-url", "-connect-session=localhost:1"},
		{"--open-url", "opengv://open", "-demo"}, {"-demo", "--open-url", "opengv://open"},
	} {
		got, err := desktopStartupArgs(args)
		if len(got) != 0 || err == nil || err.Error() != "网页入口只允许打开 OpenGV 主窗口" {
			t.Fatal("invalid protocol invocation was accepted, forwarded, or disclosed in an error")
		}
	}
}

func TestDesktopProtocolRegistrationGate(t *testing.T) {
	clean := func(string) string { return "" }
	if !shouldRegisterDesktopProtocol(nil, true, false, clean) {
		t.Fatal("normal interactive release launch should register")
	}
	for _, tc := range []struct {
		name    string
		args    []string
		release bool
		preview bool
		env     string
	}{
		{name: "development"},
		{name: "moderation preview", release: true, preview: true},
		{name: "protocol invocation", release: true, args: []string{"--open-url", "opengv://open"}},
		{name: "demo", release: true, args: []string{"-demo"}},
		{name: "session child", release: true, args: []string{"-" + desktopChildFlag}},
		{name: "tray fixture", release: true, env: "OGV_SMOKE_TRAY"},
		{name: "test client", release: true, env: "OGV_MYGO_TEST_CLIENT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(name string) string {
				if name == tc.env {
					return "fixture"
				}
				return ""
			}
			if shouldRegisterDesktopProtocol(tc.args, tc.release, tc.preview, getenv) {
				t.Error("non-interactive/development startup must not write the user profile")
			}
		})
	}
}
