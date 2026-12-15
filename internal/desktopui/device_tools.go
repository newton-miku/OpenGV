package desktopui

import (
	"errors"
	"slices"

	"github.com/egoist/mygo/ui"
)

type deviceToolID uint8

const (
	toolFiles deviceToolID = iota
	toolWatch
	toolTerminal
	toolPorts
	toolWake
	toolRestart
	toolShutdown
)

var defaultDeviceTools = [...]deviceToolID{toolFiles, toolWatch, toolTerminal, toolPorts}
var devicePowerTools = [...]deviceToolID{toolWake, toolRestart, toolShutdown}

// Device tool identifiers cross the process boundary in the session child's
// --tool flag, so they stay stable when the visible labels change.
const (
	DeviceToolTerminal = "terminal"
	DeviceToolPortMap  = "portmap"
	DeviceToolFiles    = "files"
)

// ValidDeviceTool reports whether tool names a tool a session window can open.
func ValidDeviceTool(tool string) bool {
	switch tool {
	case DeviceToolTerminal, DeviceToolPortMap, DeviceToolFiles:
		return true
	}
	return false
}

// SessionToolHint replaces the launch notice when the device already has a
// control session: the requested tool lives in that window's control bar.
const SessionToolHint = "已在会话中，可从控制中心打开"

// ErrSessionActive reports that a session window already exists, so the launcher
// reused it instead of starting another child.
var ErrSessionActive = errors.New(SessionToolHint)

// deviceToolLabel is the human-readable name used in status messages.
func deviceToolLabel(tool string) string {
	switch tool {
	case DeviceToolTerminal:
		return "终端"
	case DeviceToolPortMap:
		return "端口映射"
	case DeviceToolFiles:
		return "文件传输"
	}
	return tool
}

// deviceToolName maps a toolbar entry to the stable name a session child opens.
func deviceToolName(id deviceToolID) string {
	switch id {
	case toolFiles:
		return DeviceToolFiles
	case toolTerminal:
		return DeviceToolTerminal
	case toolPorts:
		return DeviceToolPortMap
	}
	return ""
}

var deviceToolChevron = lineIcon(`<path d="m9 5 7 7-7 7"/>`)
var deviceWakeGlyph = lineIcon(`<path d="M14 19H4a1.5 1.5 0 0 1-1.5-1.5v-12A1.5 1.5 0 0 1 4 4h16A1.5 1.5 0 0 1 21.5 5.5V12M12 7v4m-3-2a4 4 0 1 0 6 0m1 13a6 6 0 0 1 6-6m-3 6a3 3 0 0 1 3-3"/>`)

type deviceTool struct {
	label string
	icon  *ui.SVG
	run   func()
}

func (a *App) deviceTool(id deviceToolID) deviceTool {
	switch id {
	case toolFiles:
		return deviceTool{"文件传输", iconFiles, a.openFiles}
	case toolWatch:
		return deviceTool{"观看模式", iconWatch, a.watchDevice}
	case toolTerminal:
		return deviceTool{"终端", iconTerminal, func() { a.openTool(DeviceToolTerminal) }}
	case toolPorts:
		return deviceTool{"端口映射", iconPorts, func() { a.openTool(DeviceToolPortMap) }}
	case toolWake:
		return deviceTool{"远程开机", deviceWakeGlyph, nil}
	case toolRestart:
		return deviceTool{"重启", iconRefresh, nil}
	default:
		return deviceTool{"关机", iconPower, nil}
	}
}

// deviceToolsBlockReason describes only a reason common to all tools.
func (a *App) deviceToolsBlockReason() string {
	if a.outboundBlocked() {
		return outboundLockMessage
	}
	if a.selectedAccountID == "" {
		return ""
	}
	d, ok := a.accountDevice(a.selectedAccountID)
	switch {
	case !ok:
		return "设备已不在我的设备中"
	case d.Current:
		return "当前选择的是本机"
	case !d.Online:
		return "设备离线"
	default:
		// Account devices run every desktop tool inside the remote session, so no
		// reason is common to all tools here; each tool reports its own below.
		return ""
	}
}

