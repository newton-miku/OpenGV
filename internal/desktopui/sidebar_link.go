package desktopui

import "github.com/egoist/mygo/ui"

// A device row describes this client's rendered session, not the number of
// other controllers on the remote machine. Selection and directory polling
// do not establish a session. There is at most one outgoing account window.
type deviceLink uint8

const (
	deviceLinkNone deviceLink = iota
	deviceLinkControl
	deviceLinkWatch
)

func (a *App) renderedAccountLink(d AccountDevice) deviceLink {
	v := &a.Account.Desktop
	if d.Current || d.ID == "" || v.OutgoingID != d.ID || v.OutgoingPhase != DesktopStreaming {
		return deviceLinkNone
	}
	if v.OutgoingWatch {
		return deviceLinkWatch
	}
	return deviceLinkControl
}

func (l deviceLink) description() string {
	switch l {
	case deviceLinkWatch:
		return "本机有 1 个只读观看会话"
	case deviceLinkControl:
		return "本机有 1 个远控会话"
	}
	return ""
}
func (l deviceLink) icon() *ui.SVG {
	if l == deviceLinkWatch {
		return iconWatch
	}
	return iconMonitor
}
