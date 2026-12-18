//go:build !windows

package wallpaper

// CurrentJPEG is unavailable outside Windows. DecodeJPEG is portable.
func CurrentJPEG() ([]byte, error) { return nil, errUnavailable }
