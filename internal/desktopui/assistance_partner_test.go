package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The adapter hosts the real child view in its own Tester. No native window,
// network, clipboard outside the tester, or session process is involved.
type partnerTestHost struct {
	form                   *AssistancePartner
	view                   *ui.Tester
	opens, closes, focuses int
}

type partnerTestWindow struct {
	host *partnerTestHost
	form *AssistancePartner
}

func (w partnerTestWindow) Close() { w.host.closes++; w.form.Closed() }
func (w partnerTestWindow) Focus() { w.host.focuses++ }

func (h *partnerTestHost) open(f *AssistancePartner) PartnerWindow {
	h.opens++
	h.form, h.view = f, ui.NewTester(f.View, 460, 252)
	return partnerTestWindow{h, f}
}

func partnerShare(id, code string) string {
	return "【OpenGV】请核对伙伴设备\n设备ID：" + id + "\n设备验证码：" + code
}

func partnerFixture() (*App, *partnerTestHost, *[][2]string) {
	a := &App{Nav: navRemote, RemotePartnerID: "296 942 792"}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "116307182", Current: true}})
	var calls [][2]string
	a.Account.Desktop.OnConnectID = func(id, pw string) { calls = append(calls, [2]string{id, pw}) }
	h := new(partnerTestHost)
	a.OpenAssistancePartner = h.open
	return a, h, &calls
}

func TestPartnerWindowExplicitPathsAndFocus(t *testing.T) {
	a, h, calls := partnerFixture()
	home := ui.NewTester(a.View, 920, 680)
	absentControl(t, home, ui.RoleTextField, "临时验证码或永久密码")
	clickMediaRect(home, qualityNode(t, home, ui.RoleTextField, "伙伴的设备ID").Bounds)
	home.Key(0, ui.KeyEnter)
	if h.opens != 1 || len(*calls) != 0 || !h.view.HasText("296 942 792") {
		t.Fatal("home Enter must only open a separate window showing the fixed target ID")
	}
	clickQuality(t, home, "连接")
	if h.focuses != 1 || h.opens != 1 || len(*calls) != 0 {
		t.Fatal("duplicate home click must focus the existing form, not send or open another")
	}
	absentControl(t, h.view, ui.RoleTextField, "伙伴的设备ID")
	field := qualityNode(t, h.view, ui.RoleTextField, "临时验证码或永久密码")
	if !field.Password || field.Offscreen || !qualityNode(t, h.view, ui.RoleButton, "使用密码连接").Disabled {
		t.Fatal("the password field must be editable, masked, and require a value for password submission")
	}
	clickMediaRect(h.view, field.Bounds)
	h.view.Key(0, ui.KeyEnter)
	if len(*calls) != 0 || h.closes != 0 {
		t.Fatal("empty-field Enter silently chose the consent path")
	}
	const permanent = "Fixture-Permanent-42"
	h.view.Type(permanent)
	h.view.Frame()
	field = qualityNode(t, h.view, ui.RoleTextField, "临时验证码或永久密码")
	if h.form.password != permanent || h.view.HasText(permanent) || field.Value != "" || len(*calls) != 0 {
		t.Fatal("typing in the separate form submitted or exposed the credential")
	}
	old := h.form
	h.view.Key(0, ui.KeyEnter)
	old.submit(true)
	if len(*calls) != 1 || (*calls)[0] != [2]string{"296942792", permanent} || h.closes != 1 || old.password != "" || a.partnerForm != nil {
		t.Fatal("explicit field submit did not consume the permanent password exactly once")
	}
	a.pasteAssistance(partnerShare("234567891", "ABCD1234"))
	a.submitAssist()
	if h.form.password != "ABCD1234" {
		t.Fatal("matching clipboard code was not moved to the new form")
	}
	clickQuality(t, h.view, "等待对方同意")
	if len(*calls) != 2 || (*calls)[1] != [2]string{"234567891", ""} || h.closes != 2 || h.form.password != "" {
		t.Fatal("explicit consent request must discard even an existing pasted code")
	}
}

