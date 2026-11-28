package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestDesktopProtocolWritesOnlyFixedRegistration(t *testing.T) {
	exe := `C:\Program Files\OpenGV\OpenGV.exe`
	base := `Software\Classes\opengv`
	type value struct{ path, name, data string }
	var writes []value
	// Record intended writes, never open the current user’s registry in tests.
	err := installDesktopProtocol(exe, func(path, name, data string) error {
		writes = append(writes, value{path, name, data})
		return nil
	})
	want := []value{
		{base + `\shell\open\command`, "", `"C:\Program Files\OpenGV\OpenGV.exe" --open-url "%1"`},
		{base + `\shell`, "", "open"},
		{base, "", "URL:OpenGV"},
		{base, "URL Protocol", ""},
	}
	if err != nil || !reflect.DeepEqual(writes, want) {
		t.Fatal("registration did not match the fixed, fully quoted command and protocol keys")
	}
	failure := errors.New("write failed")
	calls := 0
	err = installDesktopProtocol(exe, func(string, string, string) error { calls++; return failure })
	if !errors.Is(err, failure) || calls != 1 {
		t.Fatal("failed registration must not continue installing the protocol marker")
	}
}

func TestDesktopProtocolRejectsUnusableImagePaths(t *testing.T) {
	for _, exe := range []string{
		"", `OpenGV.exe`, `C:OpenGV.exe`, `\OpenGV.exe`, `C:\bin\worker.exe`,
		`\\server\share\OpenGV.exe`, `C:\dir"quote\OpenGV.exe`, `C:\%1\OpenGV.exe`,
		"C:\\dir\nname\\OpenGV.exe",
	} {
		if err := installDesktopProtocol(exe, func(string, string, string) error {
			t.Fatal("unusable executable path reached registry write")
			return nil
		}); err == nil {
			t.Fatal("unusable executable path was accepted")
		}
	}
}
