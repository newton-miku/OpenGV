package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"
)

const updateEventVariable = "OGV_UPDATE_READY_EVENT"

// A random, session-local event lets the old client distinguish "started"
// from "exited before showing a window". It conveys no path or launch options.
func updateEventName(token string) (*uint16, error) {
	if len(token) != 32 {
		return nil, os.ErrInvalid
	}
	if _, err := hex.DecodeString(token); err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString("Local\\OpenGV.Update.Ready." + token)
}

func notifyUpdateStarted() {
	token := os.Getenv(updateEventVariable)
	if token == "" {
		return
	}
	_ = os.Unsetenv(updateEventVariable)
	name, err := updateEventName(token)
	if err != nil {
		return
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err == nil {
		defer windows.CloseHandle(event)
		_ = windows.SetEvent(event)
	}
}

func launchUpdatedClient(cmd *exec.Cmd, releaseMain func()) error {
	var nonce [16]byte
	rand.Read(nonce[:])
	token := hex.EncodeToString(nonce[:])
	name, err := updateEventName(token)
	if err != nil {
		return err
	}
	event, err := windows.CreateEvent(nil, 1, 0, name)
	if event != 0 {
		defer windows.CloseHandle(event)
	}
	if err != nil {
		return err
	}
	cmd.Env = append(cmd.Environ(), updateEventVariable+"="+token)
	releaseMain()
	if err := cmd.Start(); err != nil {
		return err
	}
	// Do not kill a slow child or swap its image out from underneath it.
	// Only a confirmed early exit may trigger a rollback.
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		result, err := windows.WaitForSingleObject(event, 100)
		if err != nil || result == windows.WAIT_OBJECT_0 {
			return nil
		}
		select {
		case <-exited:
			if result, err := windows.WaitForSingleObject(event, 0); err == nil && result == uint32(windows.WAIT_TIMEOUT) {
				return errors.New("updated client exited before showing its main window")
			}
			return nil
		default:
		}
	}
	return nil
}
