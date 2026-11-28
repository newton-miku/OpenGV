package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestForgotPasswordFormSendsCodeAndResets(t *testing.T) {
	a := &App{Nav: navAccount}
	a.Account.Configured = true
	a.Account.OnLogin = func(string, string) {}
	var asked, user, code, pw string
	a.Account.OnForgot = func(u string) { asked = u }
	a.Account.OnReset = func(u, c, p string) { user, code, pw = u, c, p }
	w := ui.NewTester(a.View, 920, 680)
	accountClick(t, w, "忘记密码")
	if !w.HasText("找回密码") || w.HasText("登录 OpenGV") {
		t.Fatal("forgot password did not open the reset form")
	}
	a.Account.loginName = " a@qq.com "
	w = ui.NewTester(a.View, 920, 680)
	accountClick(t, w, "发送验证码")
	if asked != "a@qq.com" {
		t.Fatalf("send asked for %q", asked)
	}
	a.Account.resetCode, a.Account.password = " 123456 ", "new-password-1"
	w = ui.NewTester(a.View, 920, 680)
	accountClick(t, w, "重置密码并登录")
	if user != "a@qq.com" || code != "123456" || pw != "new-password-1" || a.Account.password != "" || a.Account.resetCode != "" {
		t.Fatalf("reset got %q %q %q; secrets kept in form", user, code, pw)
	}
	a.Account.LeaveReset()
	w = ui.NewTester(a.View, 920, 680)
	if w.HasText("找回密码") || !w.HasText("登录 OpenGV") {
		t.Fatal("leaving reset must restore the login form")
	}
}
