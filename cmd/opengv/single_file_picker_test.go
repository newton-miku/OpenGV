package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"opengv/internal/singlefile"
)

type pickerFixture struct {
	open func(mygo.OpenDialogOptions) ([]string, error)
	save func(mygo.SaveDialogOptions) (string, error)
}

func (d pickerFixture) Open(o mygo.OpenDialogOptions) ([]string, error) { return d.open(o) }
func (d pickerFixture) Save(o mygo.SaveDialogOptions) (string, error)   { return d.save(o) }

func TestSingleFilePickerUsesSeparateLocalChoices(t *testing.T) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	input := filepath.Join(srcDir, "报告-选取.bin")
	out := filepath.Join(dstDir, "我的副本.bin")
	data := bytes.Repeat([]byte{0, 1, 250}, 23001)
	if err := os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	owner := new(mygo.Window)
	p := singleFilePicker{owner: owner, dialogs: pickerFixture{open: func(o mygo.OpenDialogOptions) ([]string, error) {
		if o.Parent != owner || o.Multiple || o.Directory || o.DefaultPath != "" {
			return nil, errors.New("open dialog did not require an independent single file choice")
		}
		return []string{input}, nil
	}, save: func(o mygo.SaveDialogOptions) (string, error) {
		if o.Parent != owner || o.DefaultPath != "" || !strings.Contains(o.Title, filepath.Base(input)) {
			return "", errors.New("save dialog did not separate the displayed offer from the local path")
		}
		return out, nil
	}}}
	src, err := p.chooseSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	offer := src.Offer()
	if offer.Name != filepath.Base(input) || offer.SHA256 != sha256.Sum256(data) {
		t.Fatalf("wrong offer: %+v", offer)
	}
	rx, err := p.chooseDestination(t.Context(), offer)
	if err != nil {
		t.Fatal(err)
	}
	defer rx.Close()
	if _, err = os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("destination published before commit: %v", err)
	}
	if _, err = io.Copy(rx, src); err != nil {
		t.Fatal(err)
	}
	if err = rx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("chosen file differs", err)
	}
	if _, err = p.chooseDestination(t.Context(), offer); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("existing target: %v", err)
	}
}

func TestSingleFilePickerCancelRejectsLateAnswer(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "late.bin")
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	p := singleFilePicker{owner: new(mygo.Window), dialogs: pickerFixture{save: func(mygo.SaveDialogOptions) (string, error) { close(entered); <-release; return out, nil }}}
	offer := singlefile.Offer{Name: "offered.bin"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		r, err := p.chooseDestination(ctx, offer)
		if r != nil {
			r.Close()
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("picker never opened")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revocation waited for native picker")
	}
	if _, err := p.chooseSource(t.Context()); !errors.Is(err, errPickerBusy) {
		t.Fatalf("overlapping dialog: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("revoked selection touched disk: %v %v", entries, err)
	}
}

func TestSingleFilePickerNoImplicitSelection(t *testing.T) {
	p := singleFilePicker{owner: new(mygo.Window), dialogs: pickerFixture{open: func(mygo.OpenDialogOptions) ([]string, error) { return nil, nil }, save: func(mygo.SaveDialogOptions) (string, error) { return "", nil }}}
	if _, err := p.chooseSource(t.Context()); !errors.Is(err, errPickerDismissed) {
		t.Fatal("dismissed open:", err)
	}
	if _, err := p.chooseDestination(t.Context(), singlefile.Offer{Name: "valid.bin"}); !errors.Is(err, errPickerDismissed) {
		t.Fatal("dismissed save:", err)
	}
	p.dialogs = pickerFixture{open: func(mygo.OpenDialogOptions) ([]string, error) { return []string{"a", "b"}, nil }, save: func(mygo.SaveDialogOptions) (string, error) {
		return "", errors.New("invalid offer reached native dialog")
	}}
	if _, err := p.chooseSource(t.Context()); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal("multiple selection:", err)
	}
	for _, o := range []singlefile.Offer{{Name: "../bad"}, {Name: "ok", Size: -1}, {Name: "ok", Size: singlefile.MaxSize + 1}} {
		if _, err := p.chooseDestination(t.Context(), o); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("bad offer: %v", err)
		}
	}
}
