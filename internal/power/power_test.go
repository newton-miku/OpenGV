package power

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// captureRun replaces the OS command for the duration of one test.
func captureRun(t *testing.T) *[]string {
	t.Helper()
	var got []string
	original := runShutdown
	runShutdown = func(args ...string) error {
		got = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() { runShutdown = original })
	return &got
}

func TestParseAcceptsOnlySessionActions(t *testing.T) {
	for _, want := range []Action{Restart, Shutdown} {
		if got, ok := Parse(uint32(want)); !ok || got != want {
			t.Fatalf("Parse(%d) = %v, %v", want, got, ok)
		}
	}
	for _, bad := range []uint32{0, 3, 99, 0xFFFFFFFF} {
		if got, ok := Parse(bad); ok || got != 0 {
			t.Fatalf("Parse(%d) = %v, %v, want rejection", bad, got, ok)
		}
	}
}

func TestRequestBuildsRestartAndShutdownCommands(t *testing.T) {
	got := captureRun(t)
	if err := Request(Restart); err != nil {
		t.Fatalf("Request(Restart): %v", err)
	}
	want := []string{"/r", "/t", "5", "/d", "p:0:0", "/c", "OpenGV remote restart requested"}
	if strings.Join(*got, " ") != strings.Join(want, " ") {
		t.Fatalf("restart args = %q, want %q", *got, want)
	}
	if err := Request(Shutdown); err != nil {
		t.Fatalf("Request(Shutdown): %v", err)
	}
	want[0], want[len(want)-1] = "/s", "OpenGV remote shutdown requested"
	if strings.Join(*got, " ") != strings.Join(want, " ") {
		t.Fatalf("shutdown args = %q, want %q", *got, want)
	}
}

// An unparsed action must never reach the command line: the controller can send
// any uint32 on the wire.
func TestRequestRejectsUnknownActionWithoutRunning(t *testing.T) {
	got := captureRun(t)
	for _, bad := range []Action{0, 3, 4242} {
		if err := Request(bad); err == nil {
			t.Fatalf("Request(%d) succeeded, want rejection", bad)
		}
	}
	if len(*got) != 0 {
		t.Fatalf("unknown actions ran %q", *got)
	}
}

// The delay is the only window a local user has to abort, so it must stay in
// the command instead of being shortened away.
func TestShutdownArgsKeepDelayAndReasonCode(t *testing.T) {
	args := ShutdownArgs(Shutdown, 7*time.Second)
	if args[0] != "/s" || args[1] != "/t" || args[2] != "7" {
		t.Fatalf("args = %q", args)
	}
	if !strings.Contains(strings.Join(args, " "), "/d p:0:0") {
		t.Fatalf("args missing planned reason code: %q", args)
	}
}

func TestRequestReportsCommandFailure(t *testing.T) {
	captureRun(t)
	runShutdown = func(args ...string) error {
		return errors.New("拒绝访问")
	}
	if err := Request(Restart); err == nil || !strings.Contains(err.Error(), "拒绝访问") {
		t.Fatalf("err = %v, want command failure", err)
	}
}
