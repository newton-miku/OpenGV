package desktopui

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
)

func testWallpaperImage() ui.ImageSource {
	img := image.NewRGBA(image.Rect(0, 0, 32, 18))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	return ui.NewBitmap(img)
}

func TestSessionWallpaperLoading(t *testing.T) {
	s := &Session{NativeVideo: true, Wallpaper: testWallpaperImage(), Status: "等待连接"}
	s.OnInput = func(SessionInput) bool { t.Fatal("input before presentation"); return false }
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 450, Y: 350})
	c := w.Image().RGBAAt(120, 180)
	if c.A != 255 || c.R < 205 || c.R > 235 || c.G != c.R || c.B < 249 || s.hasFrame() || s.inputAvailable() {
		t.Fatalf("expected white veil over blue wallpaper without a live picture: %v", c)
	}
	s.FrameWidth, s.FrameHeight = 640, 360
	w.refresh()
	if w.Image().RGBAAt(120, 180).A != 0 || w.HasText("等待远端画面") {
		t.Fatal("wallpaper retained over native frame")
	}
	s.Ended = true
	w.refresh()
	if px := w.Image().RGBAAt(120, 180); px.A != 255 || px.R < 239 {
		t.Fatal("wallpaper revealed after session ended")
	}
}

func TestDirectoryWallpaperPreferred(t *testing.T) {
	a := &App{Nav: navDevice, selectedAccountID: "204958173"}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: a.selectedAccountID, Name: "Laptop", Online: true}})
	img := testWallpaperImage()
	a.Account.Wallpaper = func(id string) ui.ImageSource {
		if id != "204958173" {
			t.Fatal("wrong wallpaper lookup")
		}
		return img
	}
	w := newTestWindow(t, a.View, 920, 680)
	if w.HasText("暂无桌面预览") || !w.HasText("Laptop") {
		t.Fatal("missing preview before connection")
	}
	a.Account.Desktop.OutgoingID, a.Account.Desktop.OutgoingPhase = a.selectedAccountID, DesktopStreaming
	a.Account.Desktop.OnShow = func(string) error { return nil }
	a.Account.Desktop.DirectoryPreview = func(string) ui.ImageSource { t.Fatal("used desktop image despite wallpaper"); return nil }
	w.refresh()
	if !w.HasText("已建立远程连接") {
		t.Fatal("no streaming state")
	}
	a.Account.SetDirectory("", nil)
	if a.Account.Wallpaper != nil || a.Account.WallpaperJPEG != nil {
		t.Fatal("old account kept wallpaper provider")
	}
}
