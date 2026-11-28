package main

import (
	"errors"

	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

// The main window is the only writer. Session requests and clamped ACKs never
// replace the local preference, so a later direct connection can use the full target.
func bindStreamQualityChoices(a *desktopui.App, store mediapref.StreamQualityStore) {
	q, present, readErr := store.Read()
	a.StreamQualityUnavailable = readErr != nil
	if readErr != nil {
		a.OnStreamQuality, a.OnFollowHostQuality = nil, nil
		return // preserve future/unreadable data; no implicit recommendation
	}
	if present {
		a.SetStreamQuality(q.Kbps, q.FPS)
	}
	a.OnStreamQuality = func(kbps, fps int32) error {
		q := mediapref.StreamQuality{Kbps: kbps, FPS: fps}
		if !q.Valid() {
			return errors.New("请输入 1–200 Mbps，并选择受支持的帧率")
		}
		if err := store.Save(q); err != nil {
			return errors.New("画质未保存。请检查本机配置文件、写入权限或可用空间。")
		}
		return nil
	}
	a.OnFollowHostQuality = func() error {
		if err := store.Clear(); err != nil {
			return errors.New("原画质偏好未移除。请检查配置版本和写入权限。")
		}
		return nil
	}
}
