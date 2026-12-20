package desktopui

import (
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const qrSamplePayload = "OpenGV:qr-login:v1:AAECAwQFBgcICQoLDA0ODw"

func TestAccountQRLoginEntrances(t *testing.T) {
	for _, route := range [][]string{{"账户"}, {"全部设备", "立即登录"}, {"设置", "安全", "前往登录"}} {
		t.Run(route[len(route)-1], func(t *testing.T) {
			a := &App{Nav: navRemote}
			p := &a.Account
			p.Configured, p.Profile.Automatic = true, true
			p.Desktop.OnMode = func(AccountReceiveMode) { t.Fatal("login navigation changed receiving policy") }
			p.OnLogin = func(string, string) { t.Fatal("submitted password login") }
			p.OnForgot = func(string) {}
			p.OnRegister = func(string, string) {}
			starts, cancels := 0, 0
			p.OnQRLogin = func() {
				starts++
				q := p.BeginQRLogin(func() { cancels++ })
				q.Show(image.NewGray(image.Rect(0, 0, 148, 148)), strings.Repeat("电脑", 20), qrSamplePayload, time.Now().Add(time.Minute))
			}
			w := newTestWindow(t, a.View, 680, 560)
			w.SetScale(1.25)
			w.Frame()
			for _, label := range route {
				accountClick(t, w, label)
			}
			if starts != 0 || !w.HasText("登录 OpenGV") || !w.HasText("忘记密码") || !w.HasText("注册新账户") {
				t.Fatal("not the password form, or navigation started a QR attempt")
			}
			accountClick(t, w, "账户密码")
			w.Type("unsent")
			accountClick(t, w, "扫码登录")
			first := p.QRLogin
			if first == nil || starts != 1 || p.password != "" || w.HasText("账户密码") || w.HasText("6 位确认码") {
				t.Fatal("switching modes retained the password or opened the code editor early")
			}
			rect, ok := w.Find("登录二维码")
			if !ok || rect.W != rect.H || rect.W < 148 || rect.X < 240 || rect.Y+rect.H > 560 || rect.X+rect.W > 680 || !w.HasText("剩余") {
				t.Fatalf("QR missing or clipped: %v", rect)
			}
			if w.HasText(qrSamplePayload) {
				t.Fatal("public identifier displayed without request")
			}
			if !w.HasText("手机只能查看一次") || !w.HasText("退出确认页后请在电脑上刷新二维码") {
				t.Fatal("scan did not explain how to recover from an abandoned phone review")
			}
			accountClick(t, w, "无法扫码？显示识别码")
			rect, ok = w.Find(qrSamplePayload)
			if !ok || rect.X+rect.W > 680 || rect.Y+rect.H > 560 || !w.HasText("退出确认页后请在电脑上刷新二维码") {
				t.Fatalf("manual import missing or clipped: %v", rect)
			}
			accountClick(t, w, "隐藏识别码")
			if w.HasText(qrSamplePayload) {
				t.Fatal("manual identifier stayed visible")
			}
			accountClick(t, w, "无法扫码？显示识别码")
			accountClick(t, w, "刷新二维码")
			if starts != 2 || p.QRLogin == first || cancels != 1 || first.bitmap != nil || first.cancel != nil || first.payload != "" || w.HasText(qrSamplePayload) {
				t.Fatal("refresh did not retire exactly the old attempt")
			}
			accountClick(t, w, "密码登录")
			if p.QRLogin != nil || cancels != 2 || w.HasText("登录二维码") || !w.HasText("账户密码") {
				t.Fatal("password switch left a scan active")
			}
			accountClick(t, w, "扫码登录")
			accountClick(t, w, "取消扫码")
			if p.QRLogin != nil || cancels != 3 {
				t.Fatal("cancel failed")
			}
		})
	}
}

func TestAccountQRLoginManualCode(t *testing.T) {
	a := &App{Nav: navAccount}
	p := &a.Account
	p.Configured, p.Profile.Automatic = true, true
	p.Desktop.OnMode = func(AccountReceiveMode) {}
	cancels := 0
	q := p.BeginQRLogin(func() { cancels++ })
	q.Show(image.NewGray(image.Rect(0, 0, 148, 148)), "本机", qrSamplePayload, time.Now().Add(time.Minute))
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	var codes []string
	send := func(code string) { codes = append(codes, code) }
	accountClick(t, w, "无法扫码？显示识别码")
	q.Confirm("", send)
	w.refresh()
	if w.HasText("登录二维码") || q.bitmap != nil || q.payload != "" || w.HasText(qrSamplePayload) || !w.HasText(profileFields) || !w.HasText("壁纸缩略图") || !w.HasText("默认允许同账号设备免密远控") {
		t.Fatal("phone approval retained a scannable QR or omitted login disclosures")
	}
	button := qualityNode(t, w, ui.RoleButton, "确认登录")
	if button.Offscreen || !button.Disabled || button.Bounds.H < 32 {
		t.Fatalf("empty confirmation action is enabled or clipped: %+v", button.Bounds)
	}
	accountClick(t, w, "6 位确认码")
	w.Type("01234x")
	w.Key(0, ui.KeyEnter)
	if len(codes) != 0 || !qualityNode(t, w, ui.RoleButton, "确认登录").Disabled {
		t.Fatal("accepted non-ASCII digits or auto-submitted")
	}
	w.Key(0, ui.KeyBackspace)
	w.refresh()
	w.Type("5")
	field := qualityNode(t, w, ui.RoleTextField, "6 位确认码")
	if !field.Focused || !field.Password || field.Value == "012345" || w.HasText("012345") || len(codes) != 0 {
		t.Fatal("unrelated refresh dropped focus, leaked or submitted a confirmation code")
	}
	w.Key(0, ui.KeyEnter)
	w.Key(0, ui.KeyEnter)
	if len(codes) != 1 || codes[0] != "012345" || w.HasText("6 位确认码") || w.HasText("确认登录") {
		t.Fatal("submission lost leading zero, duplicated, or left the editor mounted")
	}
	if w.HasText("取消扫码") || w.HasText("密码登录") || w.HasText("刷新二维码") || !w.HasText("请勿离开此页") ||
		p.BeginQRLogin(func() {}) != nil || cancels != 0 {
		t.Fatal("in-flight redemption could be cancelled or replaced from the form")
	}
	q.Confirm("核对后重试", send)
	w.refresh()
	if !w.HasText("核对后重试") || !w.HasText("密码登录") || !w.HasText("取消扫码") || !qualityNode(t, w, ui.RoleButton, "确认登录").Disabled {
		t.Fatal("retry reused a previous code")
	}
	accountClick(t, w, "6 位确认码")
	w.Type("999999")
	accountClick(t, w, "确认登录")
	if len(codes) != 2 || codes[1] != "999999" {
		t.Fatal("manual retry was not accepted")
	}
	a.HideSensitiveDisplays()
	if p.QRLogin != nil || cancels != 1 || q.phase != qrFinished || q.submit != nil {
		t.Fatal("lifecycle cleanup failed during submission")
	}
}

func TestAccountQRLoginExpiredCode(t *testing.T) {
	a := &App{Nav: navAccount}
	p := &a.Account
	p.Configured = true
	q := p.BeginQRLogin(func() {})
	q.Show(image.NewGray(image.Rect(0, 0, 148, 148)), "本机", qrSamplePayload, time.Now().Add(time.Minute))
	q.Confirm("", func(string) { t.Fatal("expired confirmation submitted") })
	w := newTestWindow(t, a.View, 680, 560)
	accountClick(t, w, "6 位确认码")
	w.Type("012345")
	// The expiry update has not yet reached the UI queue.
	q.expires = time.Now().Add(-time.Second)
	w.Key(0, ui.KeyEnter)
	accountClick(t, w, "确认登录")
	if q.phase != qrConfirming {
		t.Fatal("expired confirmation advanced to submission")
	}
}

func TestAccountQRLoginPrivacy(t *testing.T) {
	for _, exit := range []string{"navigate", "mask", "identity", "close"} {
		t.Run(exit, func(t *testing.T) {
			a := &App{Nav: navAccount}
			p := &a.Account
			p.Configured = true
			cancels := 0
			q := p.BeginQRLogin(func() { cancels++ })
			q.Show(image.NewGray(image.Rect(0, 0, 148, 148)), "本机", qrSamplePayload, time.Now().Add(time.Minute))
			q.Confirm("", func(string) { t.Fatal("leaving the form submitted a code") })
			w := ui.NewTester(a.View, 920, 680)
			if err := w.Click("6 位确认码"); err != nil {
				t.Fatal(err)
			}
			w.Type("042156")
			switch exit {
			case "navigate":
				if err := w.Click("设置"); err != nil {
					t.Fatal(err)
				}
			case "mask":
				a.HideSensitiveDisplays()
			case "identity":
				p.SetDirectory("alice", nil)
			}
			if exit != "close" && p.QRLogin != nil {
				t.Fatal("attempt survived leaving its page")
			}
			w.Close()
			if p.QRLogin != nil || cancels != 1 || q.submit != nil || q.cancel != nil || q.bitmap != nil || q.name != "" {
				t.Fatal("sensitive QR state survived exit or cleanup was repeated")
			}
		})
	}
}
