package main

import (
	"fmt"

	"golang.org/x/sys/windows"

	"opengv/internal/media"
)

// localDisplaySummary is an on-demand check for the local UI. Read the same
// attached-output list as the media backend, without opening a capture.
func localDisplaySummary() string {
	return formatLocalDisplaySummary(media.Displays())
}

func formatLocalDisplaySummary(displays []media.Display) string {
	if len(displays) == 0 {
		// Displays also returns an empty list when DXGI enumeration fails.
		return "本机未枚举到活动显示器，也可能是查询失败。请唤醒或接上屏幕，在「显示设置」中确认后重新检查。"
	}

	text := fmt.Sprintf("本机已枚举 %d 个活动显示器", len(displays))
	var primary *media.Display
	for i := range displays {
		if displays[i].Primary == 0 {
			continue
		}
		if primary != nil {
			// Mirrored outputs can share the desktop origin. Do not guess.
			primary = nil
			break
		}
		primary = &displays[i]
	}
	if primary != nil && primary.Width > 0 && primary.Height > 0 {
		text += fmt.Sprintf("（主屏 %d×%d）", primary.Width, primary.Height)
	}
	return text + "；本次未验证画面采集。"
}

// openLocalDisplaySettings opens a fixed Settings page only when asked locally.
func openLocalDisplaySettings() error {
	return openLocalDisplaySettingsWith(windows.ShellExecute)
}

func openLocalDisplaySettingsWith(execute func(windows.Handle, *uint16, *uint16, *uint16, *uint16, int32) error) error {
	// Both literals are NUL-free. No shell command, parameters or user input.
	verb, _ := windows.UTF16PtrFromString("open")
	target, _ := windows.UTF16PtrFromString("ms-settings:display")
	return execute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}
