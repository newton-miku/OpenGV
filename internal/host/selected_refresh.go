package host

import "strings"

// The argument identifies the output already opened for this authorized control
// session. Never query the default monitor or change any display setting.
func selectedRefreshHint(device string, w, h int, current func(string) (int, int, int, bool)) uint32 {
	if current == nil || strings.TrimSpace(device) == "" || strings.IndexByte(device, 0) >= 0 || w <= 0 || h <= 0 {
		return 0
	}
	mw, mh, hz, ok := current(device)
	if !ok || mw != w || mh != h || hz < 24 || hz > 1000 {
		return 0 // refresh is optional; 0/1 often means unknown or default in Win32
	}
	return uint32(hz)
}
