package main

import (
	"bytes"
	"errors"
	"flag"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
)

const shareAction = "复制并分享"
const displayedFixtureID = "123 456 789"

// Optional idle previews only. Never screenshot a live invite, overwrite a
// previous artifact, or use a native window, the OS clipboard, or a real account.
var sharePreviewDir = flag.String("oneclick-preview-dir", "", "write fresh synthetic offscreen start-assist PNGs to this directory")
var shareCompareDir = flag.String("oneclick-compare-dir", "", "compare offscreen renderings to previously saved previews without writing")

func shareFixture(t *testing.T) *desktopui.App {
	t.Helper()
	a := &desktopui.App{Self: desktopui.Device{Name: "示例设备", ID: "987654321"}}
	a.Account.Configured = true
	unexpected := func() { t.Error("rendering or sharing changed unrelated local settings") }
	a.Account.Desktop.Guest = desktopui.GuestDesktopControls{
		Enabled: true, DeviceID: "123456789", Permanent: true,
		OnSet: func(bool) { unexpected() }, OnRotateTemporary: unexpected, OnSetPassword: func(string) { unexpected() },
	}
	a.OnSetAssistance = func(bool) { unexpected() }
	a.OnCreateWebInvite = unexpected // Replaced by bindWebInvite for the actual click test.
	a.ConfigureFirstUseGuide(0, true, true, func(int, bool, bool) error { unexpected(); return nil })
	return a
}

func shareContains(outer, inner ui.Rect) bool {
	const tol = 1 // Rounding to device pixels can move bounds by a fraction of a DIP.
	return inner.W > 0 && inner.H > 0 && inner.X >= outer.X-tol && inner.Y >= outer.Y-tol &&
		inner.X+inner.W <= outer.X+outer.W+tol && inner.Y+inner.H <= outer.Y+outer.H+tol
}

func shareLocalRow(t *testing.T, w *ui.Tester, width, height int) ui.Rect {
	t.Helper()
	card, hasCard := w.AccessByRole(ui.RoleGroup, "本设备")
	label, hasLabel := w.Find("本机设备 ID")
	id, hasID := w.Find(displayedFixtureID)
	btn, hasBtn := w.AccessByRole(ui.RoleButton, shareAction)
	if !hasCard || !hasLabel || !hasID || !hasBtn || card.Offscreen || btn.Offscreen || btn.Disabled {
		t.Fatal("one of the visible device row elements is missing or the share button is disabled")
	}
	// Card now uses a 2-row UU-style layout: header (title + toggle) above a detail row (ID + share).
	// Height limit is relaxed; elements must be contained and the share button must be on the right.
	if card.Bounds.H > 160 || !shareContains(ui.Rect{W: float32(width), H: float32(height)}, card.Bounds) ||
		!shareContains(card.Bounds, label) || !shareContains(card.Bounds, id) || !shareContains(card.Bounds, btn.Bounds) ||
		btn.Bounds.H < 28 || btn.Bounds.W < 80 || label.Y > id.Y+id.H || id.Y < label.Y-2 {
		t.Fatalf("expected a contained 2-row card in DIPs: card=%v label=%v ID=%v action=%v", card.Bounds, label, id, btn.Bounds)
	}
	for _, s := range w.Texts() {
		if r, ok := w.Find(s); ok && shareContains(card.Bounds, r) {
			switch s {
			case "本设备", "本机设备 ID", displayedFixtureID, shareAction, "允许他人远程协助", "开", "关":
			default:
				t.Fatal("unexpected text inside the local device row")
			}
		}
	}
	buttons := 0
	for _, n := range w.AccessAll() {
		if n.Role == ui.RoleButton && shareContains(card.Bounds, n.Bounds) {
			buttons++
		}
	}
	if buttons < 1 || buttons > 2 {
		t.Fatalf("device card must have 1 or 2 buttons (share + optional toggle), got %d", buttons)
	}
	return card.Bounds
}

func TestOneClickShareNativeLayout(t *testing.T) {
	for _, tc := range []struct {
		name, filename string
		width, height  int
	}{{"desktop", "start-assist.png", 920, 680}, {"narrow", "start-assist-narrow.png", 680, 560}} {
		t.Run(tc.name, func(t *testing.T) {
			a := shareFixture(t)
			w := ui.NewTester(a.View, float32(tc.width), float32(tc.height))
			w.SetScale(1.25)
			w.Frame()
			card := shareLocalRow(t, w, tc.width, tc.height)
			partner, ok := w.Find("远控伙伴设备")
			if !ok || partner.Y < card.Y+card.H || partner.Y+partner.H > float32(tc.height) {
				t.Fatal("the independent partner card is missing, overlapping or offscreen")
			}
			for _, old := range []string{"网页协助", "创建网页邀请", "复制邀请链接", "撤销网页邀请", "允许设备 ID 连接", "设备 ID 接收", "本机局域网地址", "验证方式：", "刷新临时密码", "显示临时密码", "保存长期密码", "验证码设置", "987 654 321"} {
				if _, found := w.AccessNamed(old); found || w.HasText(old) {
					t.Fatal("a removed local section, action or non-routing ID is visible at rest")
				}
			}
			if _, ok := w.AccessByRole(ui.RoleStatus, "邀请状态"); ok || a.AssistDemo || a.WebInvite.State != "" || w.Clipboard() != "" || len(w.OpenedURLs()) != 0 {
				t.Fatal("the idle offline render activated an invitation, clipboard, or URL")
			}
			img := w.Image()
			if img.Bounds().Dx() != tc.width*5/4 || img.Bounds().Dy() != tc.height*5/4 {
				t.Fatal("offscreen image dimensions do not match the requested device-pixel scale")
			}
			if *shareCompareDir != "" {
				if *sharePreviewDir != "" {
					t.Fatal("choose either read-only comparison or writing fresh previews")
				}
				name := filepath.Join(*shareCompareDir, tc.filename)
				prior, err := os.ReadFile(name)
				var rendered bytes.Buffer
				if err != nil || png.Encode(&rendered, img) != nil || !bytes.Equal(prior, rendered.Bytes()) {
					t.Fatal("saved idle preview does not match the current offscreen rendering")
				}
				return
			}
			if *sharePreviewDir == "" {
				return
			}
			f, err := os.OpenFile(filepath.Join(*sharePreviewDir, tc.filename), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				t.Fatal("cannot create a fresh offscreen preview in the requested directory")
			}
			if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
				t.Fatal("offscreen preview was not fully written")
			}
		})
	}
}
