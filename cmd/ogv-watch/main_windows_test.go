//go:build windows && mygo_retained

package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"opengv/internal/lanlink"
)

func TestWatchOptionsValidateBeforeStdin(t *testing.T) {
	const marker = "fixture-not-for-logs"
	r := strings.NewReader(marker)
	demo, err := watchOptions(nil, r)
	if err != nil || demo.Addr != "" || demo.WatchOnly || demo.Password != "" {
		t.Fatal("no arguments should select only the local demo")
	}
	invalid := [][]string{
		{"--view-only"}, {"--connect-session", "127.0.0.1"},
		{"--host", "127.0.0.1", "--view-only"},
		{"--connect-session", "127.0.0.1", "--report-session-state"},
		{"--connect-session", "127.0.0.1", "--view-only", "--tool", "files"},
		{"--connect-session", "127.0.0.1", "--view-only", "--password", marker},
		{"--connect-session", "--password=" + marker, "--view-only"},
	}
	for _, addr := range []string{
		"", "localhost", "pc.local:47000", "user@10.1.2.3", "10.1.2.3/24",
		"0.0.0.0", "::", "8.8.8.8", "172.32.0.1", "2001:db8::1", "224.0.0.1", "ff02::1",
		"127.0.0.1:0", "127.0.0.1:65536", "10.1.2.3:", "[::1]:-1", "[fe80::1%2]:47000",
		"[127.0.0.1]", "10.1.2.3]", "[fd00::1", "::1]", "[::ffff:127.0.0.1]:47000",
	} {
		invalid = append(invalid, []string{"--connect-session", addr, "--view-only"})
	}
	for i, args := range invalid {
		opts, err := watchOptions(args, r)
		if err == nil || strings.Contains(err.Error(), marker) || opts.Addr != "" || opts.WatchOnly || opts.Password != "" {
			t.Errorf("case %d: accepted invalid arguments or exposed input", i)
		}
	}
	if r.Len() != len(marker) {
		t.Fatal("demo or rejected arguments consumed stdin")
	}
}

func TestWatchOptionsLANAndBoundedInput(t *testing.T) {
	const prefix = "  模拟\r\n"
	input := prefix + strings.Repeat("x", lanlink.MaxPasswordLen-len(prefix))
	for raw, want := range map[string]string{
		"127.0.0.1": "127.0.0.1:47000", "10.0.0.1:1": "10.0.0.1:1",
		"172.31.0.1:65535": "172.31.0.1:65535", "192.168.1.2": "192.168.1.2:47000",
		"169.254.1.1": "169.254.1.1:47000", "::1": "[::1]:47000",
		"[fe80::1]": "[fe80::1]:47000", "[fd00::1]:5555": "[fd00::1]:5555",
	} {
		args := []string{"--connect-session", raw, "--view-only"}
		opts, err := watchOptions(args, iotest.OneByteReader(strings.NewReader(input)))
		if err != nil || opts.Addr != want || !opts.WatchOnly || opts.Password != input {
			t.Errorf("bad watch options for %q", raw)
		}
	}
	args := []string{"--connect-session", "::1", "--view-only"}
	if opts, err := watchOptions(args, strings.NewReader("")); err != nil || !opts.WatchOnly || opts.Password != "" {
		t.Fatal("empty pipe must still allow a consent-only host")
	}
	tooLong := strings.NewReader(input + "xy")
	for _, r := range []io.Reader{nil, tooLong, io.MultiReader(strings.NewReader(input), iotest.ErrReader(errors.New("fixture-only")))} {
		opts, err := watchOptions(args, r)
		if err == nil || opts.Password != "" || opts.WatchOnly || strings.Contains(err.Error(), "fixture-only") {
			t.Error("accepted or disclosed partial/oversized input")
		}
	}
	if tooLong.Len() != 1 {
		t.Fatal("read beyond the one-byte overflow check")
	}
}

func TestWatchOptionsAbandonedPipe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		defer r.Close()
		defer w.Close()
		go func() { _, _ = w.Write([]byte("incomplete")) }()
		start := time.Now()
		opts, err := watchOptions([]string{"--connect-session", "::1", "--view-only"}, r)
		if err == nil || opts.Password != "" || opts.WatchOnly || time.Since(start) != watchInputTimeout {
			t.Fatal("an unterminated pipe must time out without accepting the partial input")
		}
	})
}

// An inherited Windows pipe need not support SetReadDeadline. Check that
// closing its read end interrupts a real blocked ReadFile, not just io.Pipe.
func TestWatchInputWindowsPipe(t *testing.T) {
	for _, complete := range []bool{true, false} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		if _, err := io.WriteString(w, "fixture"); err != nil {
			t.Fatal(err)
		}
		if complete {
			w.Close()
			opts, err := watchOptions([]string{"--connect-session", "::1", "--view-only"}, r)
			if err != nil || opts.Password != "fixture" || !opts.WatchOnly {
				t.Fatal("normal launcher pipe rejected")
			}
			continue
		}
		guard := time.AfterFunc(3*time.Second, func() { _ = w.Close() })
		raw, err := readWatchInput(r, 50*time.Millisecond)
		if !guard.Stop() || err == nil || raw != "" {
			t.Fatal("Windows stdin did not abort the incomplete read")
		}
	}
}
