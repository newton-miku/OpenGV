package host

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

// A per-installation salt keeps game bindings local to one host. Neither
// paths nor globally comparable hashes of common game names go on the wire.
var layoutSalt = sync.OnceValue(func() []byte {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	dir = filepath.Join(dir, "OpenGV")
	if os.MkdirAll(dir, 0700) != nil {
		return nil
	}
	path := filepath.Join(dir, "layout.salt")
	if f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600); err == nil {
		var b [32]byte
		_, err = rand.Read(b[:])
		if err == nil {
			_, err = f.Write(b[:])
		}
		if f.Close() != nil || err != nil {
			return nil
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) != 32 {
		return nil
	}
	return b
})

func gameTag(salt []byte, image string) string {
	if len(salt) != 32 || image == "" {
		return ""
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(strings.ToLower(image)))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// Called only on entry into a sustained pointer lock, not per frame.
func windowGameTag(window uintptr) string {
	var pid uint32
	if tid, _ := windows.GetWindowThreadProcessId(windows.HWND(window), &pid); tid == 0 || pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var buf [2048]uint16
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return gameTag(layoutSalt(), windows.UTF16ToString(buf[:n]))
}
