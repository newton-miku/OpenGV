package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opengv/internal/hostedinvite"
)

func TestWebInviteConfigExplicitEmptyIsNotDefault(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
		ok   bool
	}{
		{nil, "", true},
		{[]string{"-web-invite-config="}, "", false},
		{[]string{"-web-invite-config", "fixture.json"}, "fixture.json", true},
	} {
		fs := flag.NewFlagSet("fixture", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		p := registerWebInviteConfig(fs)
		if err := fs.Parse(tc.args); (err == nil) != tc.ok || *p != tc.want {
			t.Fatal("ambiguous config flag lookup")
		}
	}
}

func TestWebInviteConfigDeploymentPrecedence(t *testing.T) {
	dir := t.TempDir()
	exe := func() (string, error) { return filepath.Join(dir, "fixture.exe"), nil }
	sidecar := filepath.Join(dir, webInviteConfigName)
	missing := filepath.Join(dir, "missing.json")
	embedded := hostedinvite.Config{ViewerBase: "https://viewer.example.org/", HostSignal: "wss://signal.example.org/v1/host"}
	var empty hostedinvite.Config
	check := func(explicit string, builtIn, want hostedinvite.Config, wantErr error) {
		t.Helper()
		got, err := loadWebInviteConfigFrom(explicit, exe, builtIn)
		if got != want || !errors.Is(err, wantErr) {
			t.Fatalf("unexpected deployment selection (error %v, want %v)", err, wantErr)
		}
	}
	check(missing, embedded, empty, errWebInviteNoConfig)
	check("", empty, empty, errWebInviteNoConfig)
	check("", embedded, embedded, nil)
	check("", hostedinvite.Config{ViewerBase: embedded.ViewerBase}, empty, errWebInviteConfig)
	check("", hostedinvite.Config{HostSignal: embedded.HostSignal}, empty, errWebInviteConfig)
	check("", hostedinvite.Config{ViewerBase: embedded.ViewerBase, HostSignal: "wss://signal.example.org/wrong"}, empty, errWebInviteConfig)

	if err := os.WriteFile(sidecar, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check("", embedded, empty, errWebInviteConfig)
	check(sidecar, embedded, empty, errWebInviteConfig)

	const local = `{"viewerBase":"https://local.example.org/ui/","hostSignal":"wss://local.example.org/v1/host"}`
	if err := os.WriteFile(sidecar, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	fileConfig := hostedinvite.Config{ViewerBase: "https://local.example.org/ui/", HostSignal: "wss://local.example.org/v1/host"}
	check("", embedded, fileConfig, nil)
	check(sidecar, embedded, fileConfig, nil)
	check(missing, embedded, empty, errWebInviteNoConfig)
}

func TestWebInviteConfigLookupAndValidation(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fixture.exe")
	p, err := webInviteConfigPath("", func() (string, error) { return exe, nil })
	if err != nil || p != filepath.Join(dir, webInviteConfigName) {
		t.Fatal("default must be next to executable, never current directory")
	}
	const explicit = "relative-deployment.json"
	p, err = webInviteConfigPath(explicit, func() (string, error) { panic("explicit path cannot try executable directory") })
	if err != nil || p != explicit {
		t.Fatal("explicit path was ignored")
	}
	if _, err := loadWebInviteConfig(filepath.Join(dir, "unconfigured")); !errors.Is(err, errWebInviteNoConfig) {
		t.Fatal("missing config must be visible and must not fall back")
	}
	if _, err := loadWebInviteConfig(dir); !errors.Is(err, errWebInviteConfig) {
		t.Fatal("configuration must be a regular file")
	}
	path := filepath.Join(dir, "fixture.json")
	const good = `{"viewerBase":"http://127.0.0.1:2345/ui/","hostSignal":"ws://127.0.0.1:2345/v1/host"}`
	for _, tc := range []struct {
		json string
		ok   bool
	}{
		{good, true},
		{good + "  \n", true},
		{good + "{}", false},
		{strings.Replace(good, "viewerBase", "ViewerBase", 1), false},
		{strings.Replace(good, "127.0.0.1", "localhost", 1), false},
		{strings.Replace(good, "ws://", "wss://", 1), false},
		{strings.Replace(good, "/v1/host", "/v1/viewer", 1), false},
		{strings.Replace(good, "{", `{"extra":"fixture-sensitive",`, 1), false},
		{strings.Replace(good, "{", `{"viewerBase":"http://127.0.0.1",`, 1), false},
		{good + strings.Repeat(" ", webInviteConfigSize-len(good)), true},
		{good + strings.Repeat(" ", webInviteConfigSize-len(good)+1), false},
	} {
		if err := os.WriteFile(path, []byte(tc.json), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadWebInviteConfig(path)
		if (err == nil) != tc.ok || (tc.ok && cfg.Validate() != nil) || (!tc.ok && !errors.Is(err, errWebInviteConfig)) {
			t.Fatal("incorrect strict configuration result")
		}
	}
}
