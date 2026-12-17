package appupdate

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"opengv/internal/updatesig"
)

// Package belongs to one running main process. Files left by a terminated
// process are never discovered or applied based only on their names.
type Package struct {
	release          Release
	temp, target     string
	original, staged os.FileInfo
}

// Download writes next to this executable so that the eventual replacement
// does not cross volumes. The path never comes from the release API.
func (r Release) Download(ctx context.Context, progress func(int)) (*Package, error) {
	if err := r.verifySignature(ctx, nil, updatesig.PublicKey()); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return r.download(ctx, nil, exe, progress)
}

func (r Release) download(ctx context.Context, transport http.RoundTripper, exe string, progress func(int)) (*Package, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if !filepath.IsAbs(exe) || normalized(r.Tag) == "" || r.size <= 0 || r.size > maxAsset {
		return nil, ErrMetadata
	}
	original, err := os.Lstat(exe)
	if err != nil {
		return nil, err
	}
	if !original.Mode().IsRegular() {
		return nil, ErrIntegrity
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".opengv-update-*.tmp")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		tmp.Close()
		if !ok {
			os.Remove(tmp.Name())
		}
	}()
	resp, err := get(ctx, transport, r.url())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != r.size {
		return nil, ErrIntegrity
	}
	body := io.LimitReader(resp.Body, r.size+1)
	hash := sha256.New()
	writer := io.MultiWriter(tmp, hash)
	var n int64
	last := -1
	buf := make([]byte, 128*1024)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		count, readErr := body.Read(buf)
		if count > 0 {
			n += int64(count)
			if n > r.size {
				return nil, ErrIntegrity
			}
			if _, err := writer.Write(buf[:count]); err != nil {
				return nil, err
			}
			if percent := min(99, int(100*n/r.size)); progress != nil && percent != last {
				last = percent
				progress(percent)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	if n != r.size || [32]byte(hash.Sum(nil)) != r.digest || !isClient(tmp) {
		return nil, ErrIntegrity
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	staged, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if progress != nil {
		progress(100)
	}
	ok = true
	return &Package{release: r, target: exe, temp: tmp.Name(), original: original, staged: staged}, nil
}

func isClient(f *os.File) bool {
	info, err := buildinfo.Read(f)
	if err != nil || info.Path != "opengv/cmd/opengv" {
		return false
	}
	var win, amd bool
	for _, s := range info.Settings {
		if s.Key == "GOOS" {
			win = s.Value == "windows"
		}
		if s.Key == "GOARCH" {
			amd = s.Value == "amd64"
		}
	}
	return win && amd
}

func sameFile(path string, expected os.FileInfo) bool {
	found, err := os.Lstat(path)
	return err == nil && found.Mode().IsRegular() && os.SameFile(expected, found) &&
		expected.Size() == found.Size() && expected.ModTime() == found.ModTime()
}

func (p *Package) Discard() {
	if p != nil && sameFile(p.temp, p.staged) {
		os.Remove(p.temp)
	}
}

// Open the exact file that will be renamed. Deny other handles both write
// and delete access until the replacement is complete.
func (p *Package) verifiedFile() (*os.File, error) {
	if !sameFile(p.target, p.original) || !sameFile(p.temp, p.staged) {
		return nil, ErrIntegrity
	}
	f, err := openForReplacement(p.temp, p.staged)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, p.release.size+1))
	if err != nil || n != p.release.size || [32]byte(hash.Sum(nil)) != p.release.digest {
		f.Close()
		return nil, ErrIntegrity
	}
	return f, nil
}

func openForReplacement(path string, expected os.FileInfo) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(handle), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, expected) {
		f.Close()
		return nil, ErrIntegrity
	}
	return f, nil
}

// FILE_RENAME_INFO with POSIX semantics permits replacing an open image on
// NTFS. Do not fall back to two moves on filesystems that lack the operation.
func replaceImage(f *os.File, dst string) error {
	to, err := windows.UTF16FromString(dst)
	if err != nil {
		return err
	}
	var info struct {
		flags uint32
		root  windows.Handle
		size  uint32
		name  [windows.MAX_LONG_PATH]uint16
	}
	if len(to) > len(info.name) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	info.flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.size = uint32((len(to) - 1) * 2)
	copy(info.name[:], to)
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileRenameInfoEx,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Offsetof(info.name))+info.size)
}

// Apply runs only on a clean exit, under the process and session locks.
// Keep a link to the running image before replacing the executable in one
// rename. There is no interval in which the executable path is absent.
func (p *Package) Apply(relaunch func(string) error) error {
	f, err := p.verifiedFile()
	if err != nil {
		return err
	}
	defer f.Close()
	backup := p.target + ".opengv-previous"
	if prev, err := os.Lstat(backup); err == nil {
		if !prev.Mode().IsRegular() {
			return ErrIntegrity
		}
		old, err := os.Open(backup)
		if err != nil {
			return err
		}
		known := isClient(old)
		old.Close()
		if !known {
			return errors.New("unrecognized backup")
		}
		if err := os.Remove(backup); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Link(p.target, backup); err != nil {
		return err
	}
	if !sameFile(backup, p.original) || !sameFile(p.target, p.original) {
		return ErrIntegrity
	}
	if err := replaceImage(f, p.target); err != nil {
		if sameFile(backup, p.original) && sameFile(p.target, p.original) {
			_ = os.Remove(backup)
		}
		return err
	}
	if relaunch != nil {
		err = relaunch(p.target)
	}
	if err != nil {
		_ = f.Close()
		if !sameFile(p.target, p.staged) || !sameFile(backup, p.original) {
			return errors.Join(err, ErrIntegrity)
		}
		old, undo := openForReplacement(backup, p.original)
		if undo != nil {
			return errors.Join(err, undo)
		}
		defer old.Close()
		return errors.Join(err, replaceImage(old, p.target))
	}
	return nil
}
