package singlefile

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

const sourceBlockSize = 64 << 10

// Source reads one regular file chosen on this computer. Offer is the only
// information to send to the peer before it accepts. The pathname never
// comes from the peer and is never reopened to supply transfer bytes.
type Source struct {
	ctx   context.Context
	offer Offer // immutable after OpenSource

	mu                 sync.Mutex
	file               *os.File
	sums               [][sha256.Size]byte
	buf, ready         []byte
	next               int
	stop               func() bool
	terminal, closeErr error
}

// OpenSource prepares the offer on a worker, before any data is released.
// A 1 GiB input uses at most 512 KiB of block hashes and a 64 KiB buffer.
func OpenSource(ctx context.Context, selection string) (*Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := selectedPath(selection)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(p)
	dir, err := os.OpenRoot(filepath.Dir(p))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	before, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, fs.ErrInvalid
	}
	o := Offer{Name: name, Size: opened.Size()}
	if err = o.Validate(); err != nil {
		return nil, err
	}
	s := &Source{ctx: ctx, file: f, offer: o, buf: make([]byte, min(int64(sourceBlockSize), o.Size)), sums: make([][sha256.Size]byte, 0, (o.Size+sourceBlockSize-1)/sourceBlockSize)}
	digest := sha256.New()
	for offset := int64(0); offset < o.Size; offset += sourceBlockSize {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		block := s.buf[:min(int64(sourceBlockSize), o.Size-offset)]
		if err = readSelectedBlock(f, block, offset); err != nil {
			return nil, err
		}
		digest.Write(block)
		s.sums = append(s.sums, sha256.Sum256(block))
	}
	if err = s.checkSize(); err != nil {
		return nil, err
	}
	copy(s.offer.SHA256[:], digest.Sum(nil))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.stop = context.AfterFunc(ctx, func() { s.mu.Lock(); defer s.mu.Unlock(); s.finishLocked(ctx.Err()) })
	keep = true
	return s, nil
}

// A short file no longer matches the selection, even if the readable prefix
// would fit in the caller's buffer.
func readSelectedBlock(f *os.File, block []byte, offset int64) error {
	n, err := f.ReadAt(block, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if n != len(block) {
		return ErrIntegrity
	}
	return nil
}

func (s *Source) Offer() Offer { return s.offer }

func (s *Source) checkSize() error {
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != s.offer.Size {
		return ErrIntegrity
	}
	return nil
}

// Read verifies an entire block before it copies even one byte from that
// block to its caller. Short network buffers cannot leak changed contents.
func (s *Source) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal != nil {
		return 0, s.terminal
	}
	if err := s.ctx.Err(); err != nil {
		return 0, s.finishLocked(err)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(s.ready) == 0 {
		if err := s.checkSize(); err != nil {
			return 0, s.finishLocked(err)
		}
		if s.next == len(s.sums) {
			return 0, s.finishLocked(io.EOF)
		}
		offset := int64(s.next) * sourceBlockSize
		block := s.buf[:min(int64(sourceBlockSize), s.offer.Size-offset)]
		if err := readSelectedBlock(s.file, block, offset); err != nil {
			return 0, s.finishLocked(err)
		}
		if sha256.Sum256(block) != s.sums[s.next] {
			return 0, s.finishLocked(ErrIntegrity)
		}
		s.next++
		s.ready = block
	}
	if err := s.ctx.Err(); err != nil {
		return 0, s.finishLocked(err)
	}
	n := copy(p, s.ready)
	s.ready = s.ready[n:]
	return n, nil
}

func (s *Source) finishLocked(reason error) error {
	if s.terminal != nil {
		return s.terminal
	}
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	s.closeErr = s.file.Close()
	s.file = nil
	clear(s.buf)
	s.buf, s.ready, s.sums = nil, nil, nil
	s.terminal = reason
	if s.closeErr != nil {
		if reason == io.EOF {
			s.terminal = s.closeErr
		} else {
			s.terminal = errors.Join(reason, s.closeErr)
		}
	}
	return s.terminal
}

func (s *Source) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	reason := s.ctx.Err()
	if reason == nil {
		reason = fs.ErrClosed
	}
	s.finishLocked(reason)
	return s.closeErr
}
