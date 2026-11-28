package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

var errSessionRoleBusy = errors.New("another OpenGV session holds the opposite role")

// Share this lease across the launcher and independent session processes. An
// outbound session holds a shared lease; local screen sharing is exclusive.
// Neither an idle listener nor a connection awaiting consent owns the lease.
func acquireSessionRole(incoming bool) (func(), error) {
	dir, err := os.UserConfigDir()
	if err == nil {
		var release func()
		release, err = acquireSessionRoleIn(filepath.Join(dir, "OpenGV"), incoming)
		if err == nil {
			return release, nil
		}
	}
	if errors.Is(err, errSessionRoleBusy) {
		if incoming {
			return nil, fmt.Errorf("已有远程会话，请先结束后再接受协助：%w", err)
		}
		return nil, fmt.Errorf("本机正在被控或被观看，请先结束当前协助：%w", err)
	}
	return nil, fmt.Errorf("检查本机远程会话状态：%w", err)
}

func acquireSessionRoleIn(dir string, incoming bool) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Never remove the file: open handles must all refer to the same lock.
	f, err := os.OpenFile(filepath.Join(dir, "mygo-session-role.v1.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockSessionRole(f, incoming); err != nil {
		_ = f.Close()
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { _ = f.Close() }) }, nil
}

func withOutboundRole(run func() error) error {
	release, err := acquireSessionRole(false)
	if err != nil {
		return err
	}
	defer release()
	return run()
}
