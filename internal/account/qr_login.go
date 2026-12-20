package account

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	qrLoginPrefix = "/v1/qr-login/"
	// A scanner parses this as opaque text, never as a URL or a server address.
	qrLoginPayloadPrefix = "OpenGV:qr-login:v1:"
	qrLoginTTL           = 2 * time.Minute
	QRLoginPollInterval  = 2 * time.Second
)

var (
	ErrQRLoginUnavailable = errors.New("此服务器未开放扫码登录，请使用密码登录")
	ErrQRLoginInvalid     = errors.New("扫码登录信息无效")
	ErrQRLoginGone        = errors.New("本次扫码登录已失效，请重新获取二维码")
	ErrQRLoginCode        = errors.New("请核对手机上显示的六位确认码")
)

// Polling never returns an identity, a confirmation code or a session.
type QRLoginState string

const (
	QRLoginPending  QRLoginState = "pending"
	QRLoginApproved QRLoginState = "approved"
	QRLoginRejected QRLoginState = "rejected"
)

// QRLoginTicket stays in memory on the requesting desktop. Encode only Payload
// as a QR code. In particular, neither the ticket nor its private capability
// should be handed to the scanner, serialized to disk, or logged.
type QRLoginTicket struct {
	Payload   string
	ExpiresAt time.Time
	origin    string
	name      string
	access    string
}

func (QRLoginTicket) String() string     { return "QRLoginTicket[redacted]" }
func (t QRLoginTicket) GoString() string { return t.String() }

// QRLoginPreview is the result of an authenticated inspection, not consent.
// Display DeviceName as untrusted plain text, not proof of device ownership.
type QRLoginPreview struct {
	DeviceName  string
	ExpiresAt   time.Time
	origin      string
	id          string
	reviewToken string
}

func (QRLoginPreview) String() string     { return "QRLoginPreview[redacted]" }
func (p QRLoginPreview) GoString() string { return p.String() }

func qrLoginID(payload string) (string, bool) {
	id, ok := strings.CutPrefix(payload, qrLoginPayloadPrefix)
	if !ok {
		return "", false
	}
	_, ok = webIDBoxRaw(id, 16) // canonical unpadded base64url; not a bearer
	return id, ok
}

func qrDeviceName(raw string) (string, bool) {
	name, ok := normalizeDeviceName(raw)
	// In particular, prohibit bidi overrides and line separators in the
	// confirmation prompt, even if the platform accepts them in hostnames.
	return name, ok && strings.IndexFunc(name, func(r rune) bool {
		return !unicode.IsPrint(r) || r == utf8.RuneError
	}) == -1
}
