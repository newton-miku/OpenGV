package logx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLazyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.log")
	l := New(path, false)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("opened before first record")
	}
	l.Close()
	l.Printf("late")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("opened after close")
	}
	l = New(path, false)
	l.Printf("first")
	l.Close()
	l.Close()
	l.Printf("late")
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "first") || strings.Contains(string(b), "late") {
		t.Fatal(string(b), err)
	}
}
