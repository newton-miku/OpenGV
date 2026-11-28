// Package singlefile handles local storage for one explicitly selected file.
// It has no network, directory browsing or desktop-control operations.
package singlefile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// MaxSize is the OpenGV limit for one offer, not a limit inferred from UU.
const MaxSize int64 = 1 << 30

var ErrIntegrity = errors.New("文件长度或 SHA-256 与本次发送信息不符")

// Name is display-only. It is never used to construct the destination path.
type Offer struct {
	Name   string
	Size   int64
	SHA256 [sha256.Size]byte
}

func validLeaf(name string) bool {
	if name == "" || len(name) > 255 || !utf8.ValidString(name) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.ContainsAny(name, "\\/:*?\"<>|") {
		return false
	}
	if strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		n := []rune(stem[3:])
		if len(n) == 1 && strings.ContainsRune("123456789¹²³", n[0]) {
			return false
		}
	}
	return true
}

func (o Offer) Validate() error {
	if !validLeaf(o.Name) || o.Size < 0 || o.Size > MaxSize {
		return fmt.Errorf("文件名或声明的大小无效: %w", fs.ErrInvalid)
	}
	return nil
}

func selectedPath(p string) (string, error) {
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || !validLeaf(filepath.Base(p)) {
		return "", fmt.Errorf("请选择本机的完整文件路径: %w", fs.ErrInvalid)
	}
	if runtime.GOOS == "windows" {
		v := filepath.VolumeName(p)
		if len(v) != 2 || v[1] != ':' || strings.Contains(p[2:], ":") {
			return "", fmt.Errorf("请选择本机磁盘上的文件: %w", fs.ErrInvalid)
		}
	}
	return p, nil
}

// Receiver writes only to a random staging name in the locally chosen parent.
// Close aborts unfinished writes. Cancellation cleans up even if the sender is idle.
type Receiver struct {
	mu                 sync.Mutex
	ctx                context.Context
	stop               func() bool
	dir                *os.Root
	file               *os.File
	stage, target      string
	offer              Offer
	sum                hash.Hash
	size               int64
	done               bool
	result, cleanupErr error
}

func NewReceiver(ctx context.Context, destination string, o Offer) (*Receiver, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := o.Validate(); err != nil {
		return nil, err
	}
	p, err := selectedPath(destination)
	if err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(filepath.Dir(p))
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = dir.Close()
		}
	}()
	target := filepath.Base(p)
	if _, err = dir.Lstat(target); err == nil {
		return nil, fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var file *os.File
	var stage string
	for i := 0; i < 8; i++ {
		stage = ".mygo-" + rand.Text() + ".part"
		if strings.EqualFold(stage, target) {
			continue
		}
		file, err = dir.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	if file == nil {
		return nil, fs.ErrExist
	}
	r := &Receiver{ctx: ctx, dir: dir, file: file, stage: stage, target: target, offer: o, sum: sha256.New()}
	ok = true
	r.mu.Lock()
	defer r.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, r.finishLocked(err)
	}
	r.stop = context.AfterFunc(ctx, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.done {
			r.finishLocked(ctx.Err())
		}
	})
	return r, nil
}

// finishLocked never touches the destination, even when it was created by
// another process after the early existence check.
func (r *Receiver) finishLocked(cause error) error {
	r.done = true
	if r.stop != nil {
		r.stop()
	}
	var closeErr error
	if r.file != nil {
		closeErr = r.file.Close()
		r.file = nil
	}
	unlinkErr := r.dir.Remove(r.stage)
	if errors.Is(unlinkErr, fs.ErrNotExist) {
		unlinkErr = nil
	}
	r.cleanupErr = errors.Join(closeErr, unlinkErr, r.dir.Close())
	if cause == nil && r.cleanupErr != nil {
		r.result = fmt.Errorf("文件已保存，但暂存清理失败：%w", r.cleanupErr)
	} else {
		r.result = errors.Join(cause, r.cleanupErr)
	}
	return r.result
}

func (r *Receiver) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		if r.result != nil {
			return 0, r.result
		}
		return 0, fs.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return 0, r.finishLocked(err)
	}
	if int64(len(p)) > r.offer.Size-r.size {
		return 0, r.finishLocked(ErrIntegrity)
	}
	n, err := r.file.Write(p)
	if n > 0 {
		r.sum.Write(p[:n])
		r.size += int64(n)
	}
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, r.finishLocked(err)
	}
	return n, nil
}

func (r *Receiver) Commit() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return r.result
	}
	if err := r.ctx.Err(); err != nil {
		return r.finishLocked(err)
	}
	if r.size != r.offer.Size || !bytes.Equal(r.sum.Sum(nil), r.offer.SHA256[:]) {
		return r.finishLocked(ErrIntegrity)
	}
	if err := r.file.Sync(); err != nil {
		return r.finishLocked(err)
	}
	err := r.file.Close()
	r.file = nil
	if err != nil {
		return r.finishLocked(err)
	}
	if err = r.ctx.Err(); err != nil {
		return r.finishLocked(err)
	}
	// Atomic create-if-absent. Never replace an existing name and never fall
	// back to copy/truncate on a filesystem that does not support this operation.
	if err = r.dir.Link(r.stage, r.target); err != nil {
		return r.finishLocked(err)
	}
	return r.finishLocked(nil)
}

func (r *Receiver) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.done {
		reason := r.ctx.Err()
		if reason == nil {
			reason = fs.ErrClosed
		}
		r.finishLocked(reason)
	}
	return r.cleanupErr
}
