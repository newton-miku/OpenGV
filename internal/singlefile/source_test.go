package singlefile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Source and destination are separate local choices. Only leaf, length and digest
// are suggested to the other side; this test does not use a network session.
func TestSelectedSourceToChosenDestination(t *testing.T) {
	for _, data := range [][]byte{nil, bytes.Repeat([]byte{0, 0xfe, 0x12}, 55001)} {
		dir, dstDir := t.TempDir(), t.TempDir()
		path := filepath.Join(dir, "我的样本.bin")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		src, err := OpenSource(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		o := src.Offer()
		if o.Name != filepath.Base(path) || o.Size != int64(len(data)) || o.SHA256 != sha256.Sum256(data) {
			t.Fatalf("unexpected offer: %+v", o)
		}
		dst := filepath.Join(dstDir, "自己命名.bin")
		rx, err := NewReceiver(context.Background(), dst, o)
		if err != nil {
			t.Fatal(err)
		}
		defer rx.Close()
		n, err := io.CopyBuffer(rx, src, make([]byte, 701))
		if err != nil || n != int64(len(data)) {
			t.Fatalf("copy %d: %v", n, err)
		}
		if err = rx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got, e := os.ReadFile(dst); e != nil || !bytes.Equal(got, data) {
			t.Fatalf("destination differs: %v", e)
		}
		onlyFiles(t, dir, filepath.Base(path))
		onlyFiles(t, dstDir, filepath.Base(dst))
	}
}

func TestSelectedSourceWithholdsChangedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "selected.bin")
	const block = 64 * 1024
	original := bytes.Repeat([]byte{'A'}, 2*block+11)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	src, err := OpenSource(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dstDir := t.TempDir()
	rx, err := NewReceiver(context.Background(), filepath.Join(dstDir, "dest.bin"), src.Offer())
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	first := make([]byte, block)
	if _, err = io.ReadFull(src, first); err != nil {
		t.Fatal(err)
	}
	if _, err = rx.Write(first); err != nil {
		t.Fatal(err)
	}
	changed, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, e := changed.WriteAt([]byte{'B'}, block+3)
	if closeErr := changed.Close(); e != nil || closeErr != nil {
		t.Fatalf("change fixture: %v %v", e, closeErr)
	}
	buf := bytes.Repeat([]byte{0x7b}, block)
	n, err := src.Read(buf)
	if n != 0 || !errors.Is(err, ErrIntegrity) || bytes.Count(buf, []byte{0x7b}) != len(buf) {
		t.Fatalf("released bytes from modified block: n=%d err=%v", n, err)
	}
	if _, err = src.Read(buf); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("late read: %v", err)
	}
	if err = rx.Commit(); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("committed incomplete offer: %v", err)
	}
	onlyFiles(t, dstDir)
}

func TestSelectedSourceCancelAndInvalidSelection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chosen.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative.txt", dir} {
		if src, err := OpenSource(context.Background(), bad); err == nil {
			src.Close()
			t.Fatalf("accepted non-file selection: %q", bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, err := OpenSource(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err = io.ReadFull(src, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	buf := []byte{0}
	if n, e := src.Read(buf); n != 0 || !errors.Is(e, context.Canceled) || buf[0] != 0 {
		t.Fatalf("read after cancellation: %d %v", n, e)
	}
	if _, e := OpenSource(ctx, path); !errors.Is(e, context.Canceled) {
		t.Fatalf("open after cancellation: %v", e)
	}
	other, e := OpenSource(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	if err = other.Close(); err != nil {
		t.Fatal(err)
	}
	if _, e = other.Read(buf); !errors.Is(e, fs.ErrClosed) {
		t.Fatalf("read closed source: %v", e)
	}
}
