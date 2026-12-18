package desktopui

import (
	"errors"
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

var mediaPreview = flag.String("media-settings-preview", "", "write the synthetic MyGo settings view to a new PNG (never overwrite)")

// Exercise the real settings page, scroll container and sidebar, not a mock layout.
func basicSettingsWindow(t *testing.T, a *App, width, height int, scale float32) *testWindow {
	a.ShowSettings()
	w := newTestWindow(t, a.View, width, height)
	w.SetScale(scale)
	return w
}

func advancedSettingsWindow(t *testing.T, a *App, width, height int, scale float32) *testWindow {
	t.Helper()
	w := basicSettingsWindow(t, a, width, height, scale)
	clickQuality(t, w, openAdvancedLabel)
	return w
}

func mediaWindow(t *testing.T, a *App, width, height int, scale float32) *testWindow {
	t.Helper()
	w := advancedSettingsWindow(t, a, width, height, scale)
	w.Scroll(ui.Point{X: float32(width - 80), Y: float32(height - 80)}, 0, 4000)
	return w
}

func mediaClick(t *testing.T, w *testWindow, name string) {
	t.Helper()
	if err := w.Click(name); err != nil {
		t.Fatal(err)
	}
}

func mediaSwitch(t *testing.T, w *testWindow, name string, checked, disabled bool) ui.Rect {
	t.Helper()
	n, ok := w.AccessByRole(ui.RoleSwitch, name)
	if !ok || n.Checked != checked || n.Disabled != disabled || n.Description == "" || n.Offscreen || n.Bounds.W <= 0 || n.Bounds.H <= 0 {
		t.Fatalf("switch %q: checked=%t disabled=%t; got %+v (found=%t)", name, checked, disabled, n, ok)
	}
	return n.Bounds
}

func clickMediaRect(w *testWindow, r ui.Rect) { w.ClickAt(r.Center()) }

func TestMediaSettingsExplicitSaveAndRetry(t *testing.T) {
	a := &App{MediaNote: "本机配置说明（合成）", OnSettingsChange: func() { t.Fatal("media wrote via the legacy callback") }}
	var before, requested [][2]bool
	var fail bool
	a.OnMediaPreferences = func(still, hardware bool) error {
		before = append(before, [2]bool{a.Settings.StillPacing, a.Settings.PreferHardwareDecode})
		requested = append(requested, [2]bool{still, hardware})
		if fail {
			return errors.New("合成写入错误")
		}
		return nil
	}
	w := mediaWindow(t, a, 920, 680, 1)
	w.Frame()
	mediaSwitch(t, w, stillPacingTitle, false, false)
	mediaSwitch(t, w, decodeTitle, false, false)
	if len(requested) != 0 {
		t.Fatal("initial render, scrolling or frame refresh saved a preference")
	}
	mediaClick(t, w, stillPacingTitle) // native caption forwards an explicit click
	mediaSwitch(t, w, stillPacingTitle, true, false)
	fail = true
	clickMediaRect(w, mediaSwitch(t, w, decodeTitle, false, false))
	mediaSwitch(t, w, decodeTitle, false, false)
	if !w.HasText("保存失败，已保留原设置：合成写入错误") || !w.HasText(a.MediaNote) {
		t.Fatal("failed save must leave an inline error without replacing the host note")
	}
	fail = false
	clickMediaRect(w, mediaSwitch(t, w, decodeTitle, false, false))
	mediaSwitch(t, w, decodeTitle, true, false)
	if w.HasText("保存失败，已保留原设置：合成写入错误") || !w.HasText(a.MediaNote) {
		t.Fatal("successful retry must clear just the save error")
	}
	clickMediaRect(w, mediaSwitch(t, w, stillPacingTitle, true, false))
	mediaSwitch(t, w, stillPacingTitle, false, false)
	if !slices.Equal(before, [][2]bool{{false, false}, {true, false}, {true, false}, {true, true}}) ||
		!slices.Equal(requested, [][2]bool{{true, false}, {true, true}, {true, true}, {false, true}}) {
		t.Fatalf("non-atomic or implicit update: before=%v requests=%v", before, requested)
	}
	for _, tab := range []string{"常规", "安全"} {
		mediaClick(t, w, tab)
		if w.HasText(stillPacingTitle) || w.HasText(displayCheckTitle) {
			t.Fatalf("local media controls leaked into tab %q", tab)
		}
	}
	mediaClick(t, w, "高级设置")
	if !w.HasText(decodeTitle) || len(requested) != 4 {
		t.Fatal("remounting the advanced tab hid the preferences or persisted again")
	}
}

func TestMediaSettingsLocksAndLegacyChoices(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		still, decode, bound bool
	}{
		{"still override", true, false, true}, {"decode override", false, true, true},
		{"unreadable config", true, true, true}, {"unbound host", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The effective value can be on even though its switch is locked.
			a := &App{Settings: Settings{StillPacing: tc.still, PreferHardwareDecode: tc.decode, Fps: 30},
				MediaStillLocked: tc.still, MediaDecodeLocked: tc.decode, MediaNote: "本机设置状态（合成）"}
			legacy, writes := 0, 0
			a.OnSettingsChange = func() { legacy++ }
			if tc.bound {
				a.OnMediaPreferences = func(still, decode bool) error { writes++; return nil }
			}
			w := mediaWindow(t, a, 920, 680, 1)
			wantWrites := 0
			for _, toggle := range []struct {
				name string
				on   bool
			}{{stillPacingTitle, tc.still}, {decodeTitle, tc.decode}} {
				disabled := toggle.on || !tc.bound
				clickMediaRect(w, mediaSwitch(t, w, toggle.name, toggle.on, disabled))
				if !disabled {
					wantWrites++
				}
				mediaSwitch(t, w, toggle.name, toggle.on || !disabled, disabled)
			}
			mediaClick(t, w, "流畅 4M")
			mediaClick(t, w, "60 FPS")
			if !w.HasText(a.MediaNote) || writes != wantWrites || legacy != 2 || a.Settings.Quality != 3 || a.Settings.Fps != 60 {
				t.Fatalf("independent locks/legacy choices: settings=%+v media=%d legacy=%d", a.Settings, writes, legacy)
			}
		})
	}
}

