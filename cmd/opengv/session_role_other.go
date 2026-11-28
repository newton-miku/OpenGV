//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package main

import (
	"errors"
	"os"
)

func lockSessionRole(*os.File, bool) error {
	return errors.New("session role locking is unsupported on this platform")
}
