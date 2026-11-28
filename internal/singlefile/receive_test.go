package singlefile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func offerFor(b []byte) Offer {
	return Offer{Name: "对方建议的名字.bin", Size: int64(len(b)), SHA256: sha256.Sum256(b)}
}
func onlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(names) {
		t.Fatalf("files in destination %v; want %v", entries, names)
	}
	for i, e := range entries {
		if e.Name() != names[i] {
			t.Fatalf("unexpected entry %s; want %s", e.Name(), names[i])
		}
	}
}
func TestSaveOnlySelectedDestination(t *testing.T) {
	for _, data := range [][]byte{nil, bytes.Repeat([]byte{0xff, 0x01, 0x00}, 32769)} {
		dir := t.TempDir()
		dst := filepath.Join(dir, "自己选择.bin")
		rx, err := NewReceiver(context.Background(), dst, offerFor(data))
		if err != nil {
			t.Fatal(err)
		}
		defer rx.Close()
		mid := len(data) / 2
		for _, p := range [][]byte{data[:mid], data[mid:]} {
			if n, e := rx.Write(p); e != nil || n != len(p) {
				t.Fatalf("write %d: %v", n, e)
			}
		}
		if _, e := os.Lstat(dst); !errors.Is(e, fs.ErrNotExist) {
			t.Fatalf("destination visible before commit: %v", e)
		}
		if err = rx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err = rx.Close(); err != nil {
			t.Fatal(err)
		}
		got, e := os.ReadFile(dst)
		if e != nil || !bytes.Equal(data, got) {
			t.Fatalf("saved %d bytes: %v", len(got), e)
		}
		onlyFiles(t, dir, filepath.Base(dst))
	}
}
func TestSaveDiscardsInvalidContent(t *testing.T) {
	for _, part := range []string{"ab", "abcd", "abd"} {
		t.Run(part, func(t *testing.T) {
			dir := t.TempDir()
			rx, e := NewReceiver(context.Background(), filepath.Join(dir, "saved.bin"), offerFor([]byte("abc")))
			if e != nil {
				t.Fatal(e)
			}
			_, e = rx.Write([]byte(part))
			if e == nil {
				e = rx.Commit()
			}
			if !errors.Is(e, ErrIntegrity) {
				t.Fatalf("expected integrity error, got %v", e)
			}
			onlyFiles(t, dir)
		})
	}
}
func TestSavePreservesRacingFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "saved.bin")
	data := []byte("incoming")
	o := offerFor(data)
	r, e := NewReceiver(context.Background(), dst, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, e = r.Write(data); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(dst, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = r.Commit(); !errors.Is(e, fs.ErrExist) {
		t.Fatalf("late collision: %v", e)
	}
	if _, e = NewReceiver(context.Background(), dst, o); !errors.Is(e, fs.ErrExist) {
		t.Fatalf("early collision: %v", e)
	}
	b, e := os.ReadFile(dst)
	if e != nil || string(b) != "keep" {
		t.Fatalf("existing file changed: %q %v", b, e)
	}
	onlyFiles(t, dir, "saved.bin")
}
func TestIdleCancellationCleansStage(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rx, e := NewReceiver(ctx, filepath.Join(dir, "saved"), offerFor([]byte("ab")))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = rx.Write([]byte("a")); e != nil {
		t.Fatal(e)
	}
	cancel()
	// No further network activity or Commit call is required to dispose of the partial file.
	end := time.Now().Add(3 * time.Second)
	for {
		list, e := os.ReadDir(dir)
		if e != nil {
			t.Fatal(e)
		}
		if len(list) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("canceled stage still present: %v", list)
		}
		time.Sleep(time.Millisecond * 5)
	}
	if e = rx.Commit(); !errors.Is(e, context.Canceled) {
		t.Fatalf("late commit returned %v", e)
	}
	onlyFiles(t, dir)
}
