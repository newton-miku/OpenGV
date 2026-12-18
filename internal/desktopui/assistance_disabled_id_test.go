package desktopui

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Check the rendered ID glyphs, not a gray caption elsewhere on the card.
func checkHomeIDInk(t *testing.T, w *testWindow, id string, want s.Color) {
	t.Helper()
	b, ok := w.Find(formatAssistID(id))
	if !ok {
		t.Fatal("issued ID is not displayed")
	}
	img := w.Image()
	ink := color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}
	for y := int(b.Y); y < int(b.Y+b.H); y++ {
		for x := int(b.X); x < int(b.X+b.W); x++ {
			if img.RGBAAt(x, y) == ink {
				return
			}
		}
	}
	t.Fatalf("device ID was not painted in %v", want)
}

func checkHomeCodeUnavailable(t *testing.T, w *testWindow, a *App, codes ...string) {
	t.Helper()
	if a.assistCodeVisible || !w.HasText("临时验证码") || !w.HasText("●●●●●●●●") {
		t.Fatal("unavailable code must leave only the old masked placeholder")
	}
	for _, code := range codes {
		if w.HasText(code) {
			t.Fatal("unavailable receiver exposed a credential")
		}
	}
	for _, name := range []string{"显示验证码", "隐藏验证码", "刷新验证码"} {
		absentControl(t, w, ui.RoleButton, name)
	}
}

func TestHomeAssistAssignedIDInkAndCredentialLifecycle(t *testing.T) {
	const id, guest, account, lan = "483927164", "guest-code", "account-code", "lan-code"
	a := &App{Nav: navRemote, RemoteAssistEnabled: true, RemoteAssistCode: lan}
	p := &a.Account
	p.Configured = true
	d, g := &p.Desktop, &p.Desktop.Guest
	d.GuestDisplayID, g.DeviceID, g.Temporary = id, id, guest // Stale lease fields while off.
	g.OnRotateTemporary = func() { t.Fatal("unrequested rotation") }
	w := newTestWindow(t, a.View, 920, 680)
	unavailable := func(status string) {
		t.Helper()
		w.refresh()
		checkHomeIDInk(t, w, id, colTxt2)
		checkHomeCodeUnavailable(t, w, a, guest, account, lan)
		if !w.HasText(status) {
			t.Fatalf("missing receiver status %q", status)
		}
	}
	ready := func(code string) {
		t.Helper()
		w.refresh()
		checkHomeIDInk(t, w, id, colTxt)
		if w.HasText(code) {
			t.Fatal("code shown without an explicit click")
		}
		clickQuality(t, w, "显示验证码")
		if !w.HasText(code) || w.HasText(lan) {
			t.Fatal("did not reveal only the active broker code")
		}
	}
	unavailable("已关闭接收")
	g.Enabled = true
	ready(guest)
	g.Busy = true
	unavailable("接收尚未就绪")
	g.Busy, g.PasswordBusy = false, true
	unavailable("接收尚未就绪")
	g.PasswordBusy, p.Busy = false, true
	unavailable("接收尚未就绪")
	p.Busy, g.Enabled = false, false
	unavailable("已关闭接收")

	p.SetDirectory("alice", []AccountDevice{{ID: id, Current: true}})
	d.IDTemporary = account
	unavailable("已关闭接收")
	d.Mode = AccountReceiveAsk
	ready(account)
	d.Applying = true
	unavailable("接收尚未就绪")
	d.Applying, d.IDPasswordBusy = false, true
	unavailable("接收尚未就绪")
}

func TestHomeAssistNoNumberRecordAndLANFallback(t *testing.T) {
	const lan = "lan-code"
	a := &App{Nav: navRemote, Self: Device{ID: "987654321"}, RemoteAssistEnabled: true, RemoteAssistCode: lan}
	a.Account.Configured = true
	a.Account.Desktop.GuestDisplayID = "invalid"
	w := newTestWindow(t, a.View, 920, 680)
	checkNoRecord := func() {
		t.Helper()
		if !w.HasText("暂无号码记录") || !w.HasText("可能暂未分配") || !w.HasText("未保存") || w.HasText("987 654 321") {
			t.Fatal("missing local records cannot prove that the broker never assigned a number")
		}
		checkHomeCodeUnavailable(t, w, a, lan, "old-account-code")
	}
	checkNoRecord()
	a.Account.SetDirectory("alice", nil)
	a.Account.Desktop.Mode, a.Account.Desktop.IDTemporary = AccountReceiveAsk, "old-account-code"
	w.refresh()
	checkNoRecord()
	for _, demo := range []bool{false, true} {
		a := &App{Nav: navRemote, AssistDemo: demo, RemoteAssistEnabled: true, RemoteAssistCode: lan}
		a.Account.Configured = demo // Demo uses LAN even if an account service is configured.
		w := newTestWindow(t, a.View, 920, 680)
		if w.HasText(lan) {
			t.Fatal("LAN code was not masked initially")
		}
		clickQuality(t, w, "显示验证码")
		if !w.HasText(lan) {
			t.Fatalf("lost explicit LAN reveal (demo=%v)", demo)
		}
		a.RemoteAssistEnabled = false
		w.refresh()
		checkHomeCodeUnavailable(t, w, a, lan)
	}
}

func TestHomeAssistRejectsStaleCodeButtons(t *testing.T) {
	for _, label := range []string{"显示验证码", "刷新验证码"} {
		for _, change := range []string{"close", "new-code", "new-receiver"} {
			t.Run(label+"/"+change, func(t *testing.T) {
				const id, before, after = "483927164", "initial-code", "replacement-code"
				a := &App{Nav: navRemote}
				p, d, g := &a.Account, &a.Account.Desktop, &a.Account.Desktop.Guest
				p.Configured, g.Enabled, g.DeviceID, g.Temporary = true, true, id, before
				rotations := 0
				g.OnRotateTemporary = func() { rotations++ }
				w := newTestWindow(t, a.View, 920, 680)
				b := qualityNode(t, w, ui.RoleButton, label).Bounds
				x, y := b.X+b.W/2, b.Y+b.H/2
				w.Press(ui.Point{X: x, Y: y}, 0)
				switch change { // Change the live state before releasing on the previous frame.
				case "close":
					g.Enabled = false
				case "new-code":
					g.Temporary = after
				case "new-receiver":
					p.SetDirectory("alice", []AccountDevice{{ID: id, Current: true}})
					d.Mode, d.IDTemporary, d.OnRotateIDPassword = AccountReceiveAsk, before, g.OnRotateTemporary
				}
				w.Release(ui.Point{X: x, Y: y})
				w.Frame()
				if rotations != 0 || a.assistCodeVisible || w.HasText(before) || w.HasText(after) {
					t.Fatal("a button from an old frame revealed or rotated a credential")
				}
			})
		}
	}
}
