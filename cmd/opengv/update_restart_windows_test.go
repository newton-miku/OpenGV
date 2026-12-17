package main

import (
	"flag"
	"os"
	"os/exec"
	"testing"
)

func TestSoftwareUpdateHandoff(t *testing.T) {
	if args := flag.Args(); len(args) == 3 && args[0] == "update-handoff" {
		release, err := acquireMainInstanceIn(args[1])
		if err != nil {
			t.Fatal("could not take over main instance lock")
		}
		defer release()
		if args[2] == "ready" {
			notifyUpdateStarted()
			if os.Getenv(updateEventVariable) != "" {
				t.Fatal("notification escaped launch")
			}
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ready", "early-exit", "no-executable"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			release, err := acquireMainInstanceIn(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			path := exe
			if mode == "no-executable" {
				path = dir + "\\missing.exe"
			}
			cmd := exec.CommandContext(t.Context(), path, "-test.run=^TestSoftwareUpdateHandoff$", "--", "update-handoff", dir, mode)
			if err := launchUpdatedClient(cmd, release); (err == nil) != (mode == "ready") {
				t.Fatal(mode, err)
			}
		})
	}
}
