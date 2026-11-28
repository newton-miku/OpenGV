package account

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

const (
	forgotPath = "/v1/password/forgot"
	resetPath  = "/v1/password/reset"
)

// Password-recovery outcomes shown to the user verbatim.
var (
	ErrPasswordResetUnavailable = errors.New("此服务器暂未开启找回密码，请联系管理员")
	ErrResetCode                = errors.New("验证码错误或已过期，请重新获取")
)

// ForgotPassword asks the server to mail a 6-digit code to a registered
// address. Success does not reveal whether the address is registered.
func (c *Client) ForgotPassword(ctx context.Context, username string) error {
	u, ok := normalizeUsername(username)
	if !ok || !validRegistrationEmail(u) {
		return ErrRegistrationEmail
	}
	return c.call(ctx, http.MethodPost, forgotPath, "", passwordForgotRequest{Username: u}, nil)
}

// ResetPassword sets a new password with the mailed code. The server signs
// out every device of the account, including remembered logins.
func (c *Client) ResetPassword(ctx context.Context, username, code, password string) error {
	u, ok := normalizeUsername(username)
	if !ok || !validRegistrationEmail(u) {
		return ErrRegistrationEmail
	}
	code = strings.TrimSpace(code)
	if !validResetCode(code) {
		return ErrResetCode
	}
	if !validAccountPassword(password) {
		return ErrRegistrationPassword
	}
	return c.call(ctx, http.MethodPost, resetPath, "", passwordResetRequest{Username: u, Code: code, Password: password}, nil)
}
