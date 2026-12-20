// Package account manages sign-in and a private, per-account device directory.
// A directory entry is not permission to access a desktop.
package account

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxDevices      = 32
	HeartbeatPeriod = 20 * time.Second
	onlineFor       = 65 * time.Second
	// Account login has an absolute expiry; polling never extends it.
	tokenLifetime = 90 * 24 * time.Hour
	maxRequest    = 8 << 10
	maxResponse   = 64 << 10
)

var (
	ErrCredentials = errors.New("用户名或密码不正确")
	ErrSession     = errors.New("登录已失效，请重新登录")
	ErrBusy        = errors.New("请求过于频繁，请稍后重试")
	ErrDeviceLimit = errors.New("已登录设备已达上限，请在其他设备退出登录，或从设备列表移除一台")
	ErrDevice      = errors.New("这台设备已被移除或不属于当前账户")
)

// Device does not contain a network endpoint or any enrollment secret.
type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	// ViewAvailable advertises a live viewing receiver, never permission to share.
	ViewAvailable bool `json:"viewAvailable,omitempty"`
	// FilesAvailable advertises a live file-invitation inbox, not file access.
	FilesAvailable bool `json:"filesAvailable,omitempty"`
	// WallpaperHash is the lowercase SHA-256 of a private JPEG preview.
	WallpaperHash string `json:"wallpaperHash,omitempty"`
	// Only a different, opted-in device in this account can supply a summary.
	Profile *SharedDeviceProfile `json:"sharedProfile,omitempty"`
}

type Snapshot struct {
	Username string   `json:"username"`
	DeviceID string   `json:"deviceId"`
	Devices  []Device `json:"devices"`
	// Wallpapers advertises authenticated preview transfers. Older servers omit it.
	Wallpapers bool `json:"wallpapers,omitempty"`
	// ProfileSharing describes *this* enrollment, not permission to see peers.
	// A nil value means the broker does not support the sharing switch.
	ProfileSharing *ProfileSharing `json:"profileSharing,omitempty"`
}

// RegisterRequest is the body of POST /v1/register.
type RegisterRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// CaptchaToken is the CaptchaVerifyParam value returned by the Aliyun ESA
	// browser widget. Required when the server has captcha enforcement enabled.
	CaptchaToken string `json:"captchaToken,omitempty"`
}

type LoginRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	Installation string `json:"installation"`
	DeviceName   string `json:"deviceName"`
}

type LoginResult struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	Snapshot  Snapshot  `json:"snapshot"`
}

func normalizeUsername(raw string) (string, bool) {
	u := strings.ToLower(strings.TrimSpace(raw))
	if len(u) < 3 || len(u) > 64 {
		return "", false
	}
	for i := range len(u) {
		b := u[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '.' || b == '-' || b == '_' || b == '@') {
			return "", false
		}
	}
	return u, true
}

func validPassword(p string) bool { return len(p) >= 8 && len(p) <= 128 && utf8.ValidString(p) }

// validAccountPassword is the rule for new account passwords: 8–128 printable
// ASCII characters (letters, digits, symbols; no space or control bytes), with at least
// two character types (letters, digits, symbols). Non-ASCII is refused so a password
// typed through an IME or a different keyboard layout on another device cannot lock
// the owner out. Login keeps validPassword so any earlier account still signs in.
func validAccountPassword(p string) bool {
	if len(p) < 8 || len(p) > 128 {
		return false
	}
	var hasLetter, hasDigit, hasSymbol bool
	for i := range len(p) {
		c := p[i]
		if c <= 0x20 || c > 0x7e { // space is easy to add or lose unseen
			return false
		}
		switch {
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			hasLetter = true
		case c >= '0' && c <= '9':
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	types := 0
	if hasLetter {
		types++
	}
	if hasDigit {
		types++
	}
	if hasSymbol {
		types++
	}
	return types >= 2
}

func normalizeDeviceName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, len(s) != 0 && len(s) <= 128 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

// NewSecret returns an independent 256-bit bearer or installation secret.
func NewSecret() string {
	var b [32]byte
	rand.Read(b[:]) // Go 1.27: rand.Read fills the buffer or terminates the process.
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func ValidSecret(s string) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}

func validDeviceID(s string) bool {
	if len(s) != 9 || s[0] == '0' {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
