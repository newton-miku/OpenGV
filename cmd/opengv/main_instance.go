package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

func acquireMainInstance() (func(), error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return acquireMainInstanceIn(filepath.Join(dir, "OpenGV"))
}

// The OS releases the lock on exit, including a crash. Keep the path in place
// so every version and every executable name uses the same lock handle target.
func acquireMainInstanceIn(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "opengv-main.v1.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockSessionRole(f, true); err != nil {
		_ = f.Close()
		return nil, err
	}
	return sync.OnceFunc(func() { _ = f.Close() }), nil
}

func mainInstanceBusy(err error) bool { return errors.Is(err, errSessionRoleBusy) }
