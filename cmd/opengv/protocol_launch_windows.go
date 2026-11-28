package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/sys/windows/registry"
)

const desktopProtocolKey = `Software\Classes\opengv`

func registerDesktopProtocol() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return installDesktopProtocol(exe, func(path, name, value string) error {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer key.Close()
		return key.SetStringValue(name, value) // REG_SZ, never an environment-expanded command
	})
}

// Only the current, local release executable can become the handler. Reject
// percent placeholders in its path: Windows expands these in shell commands.
func installDesktopProtocol(exe string, set func(path, name, value string) error) error {
	volume := filepath.VolumeName(exe)
	if !filepath.IsAbs(exe) || len(volume) != 2 || volume[1] != ':' ||
		!strings.EqualFold(filepath.Base(exe), "OpenGV.exe") ||
		strings.ContainsAny(exe, `"%`) || strings.ContainsFunc(exe, unicode.IsControl) {
		return errors.New("invalid OpenGV protocol executable")
	}
	// No shell interpreter. Quote both the image path and the sole URL argument.
	// Set the URL Protocol marker last so a new handler is not advertised half-built.
	command := `"` + exe + `" ` + desktopProtocolFlag + ` "%1"`
	for _, v := range []struct{ subkey, name, value string }{
		{`\shell\open\command`, "", command},
		{`\shell`, "", "open"},
		{"", "", "URL:OpenGV"},
		{"", "URL Protocol", ""},
	} {
		if err := set(desktopProtocolKey+v.subkey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}
