package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// loadDeviceID returns the persistent nine-digit identity shown in the
// assistance panel. It survives executable updates because it lives in the
// per-user OpenGV config folder, so an offline or LAN-only machine still has
// a stable ID without ever logging into an account.
func loadDeviceID() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return loadDeviceIDFrom(dir)
}

func loadDeviceIDFrom(configDir string) (string, error) {
	path := filepath.Join(configDir, "OpenGV", "device-id")
	if data, err := os.ReadFile(path); err == nil {
		if id := parseStoredDeviceID(string(data)); id != "" {
			return id, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	id, err := newDeviceID()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
		return "", err
	}
	return id, nil
}

func parseStoredDeviceID(s string) string {
	s = strings.TrimSpace(s)
	if len(s) != 9 || s[0] == '0' {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	return s
}

func newDeviceID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	v := binary.BigEndian.Uint64(b[:])%900000000 + 100000000
	return strconv.FormatUint(v, 10), nil
}
