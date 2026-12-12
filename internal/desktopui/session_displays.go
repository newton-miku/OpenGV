package desktopui

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// Never change the selected tab optimistically: the decoder publishes the
// new index only after the switch acknowledgement and the first new frame.
func (s *Session) canChooseDisplay() bool {
	return !s.Ended && s.OnSelectDisplay != nil && len(s.Displays) > 1 && s.DisplayIndex >= 0 && s.DisplayIndex < len(s.Displays)
}

func (s *Session) chooseDisplay(i int) {
	if !s.canChooseDisplay() || s.DisplayBusy || i == s.DisplayIndex || i < 0 || i >= len(s.Displays) {
		return
	}
	s.ResetInput()
	s.OnSelectDisplay(i)
}

func (s *Session) displayChoices(m *ui.Menu) {
	for i, label := range s.Displays {
		if m.Item(label).ID("select-display-" + strconv.Itoa(i)).Radio(s.DisplayIndex == i).
			Disabled(s.DisplayBusy || s.DisplayIndex == i).Chosen() {
			s.chooseDisplay(i)
		}
	}
}

// Leave room for the peer, app picker, duration and native title buttons.
func displayTabCapacity(width float32) int { return min(6, max(2, int((width-620)/85))) }

func (s *Session) displayTabs(c *ui.Context) {
	width, _ := c.Size()
	count := min(len(s.Displays), displayTabCapacity(width))
	start := min(max(0, s.DisplayIndex-count/2), len(s.Displays)-count)
	tabWidth := min(float32(144), max(float32(72), (width-620)/float32(count)-3))
	ui.Row(c).Height(34).AlignSelf(ui.End).AlignItems(ui.Center).Shrink(0).Gap(3).Children(func() {
		for i := start; i < start+count; i++ {
			selected := i == s.DisplayIndex
			label := fmt.Sprintf("显示屏 %d", i+1)
			tab := ui.ButtonBase(c.Key("display-"+strconv.Itoa(i))).Width(tabWidth).Height(34).
				Label("切换到"+label).Tooltip(s.Displays[i]).Radius(8, 8, 0, 0).Center().Disabled(!selected && s.DisplayBusy)
			fg := colSessTime
			if selected {
				tab.Background(colWhite)
				fg = colBlueD
			} else if !s.DisplayBusy {
				tab.OnClick(func() { s.chooseDisplay(i) })
				if tab.Hovered() {
					tab.Background(colSessOn)
				}
			}
			tab.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).PassThrough().Children(func() {
					chromeIcon(c, iconMonitor, 15, fg)
					ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine().PassThrough()
				})
				if selected {
					ui.Box(c).Absolute().Top(0).Left(13).Right(13).Height(2).Radius(1).Background(colBlueD).PassThrough()
				}
			})
		}
		if len(s.Displays) > count {
			s.displayPickerButton(c.Key("more-displays"), false)
		}
	})
}

func (s *Session) displayPickerButton(c *ui.Context, full bool) {
	width, label := float32(28), "全部显示屏"
	options := ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: &s.displayMenu}
	if full {
		width, label = 66, "切换显示屏"
		options.At, options.Self = ui.AnchorTopEnd, ui.AnchorBottomEnd
	}
	btn := ui.ButtonBase(c).Size(width, 28).Center().Radius(8).Label(label).Tooltip(label).Disabled(s.DisplayBusy)
	btn.PopoverMenuButton(s.displayChoices, options)
	if s.displayMenu {
		s.open, s.menuOpen = false, false
		s.ResetInput()
	}
	if s.displayMenu || btn.Hovered() {
		btn.Background(colSessHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).PassThrough().Children(func() {
			if full {
				chromeIcon(c, iconMonitor, 15, colSessTitle)
				ui.Text(c, fmt.Sprintf("%d/%d", s.DisplayIndex+1, len(s.Displays))).FontSize(11).TextColor(colSessTitle).PassThrough()
			}
			chromeIcon(c, iconChevronDown, 14, colSessTitle)
		})
	})
}

func (s *Session) scaleChoices(m *ui.Menu) {
	for i, label := range []string{"等比适应窗口", "等比填满窗口", "拉伸填满窗口", "原始大小"} {
		mode := sessionScale(i)
		if m.Item(label).Radio(s.videoScale == mode).Chosen() {
			s.setVideoScale(mode)
		}
	}
}
