//go:build windows

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Native account tests share exactly the same child entry, private status pipe
// and isolated profile. No test-only flags or synthetic receiver enter the app.
type myGoAccountChild struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	output mygoFixtureLog
	states chan *renderedDesktopWindow
	ended  chan sessionEndReason
	done   chan struct{}
	err    error // read only after <-done
}

func startMyGoAccountChild(t *testing.T, ctx context.Context, url string) *myGoAccountChild {
	t.Helper()
	profile := t.TempDir()
	exe := filepath.Join(profile, "MyGo.exe")
	build := exec.CommandContext(ctx, "go", "build", "-ldflags", "-X main.accountServerURL="+url+" -extldflags '-static -static-libgcc -static-libstdc++'", "-o", exe, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build account client: %v\n%s", err, out)
	}
	args := []string{"--" + desktopChildFlag, reportSessionStateFlag}
	if strings.HasPrefix(url, "http://") {
		args = append(args, "--account-dev-http")
	}
	c := &myGoAccountChild{
		cmd: exec.Command(exe, args...), states: make(chan *renderedDesktopWindow, 2),
		ended: make(chan sessionEndReason, 1), done: make(chan struct{}),
	}
	c.cmd.Dir = profile
	c.cmd.Env = append(os.Environ(), "APPDATA="+filepath.Join(profile, "Roaming"), "LOCALAPPDATA="+filepath.Join(profile, "Local"))
	stdin, err := c.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.stdin = stdin
	t.Cleanup(func() { _ = stdin.Close() })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	c.cmd.Stdout, c.cmd.Stderr = w, &c.output
	if err = c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close() // EOF now describes the child's lifetime, not the parent's.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		// Observe even an unexpected preview so the ID/guest tests can catch leaks.
		readChildDesktopWindow(ctx, r, c.cmd.Process, true, func(s desktopWindowState) {
			if s.window == nil {
				c.ended <- s.reason
			}
			c.states <- s.window
		})
	}()
	go func() { c.err = c.cmd.Wait(); close(c.done) }()
	t.Cleanup(func() {
		_ = stdin.Close()
		select {
		case <-c.done:
		default:
			_ = c.cmd.Process.Kill()
		}
		select {
		case <-c.done:
		case <-time.After(4 * time.Second):
			t.Error("account child still running")
		}
		_ = r.Close()
		select {
		case <-drained:
		case <-time.After(3 * time.Second):
			t.Error("account status reader still running")
		}
		if t.Failed() {
			t.Logf("account child stderr:\n%s", c.output.String())
		}
	})
	return c
}
