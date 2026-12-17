package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"opengv/internal/desktopui"
)

// Opt in only on an interactive Windows desktop. The child replaces a
// disposable copy of this test binary, never a user's real installation.
// Only the updater accesses GitHub. The new UI runs in its own profile with
// a dead HTTPS proxy and the tray smoke test exits it after startup.
func TestSoftwareUpdatePublishedFlow(t *testing.T) {
	if os.Getenv("OGV_TEST_UPDATE_RESTART") != "1" {
		t.Skip("requires a signed public release and an interactive desktop")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if args := flag.Args(); len(args) == 2 && args[0] == "update-test-image" {
		dir := args[1]
		if !filepath.IsAbs(dir) || self != filepath.Join(dir, "update-fixture.exe") || os.Getenv("APPDATA") != dir ||
			os.Getenv("LOCALAPPDATA") != dir || os.Getenv("OGV_SMOKE_TRAY") != filepath.Join(dir, "tray.json") {
			t.Fatal("invalid fixture isolation")
		}
		mainUnlock, err := acquireMainInstance()
		if err != nil {
			t.Fatal(err)
		}
		defer mainUnlock()
		version, updateSource = "v0.4.6-beta1", "github"
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
		defer cancel()
		ui := &desktopui.App{}
		postbox := make(chan func(), 128)
		quit := false
		c := attachUpdates(ctx, func(f func()) { postbox <- f }, ui, newSessionRegistry(), func() { quit = true })
		if c == nil || !ui.Updates.Automatic {
			t.Fatal("not attached")
		}
		c.schedule(time.Millisecond)
		for ui.Updates.OnRestart == nil {
			select {
			case <-ctx.Done():
				t.Fatal("update timed out")
			case fn := <-postbox:
				fn()
				if !ui.Updates.Busy && ui.Updates.OnRestart == nil {
					t.Fatal(ui.Updates.Status)
				}
			}
		}
		t.Logf("verified %s", ui.Updates.Latest)
		ui.Updates.OnRestart()
		if !quit {
			t.Fatal(ui.Updates.Status)
		}
		cancel()
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
		t.Setenv("NO_PROXY", "")
		c.finish(true, mainUnlock)
		return
	}
	dir := t.TempDir()
	image := filepath.Join(dir, "update-fixture.exe")
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(image, b, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, image, "-test.v", "-test.run=^TestSoftwareUpdatePublishedFlow$", "--", "update-test-image", dir)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "APPDATA="+dir, "LOCALAPPDATA="+dir, "USERPROFILE="+dir, "HOME="+dir,
		"OGV_SMOKE_TRAY="+filepath.Join(dir, "tray.json"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Logf("%s", out)
	if old, err := os.ReadFile(image + ".opengv-previous"); err != nil || !bytes.Equal(b, old) {
		t.Fatal("missing original executable")
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "tray.json")); err == nil {
			unlock, err := acquireMainInstanceIn(filepath.Join(dir, "OpenGV"))
			if err == nil {
				unlock()
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("missing tray shutdown or lock release")
		}
		time.Sleep(100 * time.Millisecond)
	}
	log, err := os.ReadFile(filepath.Join(dir, "OpenGV", "startup.log"))
	if err != nil || !bytes.Contains(log, []byte("ms ready")) || bytes.Contains(log, []byte("existing-instance")) {
		t.Fatal("new UI did not start cleanly")
	}
}
