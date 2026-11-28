package account

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// LoadInstallation returns a stable enrollment marker for this OS user. It is
// not an access token: enrollment still requires account credentials.
func LoadInstallation(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("missing installation directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "account-installation.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := lockDirectoryFile(lock); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "account-installation.v1")
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 45))
		if err != nil {
			return "", err
		}
		id, newline := strings.CutSuffix(string(b), "\n")
		if !newline || !ValidSecret(id) {
			return "", errors.New("invalid installation marker; original file was preserved")
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	id := NewSecret()
	if err := writePrivateFile(path, []byte(id+"\n"), ".installation-*.tmp"); err != nil {
		return "", err
	}
	return id, nil
}
