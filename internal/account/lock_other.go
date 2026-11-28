//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package account

import (
	"errors"
	"os"
)

func lockDirectoryFile(*os.File) error {
	return errors.New("account directory locking is unsupported on this platform")
}
