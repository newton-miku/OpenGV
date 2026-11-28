package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestMyGoAssistanceLoopback drives the production receiver window and a
// loopback peers that stop before selecting a display. No desktop is shared.
func TestMyGoAssistanceLoopback(t *testing.T) {
	exe := os.Getenv("OGV_MYGO_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_MYGO_TEST_CLIENT to the built OpenGV.exe")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := filepath.Abs(filepath.Join("..", "..", "tools", "smoke_mygo_assistance.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	profile := t.TempDir()
	client := exec.CommandContext(ctx, exe, "--assist-dev-loopback")
	client.Dir = profile
	client.Env = append(client.Environ(), "APPDATA="+profile, "LOCALAPPDATA="+profile)
	var log mygoFixtureLog
	client.Stdout, client.Stderr = &log, &log
	client.WaitDelay = 2 * time.Second
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- client.Wait() }()
	joined := false
	defer func() {
		if !joined {
			cancel()
			<-done
		}
	}()

	probe := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive",
		"-File", ps, "-ClientPID", strconv.Itoa(client.Process.Pid), "-ClientExe", exe, "-ProfileDir", profile)
	probe.WaitDelay = 2 * time.Second
	out, err := probe.CombinedOutput()
	t.Logf("Windows receiver probe:\n%s", out)
	if err != nil {
		t.Fatalf("receiver window verification: %v\n%s", err, log.String())
	}
	select {
	case err := <-done:
		joined = true
		if err != nil {
			t.Fatalf("MyGo receiver exit: %v\n%s", err, log.String())
		}
	case <-ctx.Done():
		t.Fatal("MyGo receiver did not exit after closing its window")
	}
}
