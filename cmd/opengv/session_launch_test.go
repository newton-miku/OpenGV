package main

import (
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeSessionAddress(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{" 127.0.0.1 ", "127.0.0.1:47000"},
		{"workstation.local:48000", "workstation.local:48000"},
		{"::1", "[::1]:47000"},
		{"[fe80::1%12]", "[fe80::1%12]:47000"},
		{"[::1]:48200", "[::1]:48200"},
		{"", ""}, {"http://localhost", ""}, {"--host", ""},
		{"bad host", ""}, {"localhost:0", ""}, {"localhost:65536", ""},
		{"localhost:abc", ""}, {"[::1]:", ""}, {":47000", ""},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := normalizeSessionAddress(tt.raw)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Fatalf("normalizeSessionAddress(%q) = %q, %v, want %q", tt.raw, got, err, tt.want)
			}
		})
	}
}

func TestWatchCommandIsViewOnly(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "OpenGV.exe")
	cmd, err := newWatchCommand(exe, "127.0.0.1", "test password")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "--connect-session", "127.0.0.1:47000", "--view-only"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("watch command = %q, want %q", cmd.Args, want)
	}
	if b, err := io.ReadAll(cmd.Stdin); err != nil || string(b) != "test password" {
		t.Fatal("watch session password must be sent through stdin")
	}
}

func TestSessionCommandUsesStdin(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "ogv-client.exe")
	password := " 测试口令& "
	cmd, err := newSessionCommand(exe, "127.0.0.1", password)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "--host", "127.0.0.1:47000", "--password-stdin"}
	if !reflect.DeepEqual(cmd.Args, want) || cmd.Dir != filepath.Dir(exe) {
		t.Fatalf("unexpected command: argv=%q dir=%q", cmd.Args, cmd.Dir)
	}
	got, err := io.ReadAll(cmd.Stdin)
	if err != nil || string(got) != password {
		t.Fatal("password bytes were not preserved on stdin")
	}
	if _, err := newSessionCommand(exe, "127.0.0.1", strings.Repeat("测", 22)); err == nil {
		t.Fatal("accepted password longer than 63 bytes")
	}
	if err := launchSession(exe, "127.0.0.1", ""); err == nil {
		t.Fatal("missing executable was reported as launched")
	}
}