func TestMediaSettingsLocalDisplayActions(t *testing.T) {
	a := &App{}
	w := mediaWindow(t, a, 920, 680, 1)
	check, open := 0, 0
	const result = "合成检查结果：未连接真实显示设备。"
	for _, label := range []string{displayCheckTitle, displayOpenTitle} {
		n, ok := w.AccessByRole(ui.RoleButton, label)
		if !ok || !n.Disabled {
			t.Fatalf("unbound local action %q is not disabled", label)
		}
		clickMediaRect(w, n.Bounds)
	}
	if !w.HasText(displayIdleHint) || a.DisplayCheck != "" {
		t.Fatal("mounting the page invented a display result")
	}
	a.OnTool = func(string, string) error { t.Fatal("a local diagnostic dispatched a device tool"); return nil }
	a.OnMediaPreferences = func(bool, bool) error { t.Fatal("a local diagnostic saved preferences"); return nil }
	a.OnCheckDisplays = func() { check++; a.DisplayCheck = result }
	w.refresh()
	mediaClick(t, w, displayCheckTitle)
	if n, ok := w.AccessByRole(ui.RoleButton, displayOpenTitle); !ok || !n.Disabled || !w.HasText(result) || check != 1 || open != 0 {
		t.Fatal("check must update just the local result; opening settings is independently bound")
	}
	a.OnOpenDisplaySettings = func() { open++ }
	w.refresh()
	mediaClick(t, w, displayOpenTitle)
	if check != 1 || open != 1 || a.DisplayCheck != result {
		t.Fatalf("local dispatch crossed actions: check=%d open=%d result=%q", check, open, a.DisplayCheck)
	}
}

