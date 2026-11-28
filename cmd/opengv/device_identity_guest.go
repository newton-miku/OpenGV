package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"opengv/internal/account"
	"opengv/internal/accountsession"
)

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
