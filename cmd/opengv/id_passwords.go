package main

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const idCodeTTL = 10 * time.Minute
const idRetryPause = time.Minute
const idStoreMagic = "OGVP1"
const idCodeAlpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// One verifier is shared by all ID requests to this receiving login. Its file is
// scoped to the broker + registered device by the caller; no code or grant is saved.
type idPasswords struct {
	mu                    sync.Mutex
	path                  string
	now                   func() time.Time
	temp                  string
	expires, blockedUntil time.Time
	failures              int
	permanent             []byte // random 16-byte salt and a 32-byte Argon2id verifier
}

// Guest receive scopes get a fresh password with no persistent verifier.
func newTemporaryIDPasswords() *idPasswords {
	p := &idPasswords{now: time.Now}
	p.rotateLocked()
	return p
}

func newIDPasswords(dir, id string) (*idPasswords, error) {
	if !desktopDeviceID(id) || dir == "" {
		return nil, errors.New("设备密码存储位置无效")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return loadIDPasswords(filepath.Join(dir, "id-password-"+id))
}

// Guest receive has no registered device ID, so its long-term verifier is scoped
// to this installation guest receiver. The temporary code still rotates.
func newGuestIDPasswords(dir string) (*idPasswords, error) {
	if dir == "" {
		return nil, errors.New("设备密码存储位置无效")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return loadIDPasswords(filepath.Join(dir, "id-password-guest"))
}

func loadIDPasswords(path string) (*idPasswords, error) {
	p := &idPasswords{path: path, now: time.Now}
	f, err := os.Open(p.path)
	if err == nil {
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, int64(len(idStoreMagic)+49)))
		if e != nil || len(b) != len(idStoreMagic)+48 || string(b[:len(idStoreMagic)]) != idStoreMagic {
			return nil, errors.New("设备密码记录损坏，已停用密码验证")
		}
		p.permanent = append([]byte(nil), b[len(idStoreMagic):]...)
		clear(b)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	p.rotateLocked()
	return p, nil
}
func (p *idPasswords) rotateLocked() { // 8 uppercase alphanumeric characters; 36*7=252 avoids modulo bias.
	var b [8]byte
	for i := range b {
		for {
			var x [1]byte
			rand.Read(x[:])
			if x[0] < 252 { // 252 = 7 * 36, uniform distribution over 36 symbols
				b[i] = idCodeAlpha[x[0]%36]
				break
			}
		}
	}
	p.temp = string(b[:])
	clear(b[:])
	p.expires = p.now().Add(idCodeTTL)
}
func (p *idPasswords) Temporary() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.now().Before(p.expires) {
		p.rotateLocked()
	}
	return p.temp
}
func (p *idPasswords) Rotate() { p.mu.Lock(); defer p.mu.Unlock(); p.rotateLocked() }
func (p *idPasswords) HasPermanent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.permanent) == 48
}
func validPermanentIDPassword(s string) bool {
	if len(s) < 8 || len(s) > 128 || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	var hasLetter, hasDigit, hasOther bool
	for _, r := range s {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasOther = true
		}
	}
	types := 0
	if hasLetter {
		types++
	}
	if hasDigit {
		types++
	}
	if hasOther {
		types++
	}
	return types >= 2
}
func deriveIDVerifier(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 64*1024, 1, 32)
}
func (p *idPasswords) SetPermanent(s string) error {
	if p.path == "" {
		return errors.New("访客接收仅使用临时密码")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s == "" {
		if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		clear(p.permanent)
		p.permanent = nil
		return nil
	}
	if !validPermanentIDPassword(s) {
		return fmt.Errorf("永久设备密码须为 8–128 个 UTF-8 字节，包含至少两种字符类型（字母、数字或符号），且不含控制字符")
	}
	var salt [16]byte
	rand.Read(salt[:])
	derived := deriveIDVerifier(s, salt[:])
	defer clear(derived)
	record := append([]byte(idStoreMagic), salt[:]...)
	record = append(record, derived...)
	defer clear(record)
	f, err := os.CreateTemp(filepath.Dir(p.path), ".device-password-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(record)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), p.path); err != nil {
		return err
	}
	clear(p.permanent)
	p.permanent = append([]byte(nil), record[len(idStoreMagic):]...)
	return nil
}
func (p *idPasswords) Verify(s string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Before(p.blockedUntil) {
		return false
	}
	if !now.Before(p.expires) {
		p.rotateLocked()
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToUpper(s)), []byte(p.temp)) == 1 {
		p.rotateLocked()
		p.failures = 0
		return true
	}
	if len(p.permanent) == 48 && validPermanentIDPassword(s) {
		d := deriveIDVerifier(s, p.permanent[:16])
		match := subtle.ConstantTimeCompare(d, p.permanent[16:]) == 1
		clear(d)
		if match {
			p.failures = 0
			return true
		}
	}
	p.failures++
	if p.failures >= 5 {
		p.failures = 0
		p.blockedUntil = now.Add(idRetryPause)
	}
	return false
}
