package desktopui

import (
	"errors"
	"slices"

	s "github.com/egoist/mygo/style"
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

// ToolBlockReason only permits starting a new session or reusing this
// device's live control window. Watching is never upgraded to control.
func (v *AccountDesktopControls) ToolBlockReason(id string) string {
	switch {
	case v.OutgoingID == "":
		return ""
	case v.OutgoingPhase == DesktopEnded:
		return "会话已结束，请先关闭原窗口"
	case v.OutgoingID != id:
		return "请先关闭其他设备的公网会话窗口"
	case v.OutgoingWatch:
		return "观看模式不能使用远控工具，请先关闭观看窗口"
	case v.OutgoingPhase != DesktopStreaming:
		return "正在连接，请等待远端画面"
	default:
		return ""
	}
}

func (a *App) accountToolBlockReason(id string) string {
	if id == "" || a.Nav != navDevice || a.selectedAccountID != id {
		return "设备已不在当前详情中"
	}
	if reason := a.deviceToolsBlockReason(); reason != "" {
		return reason
	}
	if a.Account.Busy {
		return "设备目录正在更新"
	}
	return a.Account.Desktop.ToolBlockReason(id)
}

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
			reason = a.accountToolBlockReason(target)
			login, session, watch := a.Account.loginGeneration, a.Account.Desktop.OutgoingID, a.Account.Desktop.OutgoingWatch
			it.run = func() {
				// A stale click must not open a new session after logout,
				// disconnection, or a change to the selected device.
				if login == a.Account.loginGeneration && session == a.Account.Desktop.OutgoingID && watch == a.Account.Desktop.OutgoingWatch {
					a.openAccountTool(target, deviceToolName(id), label)
				}
			}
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

func (a *App) moreToolsDialog() {
	c := ui.Current()
	ui.Show(func() bool {
		revision()
		return a.Nav == navDevice && a.moreToolsOpen
	}, func() {
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(show, _ bool) {
			if !show {
				a.closeMoreTools()
				Refresh()
			}
		})
		ui.DialogBase(open, func(back, panel ui.Element) {
			back.Style(s.Background(s.RGBA(0, 0, 0, .32)))
			panel.Label("更多工具").Style(s.Width(func() float32 { return min(496, max(1, c.Size().Get().Width-32)) }),
				s.Height(func() float32 { return min(600, max(1, c.Size().Get().Height-32)) }),
				s.Radius(8), s.Overflow(s.Clip), s.Background(colWhite),
				s.Shadow(s.BoxShadow{Y: 14, Blur: 32, Color: s.RGBA(0, 0, 0, .23)}))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(71), s.NoShrink(true), s.Padding(0, 24, 0, 24), s.Gap(8), s.Align(s.Center), s.BorderColor(colLine), s.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Text("更多工具").Style(s.FontSize(19), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
					ui.Spacer()
					appSection(func() {
						if !a.editingToolOrder {
							deviceDialogButton("调整顺序", 80, 28, false, a.startToolOrderEdit)
						} else {
							ui.Text("调整底部工具栏顺序").Style(s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true))
						}
					})

				})
				ui.ScrollView().Key("tool-list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(16, 24), s.Gap(4), s.Align(s.Stretch)).Children(func() {
						appSection(func() {
							order := a.deviceToolsOrder()
							if a.editingToolOrder {
								order = a.draftToolOrder
							}
							for i, id := range order {
								a.deviceToolRow(id, true, i, len(order))
							}
							if !a.editingToolOrder {
								for _, id := range devicePowerTools {
									a.deviceToolRow(id, false, 0, 0)
								}
							}
						})

					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Height(79), s.NoShrink(true), s.Padding(0, 24, 0, 24), s.Gap(8), s.Align(s.Center), s.Background(colPage), s.BorderColor(colLine), s.BorderWidth(1, 0, 0, 0)).Children(func() {
					ui.Spacer()
					appSection(func() {
						if a.editingToolOrder {
							deviceDialogButton("取消", 88, 32, false, func() { a.endToolOrderEdit(false) })
							deviceDialogButton("保存顺序", 112, 32, true, func() { a.endToolOrderEdit(true) })
						} else {
							deviceDialogButton("关闭更多工具", min(220, max(64, c.Size().Get().Width-96)), 32, false, a.closeMoreTools)
						}
					})

				})
			})
		})
	})
}

func deviceDialogButton(label string, w, h float32, primary bool, run func()) {
	bg, fg, border := colWhite, colTxt, colLine
	if primary {
		bg, fg, border = colBlueD, colWhite, colBlueD
	}
	b := ui.ButtonBase().Style(s.Width(w), s.Height(h), s.NoShrink(true), s.Radius(4), s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Align(s.Center), s.Justify(s.Center)).Label(label).OnClick(action(run))
	if !primary {
		b.Style(s.Hover(s.Background(colField)), s.Focused(s.Background(colField)))
	}
	text := label
	if text == "关闭更多工具" {
		text = "关闭"
	}
	b.Children(func() { ui.Text(text).Style(s.FontSize(13), s.TextColor(fg)).PassThrough(true) })
}

func (a *App) deviceToolRow(id deviceToolID, pinned bool, i, total int) {
	it, reason := a.availableDeviceTool(id)
	if a.editingToolOrder {
		ui.Row().Key(id).Style(s.Width(s.Fill), s.Height(56), s.NoShrink(true), s.Padding(0, 16, 0, 16), s.Gap(12), s.Align(s.Center), s.Radius(4), s.Background(colSide), s.BorderWidth(1), s.BorderColor(colLine)).Children(func() {
			chromeIcon(it.icon, 27, colTxt)
			ui.Text(it.label).Style(s.FontSize(14), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
			ui.Spacer()
			var up, down func()
			if i > 0 {
				up = func() { a.moveDeviceTool(id, -1) }
			}
			if i+1 < total {
				down = func() { a.moveDeviceTool(id, 1) }
			}
			iconButton("上移"+it.label, iconChevronUp, 34, 32, 18, false, up)
			iconButton("下移"+it.label, iconChevronDown, 34, 32, 18, false, down)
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
	row := ui.ButtonBase().Key(id).Style(s.Width(s.Fill), s.Height(56), s.NoShrink(true), s.Radius(4), s.BorderWidth(1), s.BorderColor(colLine), s.Background(bg)).Label(it.label)
	if it.run != nil {
		row.OnClick(action(func() { a.closeMoreTools(); it.run() }))
		highlight := s.Of(s.Background(colBluePale), s.BorderColor(colBlue))
		row.Style(s.Hover(highlight), s.Focused(highlight))
	} else {
		// Disabled elements suppress tooltips. Render the reason as readable text instead.
		row.Disabled(true).DimDisabled(false).Description(reason)
	}
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 16, 0, 16), s.Gap(15), s.Align(s.Center)).PassThrough(true).Children(func() {
			chromeIcon(it.icon, 28, fg)
			if it.run == nil {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Align(s.Start)).PassThrough(true).Children(func() {
					ui.Text(it.label).Style(s.FontSize(14), s.TextColor(fg), s.SingleLine(true)).PassThrough(true)
					ui.Text(reason).Style(s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true)).PassThrough(true)
				})
				return
			}
			ui.Text(it.label).Style(s.FontSize(14), s.TextColor(fg)).PassThrough(true)
			ui.Spacer()
			chromeIcon(deviceToolChevron, 16, fg)
		})
	})
}
