package account

import (
	"context"
	"errors"
	"testing"
)

// The reported case: a valid QQ address with a short password must name the
// password, and a successful 201 must not surface as a failure.
func TestSelfRegistrationOutcomes(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := context.Background()
	const user, pass = "1316561519@qq.com", "long-enough-pass-1"
	if err := c.Register(ctx, user, "short", ""); !errors.Is(err, ErrRegistrationPassword) {
		t.Fatalf("short password: %v", err)
	}
	for _, bad := range []string{"密码密码密码密码密码密码", "password-with-é-1", "tab\tinside-password"} {
		if err := c.Register(ctx, user, bad, ""); !errors.Is(err, ErrRegistrationPassword) {
			t.Fatalf("non-ASCII/control password %q: %v", bad, err)
		}
		if err := s.AddUser("x"+user, bad); !errors.Is(err, errInvalidAccount) {
			t.Fatalf("server accepted password %q: %v", bad, err)
		}
	}
	if err := c.Register(ctx, "someone@example.com", pass, ""); !errors.Is(err, ErrRegistrationEmail) {
		t.Fatalf("unlisted domain: %v", err)
	}
	if err := c.Register(ctx, user, pass, ""); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("closed server: %v", err)
	}
	s.OpenRegistration()
	if meta, err := c.RegisterMeta(ctx); err != nil || !meta.Open || meta.CaptchaSceneID != nil {
		t.Fatalf("meta: %+v %v", meta, err)
	}
	if err := c.Register(ctx, "  1316561519@QQ.com ", pass, ""); err != nil {
		t.Fatalf("register: %v", err)
	}
	s.mu.RLock()
	_, ok := s.data.Users[user]
	s.mu.RUnlock()
	if !ok {
		t.Fatal("account was not stored under the normalized address")
	}
	for range 2 {
		if err := c.Register(ctx, user, pass, ""); !errors.Is(err, ErrRegistrationTaken) {
			t.Fatalf("duplicate: %v", err)
		}
	}
	if err := c.Register(ctx, "other@163.com", pass, ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("per-IP limit: %v", err)
	}
}
