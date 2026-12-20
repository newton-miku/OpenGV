package desktopui

import (
	"fmt"
	"image"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// One pointer per attempt. The UI gets the scannable public payload only,
// never a service ticket, installation secret or phone's response.
// All methods run on the UI thread.
type QRLogin struct {
	phase   qrLoginPhase
	cancel  func()
	submit  func(string)
	bitmap  *ui.Bitmap
	payload string
	name    string
	expires time.Time
	message string
}

type qrLoginPhase uint8

const (
	qrStarting qrLoginPhase = iota
	qrScanning
	qrConfirming
	qrSubmitting
	qrFinished
)

// BeginQRLogin also handles an explicit refresh. Never switch out of an
// in-flight password operation, password reset or confirmation submission.
func (p *AccountPage) BeginQRLogin(cancel func()) *QRLogin {
	if !p.Configured || p.Username != "" || p.Busy || p.resetMode || (p.QRLogin != nil && p.QRLogin.phase == qrSubmitting) {
		return nil
	}
	p.CancelQRLogin()
	p.password, p.resetCode, p.Message = "", "", ""
	p.QRLogin = &QRLogin{cancel: cancel}
	return p.QRLogin
}

func (p *AccountPage) CancelQRLogin() {
	if q := p.QRLogin; q != nil {
		p.QRLogin = nil
		q.End("")
	}
}

func (q *QRLogin) Show(img image.Image, name, payload string, expires time.Time) {
	q.phase, q.bitmap, q.name, q.expires = qrScanning, ui.NewBitmap(img).Pixelated(), name, expires
	q.payload = payload
}

func (q *QRLogin) Confirm(message string, submit func(string)) {
	q.phase, q.bitmap, q.message, q.submit = qrConfirming, nil, message, submit
	q.payload = ""
}

func (q *QRLogin) End(message string) {
	if q.cancel != nil {
		q.cancel()
	}
	*q = QRLogin{phase: qrFinished, message: message}
}

func (p *AccountPage) qrLoginSwitch() {
	if p.OnQRLogin == nil {
		return
	}
	var start func()
	if !p.Busy {
		start = func() {
			if p.QRLogin == nil {
				p.OnQRLogin()
			}
		}
	}
	accountButton("扫码登录", start, false)
}

func (p *AccountPage) qrLoginForm(q *QRLogin) {
	back := func() {
		if p.QRLogin == q && q.phase != qrSubmitting {
			p.CancelQRLogin()
		}
	}
	ui.DynamicOn(func() qrLoginPhase {
		revision()
		return q.phase
	}, func(phase qrLoginPhase) {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("扫码登录").Style(s.Grow(1), s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt))
			if phase == qrScanning || phase == qrConfirming || phase == qrFinished {
				accountButton("刷新二维码", func() {
					if p.QRLogin == q && q.phase == phase && p.OnQRLogin != nil {
						p.OnQRLogin()
					}
				}, false)
			}
			if phase != qrSubmitting {
				accountButton("密码登录", back, false)
			}
		})
		switch phase {
		case qrStarting:
			qrHint("正在获取二维码…")
			accountButton("取消扫码", back, false)
		case qrScanning:
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				size, _ := q.bitmap.Size()
				ui.Image(q.bitmap).Style(s.Width(float32(size)), s.Height(float32(size)), s.NoShrink(true)).Label("登录二维码")
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(7)).Children(func() {
					qrHint("请用已登录的 OpenGV 手机端扫码，只确认眼前的电脑。手机只能查看一次，退出确认页后请在电脑上刷新二维码。")
					ui.Text("本机："+q.name).Style(s.Width(s.Fill), s.SingleLine(true), s.TextColor(colTxt), s.FontSize(12))
					qrCountdown(q.expires)
					accountButton("取消扫码", back, false)
				})
			})
			p.qrManualImport(q)
		case qrConfirming:
			qrHint("手机已确认。请手动输入手机上显示的 6 位确认码，不要转告他人。")
			qrCountdown(q.expires)
		case qrSubmitting:
			qrHint("正在登录，请勿离开此页。如有中断，请在手机端刷新设备列表核对。")
		case qrFinished:
			qrHint(q.message)
		}
		appSection(func() { p.profileNotice(profileLogin) })
		appSection(p.receiveLoginNotice)
		if phase == qrConfirming {
			p.qrCodeInput(q, back)
		}
	})
}

// Only reveal the same text as the image on explicit request. In particular,
// don't place it on a potentially synced clipboard or in an editable field.
func (p *AccountPage) qrManualImport(q *QRLogin) {
	if q.payload == "" {
		return
	}
	reveal := ui.NewSignal(false)
	ui.Dynamic(func() {
		shown := reveal.Get()
		label := "无法扫码？显示识别码"
		if shown {
			label = "隐藏识别码"
		}
		accountButton(label, func() {
			if p.QRLogin == q && q.phase == qrScanning && time.Now().Before(q.expires) {
				reveal.Set(!shown)
			}
		}, false)
		if shown {
			qrHint("请在手机端输入以下完整识别码，区分大小写。不要分享给他人。")
			ui.Text(q.payload).Style(s.Width(s.Fill), s.Font("Consolas, monospace"), s.FontSize(14), s.TextColor(colTxt))
		}
	})
}

func qrHint(text string) {
	ui.Text(text).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(colTxt2))
}

// Tick only this label. The controller owns the actual hard expiry, including
// while a request is blocked or the user is sitting in the editor.
func qrCountdown(expires time.Time) {
	tick := ui.NewSignal(0)
	ui.Dynamic(func() {
		n := tick.Get()
		left := time.Until(expires)
		seconds := max(0, (left+time.Second-1)/time.Second)
		ui.Text(fmt.Sprintf("剩余 %d:%02d", seconds/60, seconds%60)).Style(s.FontSize(12), s.TextColor(colBlueD))
		if left > 0 {
			ui.OnCleanup(ui.Current().After(min(time.Second, left), func() { tick.Set(n + 1) }))
		}
	})
}

func validQRLoginCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func (p *AccountPage) qrCodeInput(q *QRLogin, back func()) {
	if q.message != "" {
		qrHint(q.message)
	}
	// Each explicit retry gets a new masked editor. Never put the code in
	// the shared password/reset state, labels, messages or clipboard.
	var code string
	ui.OnCleanup(func() { code = "" })
	submit := func() {
		if p.QRLogin != q || q.phase != qrConfirming || q.submit == nil || !time.Now().Before(q.expires) || !validQRLoginCode(code) {
			return
		}
		value, send := code, q.submit
		code, q.submit, q.phase = "", nil, qrSubmitting
		send(value)
	}
	field := accountInput(&code, "6 位确认码", true, submit)
	appSection(func() {
		var confirm func()
		if validQRLoginCode(field.Get()) {
			confirm = submit
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			accountButton("确认登录", confirm, true)
			accountButton("取消扫码", back, false)
		})
	})
}
