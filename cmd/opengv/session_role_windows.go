package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func lockSessionRole(f *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	// The lock is held by this file handle, not by a UI or OS thread.
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errSessionRoleBusy
	}
	return err
}
