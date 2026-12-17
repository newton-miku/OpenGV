package deviceprofilecollector

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// This file is deliberately unrelated to account enrollment keys, LAN IDs,
// guest lease tokens, hardware UUIDs or serial numbers. It is created only
// on a manual share. If it is corrupt or cannot be persisted, omit the UUID.
const uuidFile = "device-profile-uuid"

func profileUUID(ctx context.Context, dir string) string {
	if ctx.Err() != nil || dir == "" {
		return ""
	}
	path := filepath.Join(dir, uuidFile)
	if id, err := readUUID(path); !errors.Is(err, os.ErrNotExist) {
		return id
	}
	if ctx.Err() != nil || os.MkdirAll(dir, 0700) != nil {
		return ""
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	f, err := os.CreateTemp(dir, ".device-profile-uuid-*") // 0600; no credentials here
	if err != nil {
		return ""
	}
	defer os.Remove(f.Name())
	_, err = io.WriteString(f, id+"\n")
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || ctx.Err() != nil {
		return ""
	}
	// Atomic, no replace: concurrent processes report the same winner and
	// no reader observes a partially written ID. Other errors yield no ID.
	if err := publishUUID(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return ""
	}
	stored, _ := readUUID(path)
	return stored
}

func readUUID(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > 64 {
		return "", nil
	}
	f, err := openUUID(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || len(data) > 64 {
		return "", err
	}
	return validUUID(string(data)), nil
}

func validUUID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return ""
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(b) != 16 || b[6]>>4 != 4 || b[8]&0xc0 != 0x80 {
		return ""
	}
	return s
}
