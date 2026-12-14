package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartupTracksBothSignalsAndStops(t *testing.T) {
	for _, order := range [][]string{{"first-frame", "shown"}, {"shown", "first-frame"}} {
		dir := t.TempDir()
		s := beginStartupIn(dir)
		defer s.end()
		s.mark(order[0])
		if s.done {
			t.Fatal("only one signal")
		}
		s.mark(order[1])
		s.mark("later")
		<-s.flushed
		if !s.done {
			t.Fatal("trace still active")
		}
		b, err := os.ReadFile(filepath.Join(dir, "OpenGV", "startup.log"))
		if err != nil || !strings.HasSuffix(string(b), " ready\n") || strings.Contains(string(b), "later") {
			t.Fatal(string(b), err)
		}
	}
}

func TestStartupTimeoutAndRecovery(t *testing.T) {
	s := beginStartupIn(t.TempDir())
	defer s.end()
	s.mark("create-window")
	notified := make(chan string, 1)
	s.watch(time.Millisecond, func(msg string) { notified <- msg })
	select {
	case msg := <-notified:
		if !strings.Contains(msg, "create-window") {
			t.Fatal(msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no slow launch notice")
	}
	s.mark("shown")
	s.mark("first-frame")
	if !s.done {
		t.Fatal("timeout prevented later readiness")
	}
}

func TestStartupUnavailableLogAndRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "OpenGV")
	if err := os.WriteFile(path, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	s := beginStartupIn(dir)
	<-s.flushed
	s.finish("existing-instance")
	dir = t.TempDir()
	path = filepath.Join(dir, "OpenGV", "startup.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 256<<10), 0600); err != nil {
		t.Fatal(err)
	}
	s = beginStartupIn(dir)
	s.finish("existing-instance")
	<-s.flushed
	if info, err := os.Stat(path + ".previous"); err != nil || info.Size() != 256<<10 {
		t.Fatal("rotation", err)
	}
}