// availableDeviceTool is shared by the detail toolbar and the More Tools dialog.
// Account devices must never fall through to address-based LAN actions.
func (a *App) availableDeviceTool(id deviceToolID) (deviceTool, string) {
	it := a.deviceTool(id)
	if id == toolWake {
		// An offline device cannot accept a session, but its NIC may still wake it.
		run, why := a.wakeAction()
		it.run = run
		return it, why
	}
	reason := a.deviceToolsBlockReason()
	if target := a.selectedAccountID; target != "" && id == toolWatch && a.Account.Desktop.OnWatch != nil {
		label, action, why := a.accountWatchAction(target)
		it.label, it.run = label, nil
		if action != nil {
			// A stale Start must not become Show, or Show start a new invitation.
			it.run = func() {
				if current, invoke, _ := a.accountWatchAction(target); current == label && invoke != nil {
					invoke(target)
				}
			}
		}
		return it, why
	}
	if reason == "" && a.selectedAccountID != "" {
		// Account devices open these tools inside the remote session, so the
		// click starts (or reuses) that session instead of a LAN connection.
		switch id {
		case toolFiles, toolTerminal, toolPorts:
			target, label := a.selectedAccountID, it.label
			it.run = func() { a.openAccountTool(target, deviceToolName(id), label) }
		case toolRestart, toolShutdown:
			// Restart and shutdown only run inside an authenticated session, behind a
			// confirmation box; this page can only say where that control lives.
			reason = "需进入远程会话，在「控制中心 → 电源」中操作"
		default:
			reason = "尚未接入"
		}
	}
	if reason == "" && it.run == nil {
		reason = "尚未接入"
	}
	if reason != "" {
		it.run = nil
	}
	return it, reason
}

// accountWatchAction never uses an address, a device password or a control callback.
func (a *App) accountWatchAction(id string) (string, func(string), string) {
	const start = "观看模式"
	d, ok := a.accountDevice(id)
	v := &a.Account.Desktop
	switch {
	case !ok || a.Nav != navDevice || id != a.selectedAccountID:
		return start, nil, "设备已不在当前详情中"
	case d.Current:
		return start, nil, "当前选择的是本机"
	case a.outboundBlocked():
		return start, nil, outboundLockMessage
	case v.OutgoingID != "":
		if v.OutgoingID == id && v.OutgoingWatch {
			if v.OutgoingPhase == DesktopStreaming && v.OnShow != nil {
				return "显示观看窗口", func(target string) {
					v.ShowError = ""
					if err := v.OnShow(target); err != nil {
						v.ShowError = "显示观看窗口失败：" + err.Error()
					}
				}, ""
			}
			if v.OutgoingPhase == DesktopEnded {
				return start, nil, "观看已结束，请关闭原窗口"
			}
			return start, nil, "正在等待观看画面"
		}
		return start, nil, "请先关闭当前公网会话窗口"
	case !d.Online:
		return start, nil, "设备离线"
	case a.Account.Busy:
		return start, nil, "设备目录正在更新"
	case !d.ViewAvailable || v.OnWatch == nil:
		return start, nil, "对方未开启观看接收或版本不支持"
	default:
		return start, v.OnWatch, ""
	}
}

func (a *App) deviceToolsOrder() []deviceToolID {
	if len(a.toolOrder) != len(defaultDeviceTools) {
		return defaultDeviceTools[:]
	}
	return a.toolOrder
}

func (a *App) closeMoreTools() {
	a.moreToolsOpen = false
	a.editingToolOrder = false
	a.draftToolOrder = nil
}

func (a *App) startToolOrderEdit() {
	a.draftToolOrder = slices.Clone(a.deviceToolsOrder())
	a.editingToolOrder = true
}

func (a *App) endToolOrderEdit(save bool) {
	if save {
		a.toolOrder = slices.Clone(a.draftToolOrder)
	}
	a.draftToolOrder = nil
	a.editingToolOrder = false
}

func (a *App) moveDeviceTool(id deviceToolID, delta int) {
	i := slices.Index(a.draftToolOrder, id)
	j := i + delta
	if a.editingToolOrder && i >= 0 && j >= 0 && j < len(a.draftToolOrder) {
		a.draftToolOrder[i], a.draftToolOrder[j] = a.draftToolOrder[j], a.draftToolOrder[i]
	}
}

