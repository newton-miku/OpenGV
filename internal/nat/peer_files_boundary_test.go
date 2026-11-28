package nat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opengv/internal/singlefile"
)

// A second grant proves the receiver has already written one full window.
// Interrupt at this boundary without relying on a sleep or filesystem polling.
func TestFilePeerDisconnectAfterFirstWindow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a, b := fileTestPair(t, ctx, false)
	dir := t.TempDir()
	dest := filepath.Join(dir, "本机副本.bin")
	data := bytes.Repeat([]byte{0x37}, fileWindow*fileBlock+1)
	offer := singlefile.Offer{Name: "样本.bin", Size: int64(len(data)), SHA256: sha256.Sum256(data)}
	rx := make(chan error, 1)
	go func() {
		rx <- b.Receive(ctx, func(c context.Context, o singlefile.Offer) (*singlefile.Receiver, error) {
			return singlefile.NewReceiver(c, dest, o)
		})
	}()
	if err := a.wait(ctx, a.ready); err != nil {
		t.Fatal(err)
	}
	meta, err := encodeFileOffer(offer)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.send(ctx, meta); err != nil {
		t.Fatal(err)
	}
	grant, err := a.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if grant[0] != fileGrant || binary.BigEndian.Uint64(grant[1+fileTokenLen:]) != 0 {
		t.Fatal("missing initial save choice")
	}
	token := fileToken(grant[1 : 1+fileTokenLen])
	pos := 0
	for n := 0; n < fileWindow; n++ {
		msg := append(fileControl(fileBytes, token, 0), data[pos:pos+fileBlock]...)
		if err = a.send(ctx, msg); err != nil {
			t.Fatal(err)
		}
		pos += fileBlock
	}
	next, err := a.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if next[0] != fileGrant || binary.BigEndian.Uint64(next[1+fileTokenLen:]) != uint64(pos) || fileToken(next[1:1+fileTokenLen]) != token {
		t.Fatal("missing credit for the bytes written")
	}
	if _, err = os.Stat(dest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial destination visible: %v", err)
	}
	a.Close()
	if err = fileTestAwait(t, ctx, rx); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("receiver after disconnect: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("incomplete file was not removed: %v %v", entries, err)
	}
}

// The name was available in the picker but another writer took it before
// commit. Verify both endpoints' results, not just the contents of the folder.
func TestFilePeerConcurrentSaveKeepsExistingFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a, b := fileTestPair(t, ctx, false)
	from := filepath.Join(t.TempDir(), "发送.bin")
	if err := os.WriteFile(from, []byte("only the source selected for this invitation"), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := singlefile.OpenSource(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "选择的文件.bin")
	prior := []byte("preserve the other writer")
	rx := make(chan error, 1)
	go func() {
		rx <- b.Receive(ctx, func(c context.Context, o singlefile.Offer) (*singlefile.Receiver, error) {
			r, e := singlefile.NewReceiver(c, dest, o)
			if e != nil {
				return nil, e
			}
			f, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return r, e
			}
			_, e = f.Write(prior)
			return r, errors.Join(e, f.Close())
		})
	}()
	err = a.Send(ctx, src)
	if !errors.Is(err, ErrFileUnconfirmed) {
		t.Fatalf("sender reported the wrong save result: %v", err)
	}
	if err = fileTestAwait(t, ctx, rx); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected name conflict, got %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, prior) {
		t.Fatalf("other writer's file changed: %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(dest) {
		t.Fatalf("unexpected receive artifacts: %v, %v", entries, err)
	}
}
