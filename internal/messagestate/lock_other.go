//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package messagestate

import (
	"errors"
	"os"
)

func lockReceipts(*os.File) error {
	return errors.New("no native read-state file lock on this platform")
}