func TestPartnerWindowRechecksAtExplicitSubmit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*App)
	}{
		{"target changed", func(a *App) { a.RemotePartnerID = "345678912" }},
		{"invalid target", func(a *App) { a.RemotePartnerID = "bad ID" }},
		{"self", func(a *App) { a.Account.SetDirectory("alice", []AccountDevice{{ID: a.partnerForm.id, Current: true}}) }},
		{"same account", func(a *App) { a.Account.Devices = append(a.Account.Devices, AccountDevice{ID: a.partnerForm.id}) }},
		{"busy", func(a *App) { a.Account.Busy = true }},
		{"another session", func(a *App) { a.Account.Desktop.OnCancel = func() {} }},
		{"outbound lock", func(a *App) { a.SetAssistanceStatus(AssistanceStatus{Session: &AssistanceSession{Peer: "fixture"}}) }},
		{"signed out", func(a *App) { a.Account.SetDirectory("", nil) }},
		{"switched account", func(a *App) { a.Account.SetDirectory("bob", a.Account.Devices) }},
		{"same user relogin", func(a *App) {
			rows := a.Account.Devices
			a.Account.SetDirectory("", nil)
			a.Account.SetDirectory("alice", rows)
		}},
		{"callback unavailable", func(a *App) { a.Account.Desktop.OnConnectID = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, h, calls := partnerFixture()
			a.pasteAssistance(partnerShare(a.RemotePartnerID, "ABCD1234"))
			a.submitAssist()
			if h.opens != 1 || h.form.password != "ABCD1234" {
				t.Fatal("fixture did not open a credential-bearing child")
			}
			tc.mutate(a)
			h.form.submit(true) // Deliberately no frame between changing state and submitting.
			h.form.submit(false)
			if h.closes != 1 || len(*calls) != 0 || h.form.password != "" || a.partnerForm != nil || a.partnerPaste.code != "" || a.assistStatus == "" {
				t.Fatal("invalidated attempt retained a credential, failed to explain the rejection, or connected")
			}
		})
	}
}

func TestPartnerWindowCancelReplaceAndLateClose(t *testing.T) {
	a, h, calls := partnerFixture()
	home := ui.NewTester(a.View, 920, 680)
	openPasted := func() *AssistancePartner {
		t.Helper()
		a.pasteAssistance(partnerShare("296942792", "ABCD1234"))
		a.submitAssist()
		if h.form.password != "ABCD1234" {
			t.Fatal("fixture failed to prefill the temporary code")
		}
		return h.form
	}
	for _, how := range []string{"button", "Escape", "native close", "main hidden", "navigation", "recent target", "typed target", "unrelated paste"} {
		f := openPasted()
		switch how {
		case "button":
			clickQuality(t, h.view, "取消")
		case "Escape":
			h.view.Key(0, ui.KeyEscape)
		case "native close":
			f.window.Close() // Native window manager invokes Closed independently of form buttons.
		case "main hidden":
			a.DismissAssistancePartner()
		case "navigation":
			a.setNav(navManual)
			a.setNav(navRemote)
		case "recent target":
			a.AssistRecent = []string{"345678912"}
			home.Frame()
			clickQuality(t, home, "使用设备ID 345678912")
		case "typed target":
			home.Frame()
			clickMediaRect(home, qualityNode(t, home, ui.RoleTextField, "伙伴的设备ID").Bounds)
			home.Type("1")
		case "unrelated paste":
			a.pasteAssistance("https://fixture.invalid/")
		}
		f.submit(true)
		if f.password != "" || a.partnerForm != nil || a.partnerPaste.code != "" || len(*calls) != 0 {
			t.Fatalf("%s did not revoke the old window and discard its password", how)
		}
	}
	old := openPasted()
	a.pasteAssistance(partnerShare("345678912", "EFGH5678"))
	a.submitAssist()
	newForm := h.form
	old.Closed() // Asynchronous close notification after the replacement was installed.
	old.submit(true)
	if old.password != "" || a.partnerForm != newForm || newForm.password != "EFGH5678" || len(*calls) != 0 {
		t.Fatal("stale callbacks affected the replacement target or reused its credential")
	}
	newForm.submit(true)
	if len(*calls) != 1 || (*calls)[0] != [2]string{"345678912", "EFGH5678"} {
		t.Fatal("replacement form did not use only its own target and code")
	}
}

func TestPartnerPastedCredentialCannotFollowContext(t *testing.T) {
	for _, how := range []string{"new target", "same user relogin", "switched account", "malformed paste"} {
		t.Run(how, func(t *testing.T) {
			a, h, calls := partnerFixture()
			a.pasteAssistance(partnerShare(a.RemotePartnerID, "ABCD1234"))
			switch how {
			case "new target":
				a.RemotePartnerID = "345678912" // Do not rely solely on an input-change notification.
			case "same user relogin":
				rows := a.Account.Devices
				a.Account.SetDirectory("", nil)
				a.Account.SetDirectory("alice", rows)
			case "switched account":
				a.Account.SetDirectory("bob", a.Account.Devices)
			case "malformed paste":
				a.pasteAssistance("not a device ID")
			}
			a.submitAssist()
			if h.opens != 1 || h.form.password != "" || a.partnerPaste.code != "" || len(*calls) != 0 {
				t.Fatal("a stale paste reached a new account or target")
			}
		})
	}
}

