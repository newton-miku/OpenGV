package desktopui

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Never change the selected tab optimistically: the decoder publishes the
// new index only after the switch acknowledgement and the first new frame.
func (s *Session) canChooseDisplay() bool {
	return !s.Ended && s.OnSelectDisplay != nil && len(s.Displays) > 1 && s.DisplayIndex >= 0 && s.DisplayIndex < len(s.Displays)
}

// A stream-only transition occupies the display request slot, not the
// input channel. DisplayBusy by itself would also disarm gameplay input.
func (s *Session) displaySwitchBusy() bool { return s.DisplayBusy || s.StreamChanging }

func (s *Session) chooseDisplay(i int) {
	if !s.canChooseDisplay() || s.displaySwitchBusy() || i == s.DisplayIndex || i < 0 || i >= len(s.Displays) {
		return
	}
	s.ResetInput()
	s.menuOpen, s.displayMenu = false, false
	s.OnSelectDisplay(i)
}

func (s *Session) displayChoices(m *ui.Menu) {
	for i, label := range s.Displays {
		m.Item(label).ID("select-display-" + strconv.Itoa(i)).Radio(s.DisplayIndex == i).
			Disabled(s.displaySwitchBusy() || s.DisplayIndex == i).OnClick(action(func() { s.chooseDisplay(i) }))
	}
}

// Leave room for the peer, app picker, duration and native title buttons.
func displayTabCapacity(width float32) int {
	if width < 560 {
		return 0
	} // use one picker, including for just two screens
	return min(6, max(2, int((width-620)/85)))
}

func (s *Session) displayTabs(width float32) {
	count := min(len(s.Displays), displayTabCapacity(width))
	if count == 0 {
		s.displayPickerButton()
		return
	}
	start := min(max(0, s.DisplayIndex-count/2), len(s.Displays)-count)
	tabWidth := min(float32(144), max(float32(72), (width-620)/float32(count)-3))
	ui.Row().Style(style.Height(34), style.AlignSelf(style.End), style.Align(style.Center), style.NoShrink(true), style.Gap(3)).Children(func() {
		for i := start; i < start+count; i++ {
			selected := i == s.DisplayIndex
			label := fmt.Sprintf("显示屏 %d", i+1)
			tab := ui.ButtonBase().Key("display-"+strconv.Itoa(i)).Style(style.Width(tabWidth), style.Height(34), style.Align(style.Center), style.Justify(style.Center), style.Radius(8, 8, 0, 0)).Label("切换到" + label).Tooltip(s.Displays[i]).Disabled(s.modalOpen() || !selected && s.displaySwitchBusy())
			fg := colSessTime
			if selected {
				tab.Style(style.Background(colWhite))
				fg = colBlueD
			} else if !s.displaySwitchBusy() {
				tab.OnClick(action(func() { s.chooseDisplay(i) })).Style(style.Hover(style.Background(colSessOn)))
			}
			tab.Children(func() {
				ui.Row().Style(style.Gap(5), style.Align(style.Center)).PassThrough(true).Children(func() {
					chromeIcon(iconMonitor, 15, fg)
					ui.Text(label).Style(style.FontSize(12), style.TextColor(fg), style.SingleLine(true)).PassThrough(true)
				})
				if selected {
					ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(13), style.Right(13), style.Height(2), style.Radius(1), style.Background(colBlueD)).PassThrough(true)
				}
			})
		}
		if len(s.Displays) > count {
			s.displayPickerButton()
		}
	})
}

func (s *Session) displayPickerButton() {
	open := boolSignal(&s.displayMenu)
	ui.Watch(open.Get, func(on, _ bool) {
		if on {
			s.open, s.menuOpen = false, false
			s.ResetInput()
		}
	})
	btn := ui.ButtonBase().Style(style.Width(28), style.Height(28), style.Align(style.Center), style.Justify(style.Center), style.Radius(8),
		style.Hover(style.Background(colSessHover)), style.Checked(style.Background(colSessHover))).
		Checked(open).Label("全部显示屏").Tooltip("全部显示屏").Disabled(s.displaySwitchBusy() || s.modalOpen())
	btn.PopoverMenuButton(func(m *ui.Menu) {
		revision()
		s.displayChoices(m)
	}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.End}, Open: open})
	btn.Children(func() { chromeIcon(iconChevronDown, 14, colSessTitle) })
}

func (s *Session) scaleChoices(m *ui.Menu) {
	for i, label := range []string{"等比适应窗口", "等比填满窗口", "拉伸填满窗口", "原始大小"} {
		mode := sessionScale(i)
		m.Item(label).Radio(s.videoScale == mode).OnClick(action(func() { s.setVideoScale(mode) }))
	}
}
