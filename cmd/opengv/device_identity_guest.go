package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"opengv/internal/account"
	"opengv/internal/accountsession"
)

// Windows already has a protected per-origin seed. On platforms without it,
// keep one in-process key for both lookup and receive; do not cache transient
// storage errors for the lifetime of the application.
func reuseGuestDeviceKey(load func() (*account.ViewKey, error)) func() (*account.ViewKey, error) {
	var mu sync.Mutex
	var current *account.ViewKey
	return func() (*account.ViewKey, error) {
		mu.Lock()
		defer mu.Unlock()
		if current == nil {
			k, err := load()
			if err != nil {
				return nil, err
			}
			current = k
		}
		return current, nil
	}
}

func loadGuestDeviceKey() (*account.ViewKey, error) {
	if runtime.GOOS != "windows" {
		return account.NewViewKey()
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return loadGuestDeviceKeyIn(filepath.Join(dir, "OpenGV", "guest-identity"), accountServerURL)
}

func loadGuestDeviceKeyIn(dir, origin string) (*account.ViewKey, error) {
	seed, err := accountsession.LoadGuestSeed(dir, origin)
	if err != nil {
		return nil, fmt.Errorf("读取或保存访客设备标识：%w", err)
	}
	defer clear(seed[:])
	return account.NewGuestViewKey(seed)
}