func (a *App) moreToolsDialog(c *ui.Context) {
	if a.Nav != navDevice || !a.moreToolsOpen {
		return
	}
	width, height := c.Size()
	panel := ui.DialogBase(c, &a.moreToolsOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label("更多工具").Size(min(496, max(1, width-32)), min(600, max(1, height-32))).
			Radius(8).Clip().Background(colWhite).Shadow(0, 14, 32, 0, ui.RGBA(0, 0, 0, .23))
		ui.Column(c).Fill().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Row(c).FillWidth().Height(71).Shrink(0).PaddingX(24).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(colLine).Children(func() {
				ui.Text(c, "更多工具").FontSize(19).TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine()
				ui.Spacer(c)
				if !a.editingToolOrder {
					deviceDialogButton(c.Key("sort"), "调整顺序", 80, 28, false, a.startToolOrderEdit)
				} else {
					ui.Text(c, "调整底部工具栏顺序").FontSize(12).TextColor(colTxt2).SingleLine()
				}
			})
			ui.Scroll(c.Key("tool-list")).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(16, 24).Gap(4).AlignItems(ui.Stretch).Children(func() {
					order := a.deviceToolsOrder()
					if a.editingToolOrder {
						order = a.draftToolOrder
					}
					for i, id := range order {
						a.deviceToolRow(c.Key(id), id, true, i, len(order))
					}
					if !a.editingToolOrder {
						for _, id := range devicePowerTools {
							a.deviceToolRow(c.Key(id), id, false, 0, 0)
						}
					}
				})
			})
			ui.Row(c).FillWidth().Height(79).Shrink(0).PaddingX(24).Gap(8).AlignItems(ui.Center).
				Background(colPage).BorderWidth(1, 0, 0, 0).BorderColor(colLine).Children(func() {
				ui.Spacer(c)
				if a.editingToolOrder {
					deviceDialogButton(c.Key("cancel"), "取消", 88, 32, false, func() { a.endToolOrderEdit(false) })
					deviceDialogButton(c.Key("save"), "保存顺序", 112, 32, true, func() { a.endToolOrderEdit(true) })
				} else {
					deviceDialogButton(c.Key("close"), "关闭更多工具", min(220, max(64, width-96)), 32, false, a.closeMoreTools)
				}
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		a.closeMoreTools()
	}
}

func deviceDialogButton(c *ui.Context, label string, w, h float32, primary bool, action func()) {
	bg, fg, border := colWhite, colTxt, colLine
	if primary {
		bg, fg, border = colBlueD, colWhite, colBlueD
	}
	b := ui.ButtonBase(c).Size(w, h).Shrink(0).Radius(4).Background(bg).Border(1, border).Center().Label(label).OnClick(action)
	if !primary && (b.Hovered() || b.Focused()) {
		b.Background(colField)
	}
	text := label
	if text == "关闭更多工具" {
		text = "关闭"
	}
	b.Children(func() { ui.Text(c, text).FontSize(13).TextColor(fg).PassThrough() })
}

func (a *App) deviceToolRow(c *ui.Context, id deviceToolID, pinned bool, i, total int) {
	it, reason := a.availableDeviceTool(id)
	if a.editingToolOrder {
		ui.Row(c).FillWidth().Height(56).Shrink(0).PaddingX(16).Gap(12).AlignItems(ui.Center).
			Radius(4).Background(colSide).Border(1, colLine).Children(func() {
			chromeIcon(c, it.icon, 27, colTxt)
			ui.Text(c, it.label).FontSize(14).TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine()
			ui.Spacer(c)
			var up, down func()
			if i > 0 {
				up = func() { a.moveDeviceTool(id, -1) }
			}
			if i+1 < total {
				down = func() { a.moveDeviceTool(id, 1) }
			}
			iconButton(c.Key("up"), "上移"+it.label, iconChevronUp, 34, 32, 18, false, up)
			iconButton(c.Key("down"), "下移"+it.label, iconChevronDown, 34, 32, 18, false, down)
		})
		return
	}
	bg, fg := colWhite, colTxt
	if pinned {
		bg = colSide
	}
	if it.run == nil {
		fg = colTxt2
	}
	row := ui.ButtonBase(c).FillWidth().Height(56).Shrink(0).Radius(4).Border(1, colLine).Background(bg).Label(it.label)
	if it.run != nil {
		row.OnClick(func() { a.closeMoreTools(); it.run() })
		if row.Hovered() || row.Focused() {
			row.Background(colBluePale).Border(1, colBlue)
		}
	} else {
		// Disabled elements suppress tooltips. Render the reason as readable text instead.
		row.Disabled(true).DimDisabled(false).Description(reason)
	}
	row.Children(func() {
		ui.Row(c).Fill().PaddingX(16).Gap(15).AlignItems(ui.Center).PassThrough().Children(func() {
			chromeIcon(c, it.icon, 28, fg)
			if it.run == nil {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Start).PassThrough().Children(func() {
					ui.Text(c, it.label).FontSize(14).TextColor(fg).SingleLine().PassThrough()
					ui.Text(c, reason).FontSize(12).TextColor(colTxt2).SingleLine().PassThrough()
				})
				return
			}
			ui.Text(c, it.label).FontSize(14).TextColor(fg).PassThrough()
			ui.Spacer(c)
			chromeIcon(c, deviceToolChevron, 16, fg)
		})
	})
}
