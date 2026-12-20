package desktopui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"opengv/internal/proto"
)

func (s *Session) canSelectStreamSize() bool {
	return s.OnStreamSize != nil && !s.ViewOnly && !s.Ended &&
		!s.DisplayBusy && !s.StreamChanging && !s.QualityBusy
}

// Only show caps which can limit this display. An exact fit is useful
// when switching to a larger monitor; keep a previously selected cap
// visible even after switching to a smaller one.
func (s *Session) streamTierSize(tier uint32) (int, int) {
	w, h := proto.FitStream(s.StreamSourceWidth, s.StreamSourceHeight, tier)
	if tier != proto.StreamNative && tier != s.StreamTier &&
		min(w, h) < int(tier) && max(w, h) < int(tier)*16/9 {
		return 0, 0
	}
	return w, h
}

func (s *Session) streamChoices(m *ui.Menu) {
	width, height := s.streamTierSize(proto.StreamNative)
	if width == 0 {
		return
	}
	label := "远端屏幕"
	if s.StreamChanging {
		label = "正在调整传输分辨率…"
	}
	m.Item(label).Trailing(fmt.Sprintf("%d × %d", width, height)).Disabled(true)
	m.Separator()
	index := s.DisplayIndex
	for _, v := range []struct {
		tier  uint32
		label string
	}{
		{0, "自动协商"}, {720, "720P"}, {1080, "1080P"}, {1440, "2K · 1440P"}, {2160, "4K · 2160P"}, {proto.StreamNative, "原始分辨率"},
	} {
		w, h := s.streamTierSize(v.tier)
		if v.tier != 0 && w == 0 {
			continue
		}
		item := m.Item(v.label).Radio(s.StreamTier == v.tier).Disabled(!s.canSelectStreamSize())
		if v.tier == 0 {
			item.Tooltip("按窗口像素、网络状态和解码压力调整传输画面，公网优先 1080P")
		} else if v.tier != proto.StreamNative {
			item.Trailing(fmt.Sprintf("%d × %d", w, h))
		}
		item.OnClick(action(func() {
			if s.DisplayIndex == index && s.canSelectStreamSize() {
				s.OnStreamSize(v.tier)
			}
		}))
	}
}
