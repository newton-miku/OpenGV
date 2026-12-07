package main

import (
	"reflect"
	"testing"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

func TestSessionToolName(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{" terminal ", "terminal", true},
		{"portmap", "portmap", true},
		{"files", "files", true},
		{"terminal; rm", "", false},
	} {
		got, err := sessionToolName(tc.raw)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Fatalf("sessionToolName(%q) = (%q, %v)", tc.raw, got, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("sessionToolName(%q) accepted an unknown tool", tc.raw)
		}
	}
}

// The tool travels on the control child's command line next to the reported
// state flag; a watching child never carries one.
func TestSessionToolTravelsWithTheControlChild(t *testing.T) {
	const exe, addr = "unused.exe", "one.local:47000"
	cmd, err := newSessionProcessCommand(exe, addr, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := withSessionTool(cmd, desktopui.DeviceToolTerminal); err != nil {
		t.Fatal(err)
	}
	if err := prepareReportedSessionCommand(addr, cmd); err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "--connect-session", addr, "--tool", "terminal", reportSessionStateFlag}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("control child args = %q, want %q", cmd.Args, want)
	}

	watch, err := newWatchCommand(exe, addr, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := withSessionTool(watch, desktopui.DeviceToolPortMap); err != nil {
		t.Fatal(err)
	}
	if err := prepareReportedSessionCommand(addr, watch); err == nil {
		t.Fatal("a watching child accepted the control status stream")
	}

	fileCmd, err := newSessionProcessCommand(exe, addr, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := withSessionTool(fileCmd, desktopui.DeviceToolFiles); err != nil {
		t.Fatalf("file transfer tool: %v", err)
	}
	if err := prepareReportedSessionCommand(addr, fileCmd); err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{exe, "--connect-session", addr, "--tool", "files", reportSessionStateFlag}
	if !reflect.DeepEqual(fileCmd.Args, wantFiles) {
		t.Fatalf("file transfer child args = %q, want %q", fileCmd.Args, wantFiles)
	}

	if err := withSessionTool(cmd, "shell"); err == nil {
		t.Fatal("an unknown tool was appended to the child command")
	}
	if err := withSessionTool(nil, desktopui.DeviceToolTerminal); err == nil {
		t.Fatal("a nil command accepted a tool")
	}
}

// The public desktop child accepts the file-transfer tool and still rejects
// names outside the session tool set.
func TestDesktopChildAcceptsFileTransferTool(t *testing.T) {
	req := desktopChildRequest{
		Token: account.NewSecret(), Self: "123456789", Target: "234567891",
		Label: "fixture", Access: account.DesktopDirectory, Tool: desktopui.DeviceToolFiles,
	}
	if err := req.validate(); err != nil {
		t.Fatalf("file transfer tool rejected: %v", err)
	}
	req.Tool = "shell"
	if err := req.validate(); err == nil {
		t.Fatal("an unknown tool passed child validation")
	}
}
