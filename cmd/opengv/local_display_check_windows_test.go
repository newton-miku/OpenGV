package main

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"

	"opengv/internal/media"
)

func TestLocalDisplaySummary(t *testing.T) {
	const empty = "本机未枚举到活动显示器，也可能是查询失败。请唤醒或接上屏幕，在「显示设置」中确认后重新检查。"
	const unverified = "；本次未验证画面采集。"
	primary := media.Display{Primary: 1, Width: 1920, Height: 1080, Name: "fixture-owner-serial", DeviceName: "fixture-private-device"}
	secondary := media.Display{Width: 800, Height: 600, Name: "third-party VDD", DeviceName: "fixture-virtual-device"}
	tests := []struct {
		name     string
		displays []media.Display
		want     string
	}{
		{"nil result", nil, empty},
		{"empty result", []media.Display{}, empty},
		{"primary", []media.Display{primary}, "本机已枚举 1 个活动显示器（主屏 1920×1080）" + unverified},
		{"primary listed second", []media.Display{secondary, primary}, "本机已枚举 2 个活动显示器（主屏 1920×1080）" + unverified},
		{"no primary", []media.Display{secondary}, "本机已枚举 1 个活动显示器" + unverified},
		{"unknown primary dimensions", []media.Display{{Primary: 1, Width: 1920}}, "本机已枚举 1 个活动显示器" + unverified},
		{"ambiguous primary", []media.Display{primary, {Primary: 1, Width: 1280, Height: 720}}, "本机已枚举 2 个活动显示器" + unverified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatLocalDisplaySummary(tt.displays); got != tt.want {
				t.Errorf("summary = %q; want %q", got, tt.want)
			}
		})
	}
}

func TestOpenLocalDisplaySettings(t *testing.T) {
	for _, wantErr := range []error{nil, errors.New("fixture: no Settings handler")} {
		calls := 0
		err := openLocalDisplaySettingsWith(func(hwnd windows.Handle, verb, target, args, cwd *uint16, show int32) error {
			calls++
			if hwnd != 0 || args != nil || cwd != nil || show != windows.SW_SHOWNORMAL {
				t.Fatal("unexpected ShellExecute context or parameters")
			}
			if windows.UTF16PtrToString(verb) != "open" || windows.UTF16PtrToString(target) != "ms-settings:display" {
				t.Fatal("expected only the fixed Windows display Settings URI")
			}
			return wantErr
		})
		if calls != 1 || !errors.Is(err, wantErr) {
			t.Fatalf("calls = %d, error = %v; want one call and %v", calls, err, wantErr)
		}
	}
}
