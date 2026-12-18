package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/egoist/mygo"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

type mediaPreferenceStore interface {
	Read() (mediapref.Prefs, error)
	Save(mediapref.Prefs) error
}

// Use the same missing-record policy as the real decoder worker.
type recommendedMediaStore struct{ mediapref.Store }

func (s recommendedMediaStore) Read() (mediapref.Prefs, error) { return s.ReadRecommended() }

// Called only for the real local main window. Neither invitations nor a
// session panel have access to these setters. Demo windows keep in-memory state.
func bindLocalMediaChoices(a *desktopui.App, store mediaPreferenceStore, lookup func(string) (string, bool)) {
	saved, err := store.Read()
	choices := mediapref.Resolve(saved, lookup)
	a.Settings.StillPacing, a.Settings.PreferHardwareDecode = choices.StillPacing, choices.PreferHardwareDecode
	a.MediaStillLocked, a.MediaDecodeLocked = choices.StillForced, choices.DecodeForced
	if err != nil {
		a.MediaStillLocked, a.MediaDecodeLocked = true, true
		a.MediaNote = "本机媒体设置读取失败，已保留原文件；未指定的选项按关闭处理。"
		a.OnMediaPreferences = nil
		return
	}
	var forced []string
	if choices.StillForced {
		forced = append(forced, "静态画面省流")
	}
	if choices.DecodeForced {
		forced = append(forced, "优先硬件解码")
	}
	if len(forced) > 0 {
		a.MediaNote = strings.Join(forced, "、") + "由启动环境指定；移除对应环境变量并重启后可在这里更改。"
	}
	a.OnMediaPreferences = func(still, hw bool) error {
		if choices.StillForced && still != choices.StillPacing || choices.DecodeForced && hw != choices.PreferHardwareDecode {
			return errors.New("该选项由启动环境指定")
		}
		// An override changes only the effective value, never the user preference underneath.
		next := saved
		if !choices.StillForced {
			next.StillPacing = still
		}
		if !choices.DecodeForced {
			next.PreferHardwareDecode = hw
		}
		if e := store.Save(next); e != nil {
			return errors.New("请检查本机配置目录的写入权限或可用空间。")
		}
		saved = next
		return nil
	}
}

// The check is explicit and single-flight; enumeration does not run on the
// MyGo event loop. Marshal results back only while this window is alive.
func bindDisplayCheck(a *desktopui.App, ctx context.Context, update func(func()), check func() string, open func() error) {
	checking := false // local UI thread: callbacks and update closure
	a.OnCheckDisplays = func() {
		if checking || ctx.Err() != nil {
			return
		}
		checking = true
		a.DisplayCheck = "正在检查本机显示输出…"
		go func() {
			result := check()
			if ctx.Err() != nil {
				return
			}
			update(func() {
				if ctx.Err() != nil {
					return
				}
				checking = false
				a.DisplayCheck = result
			})
		}()
	}
	a.OnOpenDisplaySettings = func() {
		if ctx.Err() != nil {
			return
		}
		if e := open(); e != nil {
			a.DisplayCheck = "显示设置未打开，请在 Windows 设置中选择「系统 → 显示」。"
		}
	}
}

func attachLocalMedia(ctx context.Context, w *mygo.Window, a *desktopui.App) {
	store, _ := mediapref.LocalStore() // zero store produces an explicit UI read error
	bindLocalMediaChoices(a, recommendedMediaStore{store}, os.LookupEnv)
	qualityStore, _ := mediapref.LocalStreamQualityStore()
	bindStreamQualityChoices(a, qualityStore)
	keyboardStore, keyboardErr := mediapref.LocalKeyboardStore()
	bindKeyboardPreferences(a, keyboardStore, keyboardErr)
	bindDisplayCheck(a, ctx, desktopui.Updater(w), localDisplaySummary, openLocalDisplaySettings)
}