func TestPartnerWindowLifecycleOnControllerUpdateAndOpenFailure(t *testing.T) {
	a, h, calls := partnerFixture()
	home := ui.NewTester(a.View, 920, 680)
	a.pasteAssistance(partnerShare(a.RemotePartnerID, "ABCD1234"))
	a.submitAssist()
	a.Account.SetDirectory("alice", a.Account.Devices) // A routine snapshot is not a logout.
	home.Frame()
	if h.form.password != "ABCD1234" || a.partnerForm != h.form {
		t.Fatal("unchanged identity during refresh incorrectly discarded the form")
	}
	a.SetAssistanceStatus(AssistanceStatus{Session: &AssistanceSession{Peer: "fixture"}})
	home.Frame()
	if a.partnerForm != nil || h.form.password != "" || h.closes != 1 || a.assistStatus != outboundLockMessage {
		t.Fatal("inbound-session update left an armed form visible")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	a.OpenAssistancePartner = nil
	a.pasteAssistance(partnerShare(a.RemotePartnerID, "ABCD1234"))
	a.submitAssist()
	if a.partnerPaste.code != "" || a.partnerForm != nil || !strings.Contains(a.assistStatus, "窗口不可用") {
		t.Fatal("missing native launcher retained the pasted credential or silently fell through")
	}
	var failed *AssistancePartner
	a.OpenAssistancePartner = func(f *AssistancePartner) PartnerWindow { failed = f; return nil }
	a.pasteAssistance(partnerShare(a.RemotePartnerID, "ABCD1234"))
	a.submitAssist()
	if failed == nil || failed.password != "" || a.partnerPaste.code != "" || a.partnerForm != nil || !strings.Contains(a.assistStatus, "窗口不可用") {
		t.Fatal("native window failure retained a credential or silently fell through")
	}
	failed.submit(false) // No stale callback may request access after a failed open.
	if len(*calls) != 0 {
		t.Fatal("failed window requested remote access")
	}
}

func TestAssistanceHomeCachedIDColorAndCodeLifecycle(t *testing.T) {
	const id, code = "483927164", "WXYZ5678"
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	d := &a.Account.Desktop
	d.GuestDisplayID = id
	g := &d.Guest
	sets, rotations := 0, 0
	g.OnSet = func(bool) { sets++ }
	g.OnRotateTemporary = func() { rotations++ }
	g.DeviceID, g.Temporary = id, code // Stale fields from a previous lease must not be used.
	w := ui.NewTester(a.View, 920, 680)
	checkInk := func(label string, want ui.Color) {
		t.Helper()
		bounds, ok := w.Find(label)
		if !ok {
			t.Fatalf("home lost %q", label)
		}
		// Sample only the named glyphs, not a gray caption elsewhere on the card.
		img := w.Image()
		for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y++ {
			for x := int(bounds.X); x < int(bounds.X+bounds.W); x++ {
				p := img.RGBAAt(x, y)
				if p.R == want.R && p.G == want.G && p.B == want.B && p.A == want.A {
					return
				}
			}
		}
		t.Fatalf("%q lacks the expected foreground %v", label, want)
	}
	checkNoCode := func() {
		t.Helper()
		checkHomeCodeUnavailable(t, w, a, code)
		checkInk("●●●●●●●●", colTxt3)
	}
	checkInk(formatAssistID(id), colTxt2)
	checkNoCode()
	if !w.HasText("已关闭接收") || a.CurrentDeviceID() != "" {
		t.Fatal("closed receiver presented cached ID as routable")
	}
	a.RemotePartnerID = id
	a.submitAssist()
	if !strings.Contains(a.assistStatus, "本机") {
		t.Fatal("cached self ID was not rejected at home")
	}
	g.Enabled = true
	w.Frame()
	checkInk(formatAssistID(id), colTxt)
	clickQuality(t, w, "显示验证码")
	if !w.HasText(code) {
		t.Fatal("ready receiver did not reveal its code after an explicit click")
	}
	g.Busy = true
	w.Frame()
	checkInk(formatAssistID(id), colTxt2)
	checkNoCode()
	g.Busy, g.PasswordBusy = false, true
	w.Frame()
	checkInk(formatAssistID(id), colTxt2)
	checkNoCode()
	g.PasswordBusy, g.Enabled = false, false
	w.Frame()
	checkInk(formatAssistID(id), colTxt2)
	checkNoCode()
	if sets != 0 || rotations != 0 {
		t.Fatal("rendering a cached ID implicitly enabled receiving or rotated its credential")
	}
}
