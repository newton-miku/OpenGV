package account

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"testing"
	"time"
)

type captureMailer struct{ sent chan string }

func (m *captureMailer) Send(_ context.Context, to, subject, body string) error {
	m.sent <- to + "\n" + subject + "\n" + body
	return nil
}

var mailedCode = regexp.MustCompile(`(?m)^    (\d{6})$`)

func (m *captureMailer) code(t *testing.T, to string) string {
	t.Helper()
	select {
	case raw := <-m.sent:
		if !strings.HasPrefix(raw, to+"\n"+resetMailSubject+"\n") {
			t.Fatalf("mail went to the wrong place: %q", raw)
		}
		if got := mailedCode.FindStringSubmatch(raw); got != nil {
			return got[1]
		}
		t.Fatalf("no code in mail: %q", raw)
	case <-time.After(5 * time.Second):
		t.Fatal("no reset mail")
	}
	return ""
}

func (m *captureMailer) none(t *testing.T) {
	t.Helper()
	select {
	case raw := <-m.sent:
		t.Fatalf("unexpected mail: %q", raw)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestPasswordResetByEmailCode(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := context.Background()
	const user, oldPass, newPass = "1316561519@qq.com", "old-password-123", "new-password-456"
	if err := c.ForgotPassword(ctx, user); !errors.Is(err, ErrPasswordResetUnavailable) {
		t.Fatalf("feature off: %v", err)
	}
	m := &captureMailer{sent: make(chan string, 8)}
	s.ConfigurePasswordReset(m)
	if meta, err := c.RegisterMeta(ctx); err != nil || !meta.PasswordReset {
		t.Fatalf("meta: %+v %v", meta, err)
	}
	if err := s.AddUser(user, oldPass); err != nil {
		t.Fatal(err)
	}
	install := NewSecret()
	login := func(pw string) (LoginResult, error) {
		return c.Login(ctx, LoginRequest{Username: user, Password: pw, Installation: install, DeviceName: "PC"})
	}
	before, err := login(oldPass)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ForgotPassword(ctx, "nobody@163.com"); err != nil {
		t.Fatalf("unknown address must look identical: %v", err)
	}
	m.none(t)
	if err := c.ForgotPassword(ctx, " 1316561519@QQ.com"); err != nil {
		t.Fatal(err)
	}
	code := m.code(t, user)
	if err := c.ForgotPassword(ctx, user); err != nil {
		t.Fatal(err)
	}
	m.none(t) // resend inside a minute is silent
	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}
	if err := c.ResetPassword(ctx, user, wrong, newPass); !errors.Is(err, ErrResetCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := c.ResetPassword(ctx, user, code, "密码密码密码密码密码密码"); !errors.Is(err, ErrRegistrationPassword) {
		t.Fatalf("non-ASCII new password: %v", err)
	}
	if err := c.ResetPassword(ctx, user, code, "new password 456"); !errors.Is(err, ErrRegistrationPassword) {
		t.Fatalf("new password with a space: %v", err)
	}
	if err := c.ResetPassword(ctx, user, code, newPass); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if err := c.ResetPassword(ctx, user, code, "another-pass-789"); !errors.Is(err, ErrResetCode) {
		t.Fatalf("code reused: %v", err)
	}
	if _, err := c.Devices(ctx, before.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("old session survived reset: %v", err)
	}
	if _, err := login(oldPass); !errors.Is(err, ErrCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, err := login(newPass); err != nil {
		t.Fatalf("new password: %v", err)
	}
	advance(time.Minute)
	if err := c.ForgotPassword(ctx, user); err != nil {
		t.Fatal(err)
	}
	second := m.code(t, user)
	guess := "000000"
	if guess == second {
		guess = "111111"
	}
	for range resetMaxAttempts {
		if err := c.ResetPassword(ctx, user, guess, "third-password-1"); !errors.Is(err, ErrResetCode) {
			t.Fatalf("guess: %v", err)
		}
	}
	if err := c.ResetPassword(ctx, user, second, "third-password-1"); !errors.Is(err, ErrResetCode) {
		t.Fatalf("code survived %d wrong guesses: %v", resetMaxAttempts, err)
	}
}

func TestAccountPasswordCharset(t *testing.T) {
	for pw, want := range map[string]bool{
		"Abc-123_xyz!": true,
		"abc 123 xyz!": false,
		" abc123xyz!!": false,
		"abc123xyz!! ": false,
		"abc123\txyz!": false,
		"密码abc123xyz":  false,
	} {
		if validAccountPassword(pw) != want {
			t.Errorf("validAccountPassword(%q) != %v", pw, want)
		}
	}
}

func TestBuildMailIsSafeMIME(t *testing.T) {
	from, err := mail.ParseAddress("OpenGV <noreply@opengv.ddxnb.cn>")
	if err != nil {
		t.Fatal(err)
	}
	raw := buildMail(from, "a@qq.com", resetMailSubject, resetMailBody("a@qq.com", "123456"), time.Unix(0, 0))
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != resetMailSubject || !strings.HasSuffix(msg.Header.Get("Message-ID"), "@opengv.ddxnb.cn>") {
		t.Fatalf("headers: %q %v %v", subject, msg.Header, err)
	}
	body, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
	if err != nil || !strings.Contains(string(body), "\r\n    123456\r\n") {
		t.Fatalf("body: %q %v", body, err)
	}
	if _, err := NewSMTPMailer(SMTPConfig{Host: "smtp.gmail.com", Port: 587, From: "not an address"}); err == nil {
		t.Fatal("invalid sender accepted")
	}
}
