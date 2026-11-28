//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package account

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockDirectoryFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
