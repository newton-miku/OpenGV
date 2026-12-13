package main

import (
	"errors"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
	"opengv/internal/shortcut"
)

func bindKeyboardPreferences(a *desktopui.App, store mediapref.KeyboardStore, err error) {
	v, err := readKeyboardPreferences(store, err)
	applyKeyboardPreferences(a, store, v, err)
}

func readKeyboardPreferences(store mediapref.KeyboardStore, err error) (mediapref.KeyboardPreferences, error) {
	if err != nil {
		return mediapref.KeyboardPreferences{}, err
	}
	return store.Read()
}

func applyKeyboardPreferences(a *desktopui.App, store mediapref.KeyboardStore, v mediapref.KeyboardPreferences, err error) {
	// Initialize with defaults on first run or if Shortcuts is zero-valued
	if v.Shortcuts == (shortcut.Bindings{}) {
		v.Shortcuts = shortcut.Defaults()
	}
	a.Settings.Shortcuts, a.Settings.KeyEcho = v.Shortcuts, v.KeyEcho
	a.KeyboardPreferenceError = ""
	if err != nil {
		a.KeyboardPreferenceError = "本机键盘设置读取失败；使用默认快捷键，按键提示已关闭。原文件未被覆盖。"
		a.OnKeyboardPreferences = nil
		return
	}
	a.OnKeyboardPreferences = func(shortcuts shortcut.Bindings, echo bool) error {
		if err := store.Save(mediapref.KeyboardPreferences{Shortcuts: shortcuts, KeyEcho: echo}); err != nil {
			return errors.New("请检查本机键盘设置文件、写入权限或可用空间。")
		}
		return nil
	}
}

func loadSessionKeyboardPreferences(s *desktopui.Session, store mediapref.KeyboardStore, err error) error {
	var v mediapref.KeyboardPreferences
	if err == nil {
		v, err = store.Read()
	}
	// Initialize with defaults if Shortcuts is zero-valued
	if v.Shortcuts == (shortcut.Bindings{}) {
		v.Shortcuts = shortcut.Defaults()
	}
	s.Shortcuts, s.KeyEcho = v.Shortcuts, v.KeyEcho
	return err
}