func TestMediaSettingsNarrowAndDPI(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		scale         float32
	}{{920, 680, 1}, {640, 720, 1.5}, {560, 740, 2}} {
		t.Run(fmt.Sprintf("%dx%d@%.2f", tc.width, tc.height, tc.scale), func(t *testing.T) {
			a := &App{MediaNote: "本机偏好由本机保存。此说明仅用于离屏布局测试。", DisplayCheck: "合成检查结果：本机输出详情在窄窗内换行。",
				OnMediaPreferences: func(bool, bool) error { return nil }, OnCheckDisplays: func() {}, OnOpenDisplaySettings: func() {}}
			w := mediaWindow(t, a, tc.width, tc.height, tc.scale)
			if got := w.Image().Bounds().Size(); got.X != int(float32(tc.width)*tc.scale) || got.Y != int(float32(tc.height)*tc.scale) {
				t.Fatalf("not rendered at requested DPI: %v", got)
			}
			first := mediaSwitch(t, w, stillPacingTitle, false, false)
			second := mediaSwitch(t, w, decodeTitle, false, false)
			for _, item := range []struct {
				text string
				endX float32
			}{{stillPacingTitle, first.X}, {stillPacingHint, first.X}, {decodeTitle, second.X}, {decodeHint, second.X}, {a.MediaNote, float32(tc.width - 39)},
				{a.DisplayCheck, float32(tc.width - 39)}, {displayCheckTitle, float32(tc.width - 39)}, {displayOpenTitle, float32(tc.width - 39)}} {
				r, ok := w.Find(item.text)
				if !ok || r.X < 279 || r.W <= 0 || r.H <= 0 || r.X+r.W > item.endX+1 || r.Y < 0 || r.Y+r.H > float32(tc.height) {
					t.Fatalf("content crossed its card, switch or viewport: %q %+v (right limit %.1f)", item.text, r, item.endX)
				}
			}
			check, _ := w.AccessByRole(ui.RoleButton, displayCheckTitle)
			open, _ := w.AccessByRole(ui.RoleButton, displayOpenTitle)
			for _, r := range []ui.Rect{first, second, check.Bounds, open.Bounds} {
				if r.W <= 0 || r.H <= 0 || r.X < 279 || r.X+r.W > float32(tc.width-39) || r.Y < 0 || r.Y+r.H > float32(tc.height) {
					t.Fatalf("interactive target outside card or viewport: %+v", r)
				}
			}
			if open.Bounds.X < check.Bounds.X+check.Bounds.W && open.Bounds.Y < check.Bounds.Y+check.Bounds.H {
				t.Fatalf("local buttons overlap: check=%+v open=%+v", check.Bounds, open.Bounds)
			}
			if tc.width == 560 && open.Bounds.Y < check.Bounds.Y+check.Bounds.H {
				t.Fatalf("buttons did not wrap in the narrow card: check=%+v open=%+v", check.Bounds, open.Bounds)
			}
		})
	}
}

// The optional evidence file uses only Tester.Image (in-memory software rendering).
// There is no window capture, account data, display query or OS-settings action.
func TestMediaSettingsSyntheticPreview(t *testing.T) {
	a := &App{Settings: Settings{Quality: 2, Fps: 30}, OnMediaPreferences: func(bool, bool) error { return nil },
		OnCheckDisplays: func() {}, OnOpenDisplaySettings: func() {}}
	w := mediaWindow(t, a, 920, 680, 1.5)
	mediaSwitch(t, w, stillPacingTitle, false, false)
	mediaSwitch(t, w, decodeTitle, false, false)
	if !w.HasText(displayIdleHint) || a.DisplayCheck != "" {
		t.Fatal("preview must not show a sample measurement")
	}
	if *mediaPreview == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(*mediaPreview), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*mediaPreview, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		t.Fatal(err)
	}
	encodeErr := png.Encode(f, w.Image())
	closeErr := f.Close()
	if err := errors.Join(encodeErr, closeErr); err != nil {
		t.Fatal(err)
	}
}
