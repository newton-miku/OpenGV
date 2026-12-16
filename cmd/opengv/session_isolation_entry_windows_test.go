//go:build ignore

// Named explicitly by buildIsolationFixture only. This executable has no
// ordinary desktop startup path, account service, guest ID lookup or tray.
package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo"
)

func TestMain(m *testing.M) {
	if err := checkIsolationProfile(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	clipboardRead, clipboardWrite = nil, nil
	args := os.Args[1:]
	session := isolationSessionArgs(args)
	if !session {
		var pid int
		if len(args) != 2 || args[0] != isolationMainRun || args[1] != "-test.v" {
			os.Exit(2)
		}
		if _, err := fmt.Fscanln(os.Stdin, &pid); err != nil || pid != os.Getpid() {
			fmt.Fprintln(os.Stderr, "isolation parent not authorized")
			os.Exit(2)
		}
	}
	// A null job handle queries our own job, including in each descendant.
	if !isolationUIRestricted(0) {
		fmt.Fprintln(os.Stderr, "missing isolation job restrictions")
		os.Exit(2)
	}
	if session {
		password, err := readSessionPassword(os.Stdin)
		if err != nil || password != isolationFixturePassword {
			fmt.Fprintln(os.Stderr, "expected the isolation fixture password")
			os.Exit(2)
		}
		if err := runReportedSessionWindow(args[1], password, false, true, ""); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Keep the main goroutine for MyGo. Test cleanup joins both children
	// before releasing the native event loop.
	done := make(chan int, 1)
	mygo.App.WhenReady(func() {
		go func() {
			done <- m.Run()
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(<-done)
}

func TestIsolationNativeParent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	release, err := acquireMainInstance()
	if err != nil {
		t.Fatal(err) // Never wake an existing instance.
	}
	defer release()
	registry := newSessionRegistry()
	check := startIsolationMain(t, registry)
	runIsolationLoopback(t, exe, os.Getenv("OGV_ISOLATION_PROFILE"), registry, check)
	t.Logf(isolationMainDone, os.Getpid())
}
