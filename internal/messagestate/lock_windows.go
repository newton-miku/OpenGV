package messagestate

import (
	"golang.org/x/sys/windows"
	"os"
)

// A competing writer is a recoverable save error, never a UI stall. Closing
// the file releases the lock, including after an interrupted process.
func lockReceipts(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
}
