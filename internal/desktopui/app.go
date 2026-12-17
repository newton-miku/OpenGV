package desktopui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

var (
	colBG       = ui.RGB(0xF2, 0xF7, 0xFA)
	colSide     = ui.RGB(0xED, 0xF2, 0xF5)
	colPage     = ui.RGB(0xF6, 0xF9, 0xFB)
	colLine     = ui.RGB(0xE2, 0xE5, 0xE8)
	colTxt      = ui.RGB(0x1F, 0x23, 0x29)
	colTxt2     = ui.RGB(0x6F, 0x76, 0x80)
	colTxt3     = ui.RGB(0x9D, 0xA5, 0xAF)
	colBlue     = ui.RGB(0x37, 0x86, 0xF7)
	colBlueD    = ui.RGB(0x35, 0x7F, 0xF5)
	colBluePale = ui.RGB(0xEA, 0xF2, 0xFF)
	colField    = ui.RGB(0xF5, 0xF7, 0xF9)
	colSel      = ui.RGB(0xE2, 0xE8, 0xEC)
	colGreen    = ui.RGB(0x27, 0xC8, 0x8B)
	colWhite    = ui.RGB(0xFF, 0xFF, 0xFF)
	colHero1    = ui.RGB(0x00, 0x55, 0x6C)
	colHero2    = ui.RGB(0x16, 0xB7, 0xC5)
)

type Device struct {
	ID      string
	Name    string
	Addr    string
	Res     string
	Kind    string
	Local   bool
	Preview ui.ImageSource
}

type FileRow struct {
	Name string
	Dir  bool
	Size string
}

type Files struct {
	LocalDir  string
	RemoteDir string
	Local     []FileRow
	Remote    []FileRow
	Msg       string
	SelL      int
	SelR      int
}

type Settings struct {
	Quality              int
	QualityKbps          int32 // Nonzero only for an explicitly saved stream preference.
	Fps                  int
	Shortcuts            shortcut.Bindings
	KeyEcho              bool
	StillPacing          bool
	PreferHardwareDecode bool
	Privacy              bool
	Auto                 bool
	Password             string
	RemoteBoot           bool
	PreventSleep         bool
	DragTransfer         bool
	ClipboardRecognition bool
	LockClient           bool
	Proxy                string
}

// Exported nav constants for initial navigation from cmd packages.
const (
	NavDevices    = navDevices
	NavAccount    = navAccount
	NavAssistance = navRemote // navigate directly to 开始协助 on protocol launch
)

const (
	settingsKeyboardTab = 3
)

const (
	navRemote = iota
	navFiles
	navDevices
	navSettings
	navAbout
	navManual
	navAccount
	navDevice = 10
)

// WindowControls connects custom title-bar controls to the containing window.
type WindowControls struct {
	Minimize       func()
	ToggleMaximize func()
	Close          func()
	IsMaximized    func() bool
}

type App struct {
	FirstUseGuide
	Nav               int
	SettingsTab       int
	Devs              []Device
	Self              Device
	Addr              string
	AccessPassword    string
	ConnectStatus     string
	DiscoveryStatus   string
	selected          Device
	selectedAccountID string
	Fs                Files
	Settings          Settings
	About             string
	Version           string
	Updates           SoftwareUpdates
	Window            WindowControls
	OnQuit            func() // explicit application exit, independent of close-to-tray
	Account           AccountPage
	Inbox             AnnouncementInbox

	RemoteAssistEnabled bool
	RemoteAssistCode    string
	RemotePartnerID     string
	partnerPassword     string
	RemoteVerification  string
	AssistRecent        []string
	AssistDemo          bool
	assistCodeVisible   bool
	assistStatus        string
	assistReceiver      AssistanceStatus
	accountAssistance   AssistanceStatus
	webAssistance       AssistanceStatus
	WebInvite           WebInviteStatus
	// OnCreateWebInvite is the manual share action: create and copy, or copy the unclaimed link again.
	OnCreateWebInvite func()
	assistBusy        bool
	assistConsentOpen bool
	assistExpanded    bool
	assistEnding      bool
	OnSetAssistance   func(bool)
	OnWindowConsent   func(pending bool)

	devicesCollapsed, assistCollapsed   bool
	accountDevicesCollapsed             bool
	mainMenuOpen, mainMenuDismissed     bool
	deviceMenuOpen, deviceMenuDismissed bool
	deviceInfoOpen                      bool
	sessionsOpen                        bool
	sessionsError                       string
	openStatus                          detailSessionKey
	moreToolsOpen, editingToolOrder     bool
	toolOrder, draftToolOrder           []deviceToolID

	LANSessionWindows   func() []LANSessionWindow
	HasControlSession   func(addr string) bool
	OnShowSession       func(addr string) error
	OnDisconnectSession func(addr string) error
	OnConnect           func(addr, password string) error
	OnWatch             func(addr, password string) error
	OnNav               func(nav int)
	OnFiles             func(addr string)
	OnFilesWithPassword func(addr, password string)
	OnTool              func(addr, tool string) error
	OnAccountTool       func(id, tool string) error
	OnWakeDevice        func(ip, mac string) error
	wakeRequest         *wakeRequest

	OnFilesUpLocal   func()
	OnFilesUpRemote  func()
	OnFilesUpload    func()
	OnFilesDownload  func()
	OnFilesSelLocal  func(i int)
	OnFilesSelRemote func(i int)
	OnSettingsChange func()

	// These callbacks save or clear the quality requested on future control sessions.
	// Neither callback runs while preferences are being loaded or displayed.
	OnStreamQuality          func(kbps, fps int32) error
	OnFollowHostQuality      func() error
	StreamQualityUnavailable bool // A read failure is not an empty (automatic) preference.
	streamDraft              streamQualityDraft
	streamLegacy             *streamQualityBaseline

	OnKeyboardPreferences   func(shortcuts shortcut.Bindings, keyEcho bool) error
	KeyboardPreferenceError string // Host read failure: do not overwrite unreadable preferences.
	keyboardSaveError       string
	keyEditor               keyboardEditDraft

	// The host resolves effective local media preferences from defaults, overrides or storage
	// and locks only the preference it overrides. Callbacks run on explicit input.
	OnMediaPreferences    func(still, hardware bool) error
	MediaStillLocked      bool
	MediaDecodeLocked     bool
	MediaNote             string
	mediaPreferenceError  string
	DisplayCheck          string
	OnCheckDisplays       func()
	OnOpenDisplaySettings func()

	// Partner password mode selection dialog
	partnerPasswordMode   string // "", "code", or "ask"
	showPartnerModeDialog bool
}

func (a *App) HasInboundSession() bool { return a.outboundBlocked() }

// ShowSettings opens the settings page, the way the tray's 远控选项 item does.
func (a *App) ShowSettings() { a.setNav(navSettings) }

// HideSensitiveDisplays runs on the UI thread. Leave the active receivers
// and their actual passwords alone so the user can reveal them again.
func (a *App) HideSensitiveDisplays() {
	a.hideAssistanceSecrets()
	a.Account.Desktop.idShowTemporary = false
}

func (a *App) setNav(n int) {
	if a.keyEditor.open {
		a.closeKeyboardEdit()
	}
	a.firstUseNavChanged(n)
	a.partnerPassword = ""
	a.HideSensitiveDisplays()
	a.Account.Desktop.idNewPermanent = ""
	a.Nav = n
	a.Inbox.close()
	a.closeSessionSwitcher()
	a.assistExpanded = false
	a.deviceMenuOpen = false
	a.deviceInfoOpen = false
	a.openStatus = detailSessionKey{}
	a.wakeRequest = nil
	a.closeMoreTools()
	a.mainMenuOpen = false
	if a.OnNav != nil {
		a.OnNav(n)
	}
}

// SetDiscoveredDevices refreshes the roster on the UI thread without changing
// the active connection address or replacing a selected device by list index.
func (a *App) SetDiscoveredDevices(devices []Device) {
	a.Devs = devices
	if d, ok := a.deviceAt(a.selected.Addr); ok {
		a.selected = d
	}
}

// A hostname can be shared by multiple computers. Only an explicit local
// marker or the known local endpoint identifies this LAN row as our own.
func (a *App) isLocalLANDevice(d Device) bool {
	return d.Local || (a.Self.Addr != "" && d.Addr == a.Self.Addr)
}

func (a *App) deviceAt(addr string) (Device, bool) {
	for _, d := range a.Devs {
		if addr != "" && d.Addr == addr {
			return d, true
		}
	}
	return Device{}, false
}

func (a *App) setConnectAddress(addr string) {
	if strings.TrimSpace(a.Addr) != strings.TrimSpace(addr) {
		a.AccessPassword = ""
		a.ConnectStatus = ""
	}
	a.Addr = addr
}

func (a *App) SelectDevice(addr string) bool {
	d, ok := a.deviceAt(addr)
	if !ok {
		return false
	}
	a.selected = d
	a.selectedAccountID = ""
	a.setConnectAddress(addr)
	a.setNav(navDevice)
	return true
}

func (a *App) accountDevice(id string) (AccountDevice, bool) {
	for _, d := range a.Account.Devices {
		if id != "" && d.ID == id {
			return d, true
		}
	}
	return AccountDevice{}, false
}

// SelectAccountDevice opens the same UU-style detail page used by LAN devices.
// Starting a session is an explicit action inside that page, not a row click.
func (a *App) SelectAccountDevice(id string) bool {
	d, ok := a.accountDevice(id)
	if !ok {
		return false
	}
	a.selectedAccountID = d.ID
	a.selected = Device{ID: d.ID, Name: d.Name}
	a.setConnectAddress("")
	a.setNav(navDevice)
	return true
}

func (a *App) hasControlSession(addr string) bool {
	return addr != "" && a.HasControlSession != nil && a.HasControlSession(addr)
}

func (a *App) showSession(addr string) {
	if a.blockOutboundAction() {
		return
	}
	if a.OnShowSession != nil {
		if err := a.OnShowSession(addr); err != nil {
			a.ConnectStatus = "显示会话失败：" + err.Error()
		} else {
			a.ConnectStatus = ""
		}
	}
}

func (a *App) disconnectSession(addr string) {
	if a.OnDisconnectSession != nil {
		if err := a.OnDisconnectSession(addr); err != nil {
			a.ConnectStatus = "断开会话失败：" + err.Error()
		} else {
			a.ConnectStatus = ""
		}
	}
}

func (a *App) enterDesktop() {
	if a.blockOutboundAction() {
		return
	}
	if a.Nav == navDevice && a.selectedAccountID != "" {
		if action := a.accountDetailAction(a.selectedAccountID); action.run != nil {
			action.run()
		}
		return
	}
	if a.Nav == navDevice && a.hasControlSession(a.selected.Addr) {
		a.showSession(a.selected.Addr)
		return
	}
	if a.Nav == navDevice {
		if _, ok := a.deviceAt(a.selected.Addr); !ok {
			a.ConnectStatus = "局域网暂未发现此设备，可在下方手动连接"
			return
		}
		a.setConnectAddress(a.selected.Addr)
	}
	a.connect()
}

func (a *App) View(c *ui.Context) {
	a.mainMenuDismissed = false
	a.deviceMenuDismissed = false
	if a.assistExpanded && a.outboundBlocked() {
		ui.Column(c).Fill().AlignItems(ui.Stretch).Background(colSide).Children(func() {
			a.titleBar(c.Key("overview-title"), true)
			a.assistanceOverview(c.Key("assistance-overview"))
		})
	} else {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Background(colBG).Children(func() {
			a.sidebar(c)
			a.content(c)
		})
	}
	a.sessionSwitcher(c.Key("session-switcher"))
	a.deviceInformationDialog(c.Key("device-information-dialog"))
	a.moreToolsDialog(c.Key("device-tools-dialog"))
	a.deviceWakeDialog(c.Key("device-wake-dialog"))
	a.keyboardEditDialog(c.Key("keyboard-edit-dialog"))
	a.assistanceConsent(c.Key("assistance-consent"))
}

func space(c *ui.Context, h float32) {
	ui.Row(c).FillWidth().Height(h).Shrink(0)
}

func mainBrand(c *ui.Context) {
	ui.Row(c).Width(240).Height(48).Shrink(0).PaddingX(16).AlignItems(ui.Center).Gap(9).DragWindow().Children(func() {
		brandMark(c, 22)
		ui.Text(c, "OpenGV 远程").FontSize(13).TextColor(colTxt).NoWrap()
	})
}

func (a *App) sidebar(c *ui.Context) {
	ui.Column(c).Width(240).Shrink(0).FillHeight().AlignItems(ui.Stretch).Background(colSide).Children(func() {
		mainBrand(c)
		a.assistanceSidebar(c.Key("assistance-sidebar"))
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if a.Account.Configured && a.Account.Username != "" {
				a.sidebarGroup(c, "我的设备", iconDeviceGroup, &a.accountDevicesCollapsed)
				if !a.accountDevicesCollapsed {
					if !slices.ContainsFunc(a.Account.Devices, func(d AccountDevice) bool { return !d.Current }) {
						ui.Row(c).FillWidth().Height(27).Shrink(0).PaddingX(17).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "暂无其他设备").FontSize(12).TextColor(colTxt2)
						})
					}
					for _, d := range a.Account.Devices {
						if d.Current {
							continue
						}
						link := a.renderedAccountLink(d)
						sidebarItem(c.Key("account-device-"+d.ID), d.Name, a.Nav == navDevice && a.selectedAccountID == d.ID, func() {
							a.SelectAccountDevice(d.ID)
						}, func() {
							dot := colTxt3
							if d.Online || link != deviceLinkNone {
								dot = colGreen
							}
							ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(dot)
							deviceIcon(c, 20)
						}, link)
					}
				}
			}
			a.sidebarGroup(c, "局域网设备", iconDeviceGroup, &a.devicesCollapsed)
			if !a.devicesCollapsed {
				for _, d := range a.Devs {
					if a.isLocalLANDevice(d) {
						continue
					}
					selected := a.selectedAccountID == "" && (a.Nav == navDevice || a.Nav == navFiles) && d.Addr == a.selected.Addr
					link := deviceLinkNone
					if a.hasControlSession(d.Addr) {
						link = deviceLinkControl
					}
					sidebarItem(c.Key(d.Addr), d.Name, selected, func() { a.SelectDevice(d.Addr) }, func() {
						ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(colGreen)
						deviceIcon(c, 20)
					}, link)
				}
			}
			sidebarItem(c.Key("all-devices"), "全部设备", a.Nav == navDevices, func() { a.setNav(navDevices) }, func() {
				ui.Box(c).Width(6).Shrink(0)
				ui.Image(c, iconDevices).Size(20, 20).Shrink(0).PassThrough()
			})
			space(c, 8)
			a.sidebarGroup(c, "远程协助", iconAssist, &a.assistCollapsed)
			if !a.assistCollapsed {
				sidebarItem(c.Key("start-assist"), "开始协助", a.Nav == navRemote, func() { a.setNav(navRemote) }, func() {
					ui.Box(c).Width(6).Shrink(0)
					ui.Box(c).Size(20, 20).Shrink(0).Radius(4).Background(colBlue).Center().Children(func() {
						chromeIcon(c, iconAssist, 17, colWhite)
					})
				})
			}
		})
		ui.Box(c).Height(1).Shrink(0).FillWidth().Background(colLine)
		space(c, 8)
		sidebarItem(c.Key("settings"), "设置", a.Nav == navSettings, func() { a.setNav(navSettings) }, func() {
			chromeIcon(c, iconSettings, 19, colTxt)
		})
		space(c, 8)
	})
}

func (a *App) sidebarGroup(c *ui.Context, label string, icon *ui.SVG, collapsed *bool) {
	ui.ButtonBase(c).FillWidth().Height(43).Shrink(0).Label(label).
		OnClick(func() { *collapsed = !*collapsed }).Children(func() {
		ui.Row(c).Fill().PaddingX(17).Gap(9).AlignItems(ui.Center).Children(func() {
			chromeIcon(c, icon, 19, colTxt)
			ui.Text(c, label).FontSize(14).TextColor(colTxt).NoWrap().PassThrough()
			ui.Spacer(c)
			caret := iconChevronUp
			if *collapsed {
				caret = iconChevronDown
			}
			chromeIcon(c, caret, 14, colTxt2)
		})
	})
}

func sidebarItem(c *ui.Context, label string, selected bool, action, icon func(), links ...deviceLink) {
	link := deviceLinkNone
	if len(links) != 0 {
		link = links[0]
	}
	ui.Row(c).FillWidth().Height(40).Shrink(0).Padding(2, 4).Children(func() {
		btn := ui.ButtonBase(c).Fill().Radius(5).Label(label).OnClick(action)
		if link != deviceLinkNone {
			btn.Description(link.description())
		}
		if selected || btn.Hovered() {
			btn = btn.Background(colSel)
		}
		btn.Children(func() {
			u := ui.Row(c).Fill().AlignItems(ui.Center)
			u.Children(func() {
				bar := ui.Box(c).Width(4).Height(16).Radius(2).Shrink(0)
				if selected {
					bar.Background(colBlueD)
				}
				ui.Row(c).Grow(1).MinWidth(0).PaddingX(10).Gap(10).AlignItems(ui.Center).Children(func() {
					icon()
					ui.Text(c, label).FontSize(13).TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine().PassThrough()
					if link != deviceLinkNone {
						ui.Spacer(c)
						ui.Row(c).Size(26, 16).Shrink(0).Radius(4).Border(1, colBlueD).Center().Gap(2).PassThrough().Children(func() {
							chromeIcon(c, link.icon(), 12, colBlueD)
							ui.Text(c, "1").FontSize(10).TextColor(colBlueD).PassThrough()
						})
					}
				})
			})
		})
	})
}

func iconButton(c *ui.Context, label string, icon *ui.SVG, width, height, size float32, selected bool, action func()) ui.Element {
	btn := ui.ButtonBase(c).Size(width, height).Shrink(0).Radius(5).Label(label).Tooltip(label)
	color := colTxt
	if action == nil {
		btn = btn.Disabled(true)
		color = colTxt2
	} else {
		btn = btn.OnClick(action)
		if btn.Hovered() || selected {
			btn = btn.Background(colSel)
		}
	}
	btn.Children(func() { chromeIcon(c, icon, size, color) })
	return btn
}

func (a *App) titleBar(c *ui.Context, showBrand bool) {
	var anchor, inboxAnchor ui.Element
	ui.Row(c).FillWidth().Height(48).Shrink(0).AlignItems(ui.Center).Children(func() {
		if showBrand {
			mainBrand(c.Key("brand"))
		}
		ui.Box(c).Grow(1).MinWidth(0).FillHeight().DragWindow()
		iconButton(c.Key("windows"), "会话窗口", iconWindows, 48, 36, 20, a.sessionsOpen, a.openSessionSwitcher)
		inboxAnchor = a.announcementButton(c.Key("notifications"))
		iconButton(c.Key("account"), "账户", iconAccount, 48, 36, 20, a.Nav == navAccount, func() { a.setNav(navAccount) })
		anchor = iconButton(c.Key("main-menu"), "主菜单", iconMenu, 48, 36, 20, a.mainMenuOpen, func() {
			if !a.mainMenuDismissed {
				a.Inbox.close()
				a.mainMenuOpen = !a.mainMenuOpen
			}
		})
		ui.Box(c).Width(1).Height(20).Shrink(0).Background(colLine)
		windowButton(c.Key("minimize"), "最小化", iconMin, a.Window.Minimize, false)
		windowButton(c.Key("close"), "关闭", iconClose, a.Window.Close, true)
	})
	a.announcementPopup(c.Key("announcement-popup"), inboxAnchor)
	actions := []appMenuAction{
		{"设置", iconSettings, func() { a.setNav(navSettings) }},
		{"关于", iconInfo, func() { a.setNav(navAbout) }},
	}
	if u := &a.Updates; u.OnCheck != nil {
		label := "检查更新"
		switch {
		case u.OnRestart != nil:
			label = "更新已就绪"
		case u.Busy:
			label = "查看更新进度"
		case u.OnDownload != nil:
			label = "发现新版本"
		}
		actions = append(actions, appMenuAction{label, iconRefresh, func() {
			a.setNav(navAbout)
			if !u.Busy && u.OnDownload == nil && u.OnRestart == nil {
				u.OnCheck()
			}
		}})
	}
	if a.OnQuit != nil {
		actions = append(actions, appMenuAction{"退出 OpenGV", iconDisconnect, a.OnQuit})
	}
	a.mainMenuDismissed = appPopup(c.Key("main-popup"), anchor, &a.mainMenuOpen, 148, actions)
}

func windowButton(c *ui.Context, label string, icon *ui.SVG, action func(), closeButton bool) {
	btn := ui.ButtonBase(c).Size(44, 48).Shrink(0).Label(label).Tooltip(label).Disabled(action == nil).OnClick(action)
	color := colTxt
	if btn.Hovered() && closeButton && action != nil {
		btn = btn.Background(ui.RGB(0xE8, 0x11, 0x23))
		color = colWhite
	} else if (btn.Hovered() || btn.Focused()) && action != nil {
		btn = btn.Background(colSel)
	}
	btn.Children(func() { chromeIcon(c, icon, 14, color) })
}

// appPopup is anchored to a real button and dismisses on outside click or Escape.
type appMenuAction struct {
	label string
	icon  *ui.SVG
	run   func()
}

func appPopup(c *ui.Context, anchor ui.Element, open *bool, width float32, actions []appMenuAction) bool {
	p := ui.PopoverBase(c, anchor, open, func(p ui.Element) {
		p.Width(width).Height(12+34*float32(len(actions))).Radius(8).Border(1, colLine).
			Background(colWhite).Shadow(0, 6, 20, -6, colMenuShade).Children(func() {
			ui.Column(c).Fill().Padding(6).AlignItems(ui.Stretch).Children(func() {
				for _, action := range actions {
					row := ui.ButtonBase(c.Key(action.label)).FillWidth().Height(34).Radius(5).
						Label(action.label).Disabled(action.run == nil).DimDisabled(false)
					fg := colTxt
					if action.run == nil {
						fg = colTxt3
					} else {
						row.OnClick(func() { *open = false; action.run() })
						if row.Hovered() {
							row.Background(colField)
						}
					}
					row.Children(func() {
						ui.Row(c).Fill().PaddingX(9).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
							chromeIcon(c, action.icon, 16, fg)
							ui.Text(c, action.label).FontSize(12).TextColor(fg).NoWrap().PassThrough()
						})
					})
				}
			})
		})
	})
	return p.Valid() && p.Dismissed()
}

func (a *App) content(c *ui.Context) {
	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(colSide).Children(func() {
		a.titleBar(c, false)
		a.assistanceIndicator(c.Key("assistance-indicator"))
		a.webInviteIndicator(c.Key("web-invite-indicator"))
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(24, 40, 20, 40).
			AlignItems(ui.Stretch).Background(colPage).Radius(8, 0, 0, 0).Border(1, colLine).Children(func() {
			switch a.Nav {
			case navFiles:
				a.filesPage(c)
			case navDevices:
				a.devicesPage(c)
			case navSettings:
				a.settingsPage(c)
			case navAbout:
				a.aboutPage(c)
			case navAccount:
				a.accountPage(c)
			default:
				if a.Nav == navManual {
					a.manualConnectionPage(c)
				} else {
					ui.Scroll(c.Key("remote-content")).Grow(1).MinHeight(0).FillWidth().Children(func() { a.remotePage(c) })
					if a.Nav == navDevice {
						if a.selectedAccountID != "" {
							if v := &a.Account.Desktop; v.Outgoing != "" && (v.OutgoingTargetID == "" || v.OutgoingTargetID == a.selectedAccountID) {
								space(c, 4)
								ui.Text(c, v.Outgoing).FontSize(12).TextColor(colTxt2).FillWidth()
							}
						} else if !a.hasControlSession(a.selected.Addr) {
							space(c, 12)
							a.connectionForm(c.Key("connection-footer"))
						} else if a.ConnectStatus != "" {
							space(c, 4)
							ui.Text(c, a.ConnectStatus).FontSize(10).TextColor(colTxt2).SingleLine()
						}
					}
				}
			}
		})
	})
}

func pill(c *ui.Context, dot ui.Color, label string) {
	ui.Row(c).Height(20).PaddingX(10).Gap(6).AlignItems(ui.Center).
		Background(colField).Radius(10).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(dot)
		ui.Text(c, label).FontSize(9).TextColor(colTxt2).NoWrap()
	})
}

func primaryButton(c *ui.Context, label string, w float32, onClick func()) ui.Element {
	return ui.Box(c).Width(w).Height(32).Radius(6).Background(colBlueD).Center().
		OnClick(onClick).Children(func() {
		ui.Text(c, label).FontSize(10).Bold().TextColor(colWhite).NoWrap()
	})
}

func secondaryButton(c *ui.Context, label string, w float32, onClick func()) ui.Element {
	return ui.Box(c).Width(w).Height(32).Radius(6).Background(colField).Border(1, colLine).
		Center().OnClick(onClick).Children(func() {
		ui.Text(c, label).FontSize(10).TextColor(colTxt).NoWrap()
	})
}

func pageHeader(c *ui.Context, title, subtitle string) {
	ui.Text(c, title).FontSize(22).Bold().TextColor(colTxt)
	space(c, 4)
	ui.Text(c, subtitle).FontSize(10).TextColor(colTxt2)
}

func (a *App) remotePage(c *ui.Context) {
	if a.Nav == navRemote {
		a.assistancePage(c)
		return
	}
	a.deviceDetailPage(c)
}

func assistCard(c *ui.Context, children func()) {
	ui.Column(c).FillWidth().AlignItems(ui.Stretch).Background(colWhite).Radius(8).Border(1, colLine).Children(children)
}

func switchControl(c *ui.Context, label string, on bool, action func()) {
	styleSettingsSwitch(c, ui.ButtonBase(c).Label(label).Disabled(action == nil).OnClick(action), on)
}

func styleSettingsSwitch(c *ui.Context, sw ui.Element, on bool) {
	track := colTxt3
	align := ui.Start
	if on {
		track = colBlueD
		align = ui.End
	}
	sw.Size(42, 22).Padding(3).AlignItems(ui.Center).Justify(align).Radius(11).
		Background(track).Children(func() { ui.Box(c).Size(16, 16).Radius(8).Background(colWhite).PassThrough() })
}

// deviceInfoCard mirrors the UU-style detail sheet: identity, resolution and
// the exact address used for manual LAN/IP fallback connections.
func (a *App) deviceInfoCard(c *ui.Context, d Device) {
	var rows [][2]string
	if d.ID != "" {
		rows = append(rows, [2]string{"设备 ID", formatAssistID(d.ID)})
	}
	if d.Res != "" {
		rows = append(rows, [2]string{"分辨率", d.Res})
	}
	if d.Addr != "" {
		rows = append(rows, [2]string{"IP 地址", d.Addr})
	}
	if len(rows) == 0 {
		return
	}
	assistCard(c, func() {
		ui.Column(c).FillWidth().Padding(16, 18).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "设备信息").FontSize(13).Bold().TextColor(colTxt)
			settingsDivider(c)
			for _, r := range rows {
				ui.Row(c).FillWidth().Height(24).Shrink(0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, r[0]).FontSize(11).TextColor(colTxt2)
					ui.Spacer(c)
					ui.Text(c, r[1]).FontSize(11).TextColor(colTxt).SingleLine()
				})
			}
		})
	})
}

func (a *App) deviceDetailPage(c *ui.Context) {
	d := a.selected
	account, accountSelected := a.accountDevice(a.selectedAccountID)
	if accountSelected {
		d = Device{ID: account.ID, Name: account.Name}
	}
	connected := a.hasControlSession(d.Addr)
	watching := false
	title, badge, dot := d.Name, "未发现", colTxt3
	if accountSelected {
		link := a.renderedAccountLink(account)
		connected, watching = link == deviceLinkControl, link == deviceLinkWatch
		if preview := a.Account.Desktop.DirectoryPreview; link != deviceLinkNone && preview != nil {
			d.Preview = preview(account.ID)
		}
		badge = "离线"
		if account.Current {
			badge = "本机"
		} else if account.Online || connected || watching {
			badge, dot = "在线", colGreen
		}
	} else if _, online := a.deviceAt(d.Addr); online || connected {
		badge, dot = "在线", colGreen
	}
	var info ui.Element
	ui.Row(c).FillWidth().Height(32).Shrink(0).AlignItems(ui.Center).Gap(9).Children(func() {
		ui.Row(c).Height(24).Radius(12).PaddingX(10).Gap(5).AlignItems(ui.Center).Background(ui.RGB(0x20, 0x20, 0x20)).Children(func() {
			ui.Box(c).Size(7, 7).Radius(4).Background(dot)
			ui.Text(c, badge).FontSize(11).TextColor(colWhite).NoWrap()
		})
		ui.Text(c, title).FontSize(24).Bold().TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine()
		info = iconButton(c.Key("device-options"), "设备选项", iconDots, 26, 28, 19, a.deviceMenuOpen, a.toggleDeviceMenu)
	})
	space(c, 16)
	if connected || watching {
		link := deviceLinkControl
		if watching {
			link = deviceLinkWatch
		}
		a.deviceStatusStrip(c.Key("session-status"), d, detailSessionKey{accountID: a.selectedAccountID, addr: d.Addr, link: link})
		space(c, 16)
	} else {
		a.openStatus = detailSessionKey{}
	}
	primary := a.detailPrimaryAction(d, connected)
	a.FirstUseDeviceTip(c.Key("first-device-tip"))
	sessionStatus := ""
	if connected {
		sessionStatus = "已建立远程连接"
	} else if watching {
		sessionStatus = "已建立观看连接"
	}
	a.desktopCard(c.Key("desktop-card"), d, primary, sessionStatus)
	a.deviceToolbar(c)
	if accountSelected && (connected || watching) && a.Account.Desktop.ShowError != "" {
		space(c, 8)
		ui.Text(c.Key("show-window-error"), a.Account.Desktop.ShowError).FillWidth().MinWidth(0).FontSize(12).TextColor(colTxt2)
	}
	if reason := a.deviceToolsBlockReason(); reason != "" {
		space(c, 8)
		note := "工具不可用：" + reason
		if run, _ := a.wakeAction(); run != nil && accountSelected && !account.Online {
			note = "设备离线：远控工具不可用，可在「更多功能」尝试局域网唤醒。"
		}
		ui.Text(c.Key("device-tools-reason"), note).FillWidth().MinWidth(0).FontSize(12).TextColor(colTxt2)
	} else if accountSelected {
		space(c, 8)
		_, _, why := a.accountWatchAction(account.ID)
		note := "文件传输、终端和端口映射会直接打开对应工具窗口。"
		if why != "" {
			note = "观看模式：" + why + "。" + note
		}
		ui.Text(c.Key("account-tools-note"), note).FillWidth().MinWidth(0).FontSize(12).TextColor(colTxt2)
	}
	if a.deviceMenuOpen {
		actions := []appMenuAction{primary}
		if d.ID != "" || d.Addr != "" || d.Res != "" {
			actions = append(actions, appMenuAction{"设备信息", iconInfo, func() { a.deviceInfoOpen = true }})
		}
		if !accountSelected {
			actions = append(actions, appMenuAction{"连接选项", iconAssist, func() { a.setNav(navManual) }})
		}
		actions = append(actions, appMenuAction{"全部设备", iconDeviceGroup, func() { a.setNav(navDevices) }})
		a.deviceMenuDismissed = appPopup(c.Key("device-popup"), info, &a.deviceMenuOpen, 164, actions)
	}
	space(c, 16)
	ui.Text(c, "快速启动").FontSize(14).TextColor(colTxt)
	space(c, 8)
	const quickLaunchReason = "暂未支持快速启动"
	ui.ButtonBase(c.Key("quick-launch-add")).FillWidth().Height(144).Shrink(0).Radius(6).Border(1, colLine).BorderStyle(ui.BorderDashed).
		Background(colPage).Center().Label("添加快速启动").Disabled(true).DimDisabled(false).Description(quickLaunchReason).Children(func() {
		ui.Column(c).Center().Gap(6).PassThrough().Children(func() {
			ui.Box(c).Size(48, 48).Radius(24).Background(colSel).Center().Children(func() { chromeIcon(c, iconPlus, 23, colTxt2) })
			ui.Text(c, "添加").FontSize(13).TextColor(colTxt2).PassThrough()
			ui.Text(c, quickLaunchReason).FontSize(11).TextColor(colTxt2).PassThrough()
		})
	})
}

// deviceInformationDialog reads the currently selected identity, never a previously viewed address.
func (a *App) deviceInformationDialog(c *ui.Context) {
	if !a.deviceInfoOpen || a.Nav != navDevice {
		return
	}
	d := a.selected
	if a.selectedAccountID != "" {
		account, ok := a.accountDevice(a.selectedAccountID)
		if !ok {
			a.deviceInfoOpen = false
			return
		}
		d = Device{ID: account.ID, Name: account.Name}
	}
	width, height := c.Size()
	panel := ui.DialogBase(c, &a.deviceInfoOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label("设备信息").Size(min(392, max(1, width-32)), min(260, max(1, height-32))).Radius(8).Clip().Background(colWhite)
		ui.Column(c).Fill().Padding(16).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Scroll(c.Key("device-info-values")).FillWidth().MinHeight(0).Grow(1).Children(func() { a.deviceInfoCard(c, d) })
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				deviceDialogButton(c.Key("close"), "关闭", 80, 32, false, func() { a.deviceInfoOpen = false })
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		a.deviceInfoOpen = false
	}
}

// desktopCard blurs the background, not its text or hit target.
func (a *App) desktopCard(c *ui.Context, d Device, action appMenuAction, sessionStatus string) {
	label := action.label
	connected := sessionStatus != ""
	card := ui.ButtonBase(c).FillWidth().Height(240).Shrink(0).Radius(6, 6, 0, 0).Clip().
		Background(colHero1).Label(label).Disabled(action.run == nil).OnClick(action.run)
	if d.Preview == nil {
		card.Description("暂无桌面预览")
	} else if a.selectedAccountID != "" && a.selectedAccountID == d.ID && connected {
		card.Description("当前会话首帧预览")
	}
	if a.outboundBlocked() {
		card.Tooltip(outboundLockMessage)
	}
	var target float32
	if card.Hovered() {
		target = 1
	}
	glass := card.Animate("desktop-glass", target, 170*time.Millisecond)
	card.Children(func() {
		if d.Preview != nil {
			img := ui.Image(c, d.Preview).Absolute().Top(0).Left(0).Fill().Fit(ui.Cover).PassThrough()
			sigma := 4.1 * glass
			if connected {
				sigma += 1.8
			}
			if sigma > 0.1 {
				scale := 1 + sigma*0.012
				img.Scale(scale, scale).Blur(sigma)
			}
		} else {
			ui.Box(c).Absolute().Top(0).Left(0).Fill().Gradient(colHero1, colHero2, 130).PassThrough()
		}
		if connected {
			ui.Box(c).Absolute().Top(0).Left(0).Fill().Background(ui.RGBA(0, 0, 0, 0.46)).PassThrough()
		} else {
			ui.Box(c).Absolute().Top(0).Left(0).Fill().Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.56), 90).PassThrough()
		}
		if glass > 0.02 {
			ui.Box(c).Absolute().Top(0).Left(0).Fill().Radius(6, 6, 0, 0).
				Gradient(ui.RGBA(230, 247, 255, 0.22*glass), ui.RGBA(102, 163, 230, 0.04*glass), 120).
				Border(1, ui.RGBA(255, 255, 255, 0.46*glass)).PassThrough()
		}
		if connected {
			ui.Column(c).Absolute().Top(0).Left(0).Fill().Center().Gap(14).PassThrough().Children(func() {
				chromeIcon(c, action.icon, 58, ui.RGB(0xE9, 0xED, 0xF0))
				ui.Text(c, sessionStatus).FontSize(14).TextColor(colWhite).PassThrough()
				ui.Box(c).Size(124, 31).Radius(5).Background(colBlueD).Center().PassThrough().Children(func() {
					ui.Text(c, label).FontSize(13).TextColor(colWhite).PassThrough()
				})
			})
			return
		}
		if d.Preview == nil {
			ui.Column(c).Absolute().Top(0).Left(0).Fill().Center().Gap(8).PassThrough().Children(func() {
				chromeIcon(c, iconMonitor, 38, colWhite)
				ui.Text(c, "暂无桌面预览").FontSize(13).TextColor(colWhite).PassThrough()
			})
		}
		ui.Row(c).Absolute().Bottom(28).Left(0).FillWidth().Height(38).Center().PassThrough().Children(func() {
			cta := ui.Row(c).Height(38).PaddingX(15).Gap(12).AlignItems(ui.Center).Radius(19).PassThrough()
			if glass > 0.02 || card.Focused() {
				strength := max(glass, 0.28)
				cta = cta.Gradient(ui.RGBA(255, 255, 255, .28*strength), ui.RGBA(46, 74, 107, .48*strength), 90).
					Border(1, ui.RGBA(255, 255, 255, .73*strength)).Shadow(0, 3, 12, 0, ui.RGBA(0, 0, 0, .28*strength))
			}
			cta.Children(func() {
				ui.Text(c, label).FontSize(16).TextColor(colWhite).TextShadow(0, 1, 4, ui.RGBA(0, 0, 0, .72)).PassThrough()
				chromeIcon(c, iconArrow, 19, colWhite)
			})
		})
	})
}

// connectionForm stays visible while the device details scroll.
func (a *App) manualConnectionPage(c *ui.Context) {
	pageHeader(c, "手动连接", "输入被控端地址与访问密码，打开独立远控窗口")
	space(c, 16)
	assistCard(c, func() {
		ui.Column(c).FillWidth().Padding(18).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "连接到远程设备").FontSize(13).Bold().TextColor(colTxt)
			ui.Text(c, "输入对方的局域网地址（含端口），在「访问密码」处填入局域网验证码。连接后可在标题栏申请独立窗口。").FontSize(10).TextColor(colTxt2)
			settingsDivider(c)
			a.connectionForm(c.Key("connection-footer"))
		})
	})
}
func (a *App) connectionForm(c *ui.Context) {
	ui.Column(c).FillWidth().Shrink(0).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c).FillWidth().Height(34).Shrink(0).Gap(10).AlignItems(ui.Center).Children(func() {
			// Bind the edit to a draft so the change handler can compare the old and new target.
			addrDraft := a.Addr
			commitAddress := func() { a.setConnectAddress(addrDraft) }
			ui.TextInputBase(c, &addrDraft).Grow(2).Basis(0).MinWidth(0).Height(34).
				PaddingX(9).Radius(6).Background(colField).Border(1, colLine).
				Label("连接地址").Placeholder("地址或主机名").FontSize(11).TextColor(colTxt).
				OnChange(commitAddress).OnSubmit(func() {
				commitAddress()
				a.connect()
			})
			ui.TextInputBase(c, &a.AccessPassword).Grow(1).Basis(0).MinWidth(0).Height(34).
				PaddingX(9).Radius(6).Background(colField).Border(1, colLine).
				Label("访问密码").Placeholder("访问密码").Password().FontSize(11).TextColor(colTxt).OnSubmit(a.connect)
			bg, fg := colBlueD, colWhite
			if a.outboundBlocked() {
				bg, fg = colSel, colTxt3
			}
			ui.ButtonBase(c).Size(96, 34).Shrink(0).Radius(6).Background(bg).Center().
				Label("连接").Disabled(a.outboundBlocked()).OnClick(a.connect).Children(func() {
				ui.Text(c, "连接").FontSize(10).Bold().TextColor(fg).NoWrap().PassThrough()
			})
		})
		note := a.ConnectStatus
		if a.outboundBlocked() {
			note = outboundLockMessage
		}
		if note != "" {
			space(c, 4)
			ui.Text(c, note).FontSize(10).TextColor(colTxt2).SingleLine()
		}
	})
}

// deviceToolbar keeps the device-detail order and gives the icon-only button
// a tooltip and an accessible name without adding a visible label.
func (a *App) deviceToolbar(c *ui.Context) {
	ui.Row(c).FillWidth().Height(52).Shrink(0).Background(colWhite).Radius(0, 0, 6, 6).
		BorderWidth(0, 1, 1, 1).BorderColor(colLine).AlignItems(ui.Center).Children(func() {
		divider := func() { ui.Box(c).Size(1, 20).Shrink(0).Background(colLine).PassThrough() }
		for _, id := range a.deviceToolsOrder() {
			it, reason := a.availableDeviceTool(id)
			blocked := it.run == nil
			btn := ui.ButtonBase(c.Key(it.label)).Grow(1).Basis(0).MinWidth(0).Height(50).
				Label(it.label).Disabled(blocked).OnClick(it.run)
			fg := colTxt
			if blocked {
				fg = colTxt3
				btn.Description(reason)
			} else {
				btn.Tooltip(it.label)
				if btn.Hovered() {
					btn.Background(colField)
				}
			}
			btn.Children(func() {
				ui.Row(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(8).PaddingX(4).Children(func() {
					chromeIcon(c, it.icon, 19, fg)
					ui.Text(c, it.label).MinWidth(0).Shrink(1).SingleLine().FontSize(13).TextColor(fg).PassThrough()
				})
			})
			divider()
		}
		iconButton(c.Key("more-tools"), "更多功能", iconMore, 50, 50, 19,
			a.moreToolsOpen, func() {
				a.deviceMenuOpen = false
				a.moreToolsOpen = true
			})
	})
}

func (a *App) toggleDeviceMenu() {
	if !a.deviceMenuDismissed {
		a.deviceMenuOpen = !a.deviceMenuOpen
	}
}

func (a *App) openFiles() {
	if a.blockOutboundAction() {
		return
	}
	if a.Nav == navDevice {
		a.setConnectAddress(a.selected.Addr)
	}
	addr := strings.TrimSpace(a.Addr)
	if addr == "" {
		a.ConnectStatus = "请先输入对方地址"
		return
	}
	if a.OnFilesWithPassword != nil {
		a.OnFilesWithPassword(addr, a.AccessPassword)
		return
	}
	if a.OnFiles != nil {
		a.OnFiles(addr)
	}
	a.setNav(navFiles)
}

func (a *App) watchDevice() {
	if a.blockOutboundAction() {
		return
	}
	if a.Nav == navDevice {
		if _, ok := a.deviceAt(a.selected.Addr); !ok {
			a.ConnectStatus = "局域网暂未发现此设备，可在下方手动连接"
			return
		}
		a.setConnectAddress(a.selected.Addr)
	}
	addr := strings.TrimSpace(a.Addr)
	if addr == "" {
		a.ConnectStatus = "请先输入对方地址"
		return
	}
	if a.OnWatch == nil {
		a.ConnectStatus = "当前客户端尚未接入观看模式"
		return
	}
	if err := a.OnWatch(addr, a.AccessPassword); err != nil {
		a.ConnectStatus = "启动观看失败：" + err.Error()
		return
	}
	a.ConnectStatus = "已在独立窗口发起观看：" + addr
}

// openTool enters the selected device's desktop and asks it to open tool. The
// target resolution mirrors watchDevice: a LAN device uses its discovered
// address, an account device starts its own child with the tool attached.
func (a *App) openTool(tool string) {
	if a.blockOutboundAction() {
		return
	}
	label := deviceToolLabel(tool)
	if a.Nav == navDevice {
		if id := a.selectedAccountID; id != "" {
			a.openAccountTool(id, tool, label)
			return
		}
		if _, ok := a.deviceAt(a.selected.Addr); !ok {
			a.ConnectStatus = "局域网暂未发现此设备，可在下方手动连接"
			return
		}
		a.setConnectAddress(a.selected.Addr)
	}
	addr := strings.TrimSpace(a.Addr)
	if addr == "" {
		a.ConnectStatus = "请先输入对方地址"
		return
	}
	if a.hasControlSession(addr) {
		// The tool lives in the open window's control bar; a second child would
		// only duplicate the session.
		a.showSession(addr)
		if a.ConnectStatus == "" {
			a.ConnectStatus = SessionToolHint
		}
		return
	}
	if a.OnTool == nil {
		a.ConnectStatus = label + "尚未接入 OpenGV"
		return
	}
	err := a.OnTool(addr, tool)
	if errors.Is(err, ErrSessionActive) {
		a.ConnectStatus = SessionToolHint
		return
	}
	if err != nil {
		a.ConnectStatus = "打开" + label + "失败：" + err.Error()
		return
	}
	a.ConnectStatus = "已进入桌面并打开" + label
}

// openAccountTool starts an account device's desktop with tool attached. That
// child process belongs to the account controller, not the LAN registry.
func (a *App) openAccountTool(id, tool, label string) {
	if a.OnAccountTool == nil {
		a.ConnectStatus = label + "尚未接入 OpenGV"
		return
	}
	err := a.OnAccountTool(id, tool)
	if errors.Is(err, ErrSessionActive) {
		// The account session window already exists and owns the tool windows.
		a.ConnectStatus = SessionToolHint
		return
	}
	if err != nil {
		a.ConnectStatus = "打开" + label + "失败：" + err.Error()
		return
	}
	a.ConnectStatus = "已进入桌面并打开" + label
}

func (a *App) connect() {
	if a.blockOutboundAction() {
		return
	}
	addr := strings.TrimSpace(a.Addr)
	if addr == "" {
		a.ConnectStatus = "请先输入对方地址"
		return
	}
	if a.hasControlSession(addr) {
		a.showSession(addr)
		return
	}
	if a.OnConnect == nil {
		a.ConnectStatus = "会话启动器尚未就绪"
		return
	}
	if err := a.OnConnect(addr, a.AccessPassword); err != nil {
		a.ConnectStatus = "启动会话失败：" + err.Error()
		return
	}
	a.ConnectStatus = "已在独立窗口发起连接：" + addr
}

func deviceIcon(c *ui.Context, size float32) {
	ui.Box(c).Size(size, size).Shrink(0).Radius(size*.2).Gradient(colBlue, colBlueD, 90).Center().Children(func() {
		ui.Image(c, iconDeviceTile).Size(size*.82, size*.82).PassThrough()
	})
}

func deviceListRow(c *ui.Context, d Device, local bool, onClick func()) {
	body := func() {
		ui.Row(c).Fill().PaddingX(16).AlignItems(ui.Center).Gap(14).Children(func() {
			deviceIcon(c, 32)
			ui.Text(c, d.Name).FontSize(12).TextColor(colTxt).MinWidth(0).Shrink(1).SingleLine()
			if local {
				pill(c, colBlue, "本机")
			}
			ui.Spacer(c)
			if onClick != nil {
				chromeIcon(c, iconInfo, 20, colTxt)
				chromeIcon(c, iconChevronDown, 18, colTxt)
			}
		})
	}
	if onClick == nil {
		ui.Box(c).FillWidth().Height(62).Shrink(0).Radius(6).Background(colWhite).Border(1, colLine).Children(body)
		return
	}
	ui.ButtonBase(c).FillWidth().Height(62).Shrink(0).Radius(6).Background(colWhite).Border(1, colLine).Label(d.Name).OnClick(onClick).Children(body)
}

func deviceListHeading(c *ui.Context, label string) {
	ui.Row(c).FillWidth().Height(28).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
		chromeIcon(c, iconChevronDown, 18, colTxt)
		ui.Text(c, label).FontSize(14).TextColor(colTxt)
	})
	space(c, 8)
}

func (a *App) devicesPage(c *ui.Context) {
	ui.Text(c, "全部设备").FontSize(24).Bold().TextColor(colTxt)
	a.Account.profileNotice(c, profileLogin)
	space(c, 20)
	assistCard(c, func() {
		ui.Row(c).FillWidth().Height(82).PaddingX(22).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(28, 28).Radius(14).Background(colBlue).Center().Children(func() { ui.Text(c, "i").FontSize(16).Bold().TextColor(colWhite) })
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Start).Children(func() {
				ui.Text(c, "添加你的其他设备").FontSize(13).Bold().TextColor(colTxt)
				ui.Text(c, "在其他设备登录 OpenGV 后，即可进行远程控制、观看以及文件传输。").FontSize(10).TextColor(colTxt2).NoWrap()
				ui.ButtonBase(c).Width(112).Height(28).Radius(5).Label("如何添加设备").OnClick(func() { a.setNav(navRemote) }).Children(func() { ui.Text(c, "如何添加设备").FontSize(9).TextColor(colTxt) })
			})
			iconButton(c.Key("dismiss-device-tip"), "关闭提示", iconClose, 32, 32, 17, false, func() {})
		})
	})
	space(c, 20)
	if a.Account.Configured && a.Account.Username == "" {
		assistCard(c, func() {
			ui.Row(c).FillWidth().Height(60).PaddingX(22).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Start).Children(func() {
					ui.Text(c, "登录以查看全部设备").FontSize(13).Bold().TextColor(colTxt)
					ui.Text(c, "登录 OpenGV 账户后，可管理并远程访问你的所有设备。").FontSize(10).TextColor(colTxt2).NoWrap()
				})
				primaryButton(c, "立即登录", 80, func() { a.setNav(navAccount) })
			})
		})
		space(c, 20)
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		// LAN discovery normally ignores our own announcements. Keep one
		// explicit local entry even when signed out or discovery is unavailable.
		self := a.Self
		for _, d := range a.Account.Devices {
			if d.Current {
				self.Name = d.Name
				break
			}
		}
		if self.Name == "" {
			self.Name = "当前设备"
		}
		deviceListRow(c.Key("all-self"), self, true, nil)
		space(c, 12)
		if a.Account.Configured && slices.ContainsFunc(a.Account.Devices, func(d AccountDevice) bool { return !d.Current }) {
			deviceListHeading(c, "我的其他设备")
			for _, d := range a.Account.Devices {
				if d.Current {
					continue
				}
				deviceListRow(c.Key("all-account-"+d.ID), Device{Name: d.Name}, false, func() { a.SelectAccountDevice(d.ID) })
				space(c, 8)
			}
		}
		lanCount := 0
		for _, d := range a.Devs {
			if !a.isLocalLANDevice(d) {
				lanCount++
			}
		}
		deviceListHeading(c, fmt.Sprintf("局域网设备 %d", lanCount))
		if lanCount == 0 {
			ui.Column(c).FillWidth().Height(170).Center().Gap(8).Background(colField).Radius(6).Border(1, colLine).Children(func() {
				chromeIcon(c, iconDeviceGroup, 28, colBlue)
				ui.Text(c, "暂未发现局域网设备").FontSize(11).TextColor(colTxt2)
				ui.Text(c, "确认对方已开启被控服务，或手动输入地址").FontSize(9).TextColor(colTxt3)
			})
			return
		}
		for _, d := range a.Devs {
			if a.isLocalLANDevice(d) {
				continue
			}
			deviceListRow(c.Key("all-lan-"+d.Addr), d, false, func() { a.SelectDevice(d.Addr) })
			space(c, 8)
		}
	})
	ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Justify(ui.Center).Gap(7).Children(func() {
		chromeIcon(c, iconRefresh, 14, colBlue)
		status := a.DiscoveryStatus
		if status == "" {
			status = "正在监听局域网广播…"
		}
		ui.Text(c, status).FontSize(9).TextColor(colTxt3)
	})
}

func orderedFiles(rows []FileRow) []int {
	order := make([]int, 0, len(rows))
	for i := range rows {
		if rows[i].Dir {
			order = append(order, i)
		}
	}
	for i := range rows {
		if !rows[i].Dir {
			order = append(order, i)
		}
	}
	return order
}

func (a *App) filesPage(c *ui.Context) {
	title := "文件传输"
	if a.selected.Addr != "" && a.Addr == a.selected.Addr {
		title = a.selected.Name + " · 文件传输"
	}
	pageHeader(c, title, "本地与被控端之间上传、下载文件，目录优先显示")
	space(c, 14)
	ui.Row(c).Grow(1).MinHeight(0).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
		a.filePanel(c, true)
		a.filePanel(c, false)
	})
	space(c, 12)
	ui.Row(c).FillWidth().Height(32).AlignItems(ui.Center).Justify(ui.Center).Gap(12).Children(func() {
		primaryButton(c, "上传 →", 112, a.upload)
		secondaryButton(c, "← 下载", 112, a.download)
	})
	space(c, 7)
	ui.Row(c).FillWidth().Height(18).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		msg := a.Fs.Msg
		if msg == "" {
			msg = "选择文件后即可传输；传输过程中请勿断开连接"
		}
		ui.Text(c, msg).FontSize(9).TextColor(colTxt3).NoWrap()
	})
}

func (a *App) filePanel(c *ui.Context, local bool) {
	title := "远程文件"
	path := a.Fs.RemoteDir
	rows := a.Fs.Remote
	selected := a.Fs.SelR
	if local {
		title = "本地文件"
		path = a.Fs.LocalDir
		rows = a.Fs.Local
		selected = a.Fs.SelL
	}
	if path == "" {
		path = "/"
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).
		Background(colWhite).Radius(10).Border(1, colLine).Children(func() {
		ui.Row(c).FillWidth().Height(64).Padding(10, 12).AlignItems(ui.Center).Gap(8).
			BorderWidth(0, 0, 1, 0).BorderColor(colLine).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Start).Children(func() {
				ui.Text(c, title).FontSize(11).Bold().TextColor(colTxt)
				ui.Text(c, path).FontSize(9).TextColor(colTxt2).NoWrap()
			})
			secondaryButton(c, "上级", 48, func() { a.filesUp(local) })
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Padding(5, 6).Children(func() {
			order := orderedFiles(rows)
			if len(order) == 0 {
				ui.Column(c).FillWidth().Height(120).Center().Gap(5).Children(func() {
					ui.Text(c, "□").FontSize(22).TextColor(colTxt3)
					ui.Text(c, "此目录为空").FontSize(9).TextColor(colTxt3)
				})
			}
			for _, original := range order {
				idx := original
				f := rows[idx]
				fg := colTxt
				bg := colWhite
				if idx == selected {
					bg = colBluePale
					fg = colBlueD
				}
				icon := "·"
				if f.Dir {
					icon = "▰"
				}
				ui.Row(c).FillWidth().Height(34).PaddingX(8).AlignItems(ui.Center).Gap(8).
					Background(bg).Radius(5).OnClick(func() { a.selectFile(local, idx) }).Children(func() {
					ui.Text(c, icon).FontSize(11).Bold().TextColor(fg)
					ui.Text(c, f.Name).FontSize(10).TextColor(fg).NoWrap()
					ui.Spacer(c)
					size := f.Size
					if size == "" && f.Dir {
						size = "文件夹"
					}
					ui.Text(c, size).FontSize(8).TextColor(colTxt3).NoWrap()
				})
			}
		})
	})
}

func (a *App) selectFile(local bool, idx int) {
	if local {
		a.Fs.SelL = idx
		if a.OnFilesSelLocal != nil {
			a.OnFilesSelLocal(idx)
		}
		return
	}
	a.Fs.SelR = idx
	if a.OnFilesSelRemote != nil {
		a.OnFilesSelRemote(idx)
	}
}

func (a *App) filesUp(local bool) {
	if local {
		a.Fs.Msg = "正在读取本地上级目录…"
		if a.OnFilesUpLocal != nil {
			a.OnFilesUpLocal()
		}
		return
	}
	a.Fs.Msg = "正在读取远程上级目录…"
	if a.OnFilesUpRemote != nil {
		a.OnFilesUpRemote()
	}
}

func (a *App) upload() {
	if a.Fs.SelL >= 0 && a.Fs.SelL < len(a.Fs.Local) {
		a.Fs.Msg = "准备上传：" + a.Fs.Local[a.Fs.SelL].Name
	} else {
		a.Fs.Msg = "请先选择要上传的本地文件"
	}
	if a.OnFilesUpload != nil {
		a.OnFilesUpload()
	}
}

func (a *App) download() {
	if a.Fs.SelR >= 0 && a.Fs.SelR < len(a.Fs.Remote) {
		a.Fs.Msg = "准备下载：" + a.Fs.Remote[a.Fs.SelR].Name
	} else {
		a.Fs.Msg = "请先选择要下载的远程文件"
	}
	if a.OnFilesDownload != nil {
		a.OnFilesDownload()
	}
}

func settingsCard(c *ui.Context, children func()) {
	ui.Column(c).FillWidth().Padding(0, 16).AlignItems(ui.Stretch).
		Background(colWhite).Radius(10).Border(1, colLine).Children(children)
}

func (a *App) settingsPage(c *ui.Context) {
	ui.Text(c, "设置").FontSize(24).Bold().TextColor(colTxt)
	space(c, 16)
	ui.Row(c).FillWidth().Height(38).Gap(12).AlignItems(ui.Stretch).Children(func() {
		for tab, name := range []string{"常规", "安全", "高级设置", "键盘"} {
			selected := a.SettingsTab == tab
			fg, underline := colTxt2, colTxt3
			if selected {
				fg, underline = colBlue, colBlue
			}
			// Selected also paints the system accent. This light tab strip owns its colors.
			btn := ui.ButtonBase(c.Key(name)).Height(38).PaddingX(8).MinWidth(46).Shrink(0).Label(name).
				Checked(selected).FocusRingColor(colBlue).OnClick(func() { a.selectSettingsTab(tab) })
			switch {
			case btn.Pressed():
				btn.Background(colSel)
			case btn.Hovered():
				btn.Background(colBluePale)
			}
			btn.Children(func() {
				ui.Column(c).FillWidth().FillHeight().AlignItems(ui.Center).Justify(ui.End).Gap(6).PassThrough().Children(func() {
					ui.Text(c, name).FontSize(13).Bold().TextColor(fg).NoWrap().PassThrough()
					ui.Box(c).FillWidth().Height(3).Background(underline).PassThrough()
				})
			})
		}
	})
	space(c, 12)
	// Each page owns its scroll offset; advanced diagnostics never push the basic card offscreen.
	ui.Scroll(c.Key(fmt.Sprintf("settings-body-%d", a.SettingsTab))).Grow(1).MinHeight(0).Children(func() {
		switch a.SettingsTab {
		case settingsSecurityTab:
			a.settingsSecurity(c)
		case settingsKeyboardTab:
			a.settingsKeyboard(c)
		case settingsAdvancedTab:
			a.settingsAdvanced(c)
		default:
			a.settingsGeneral(c)
		}
	})
}

func settingsDivider(c *ui.Context) { ui.Box(c).FillWidth().Height(1).Shrink(0).Background(colLine) }

func settingsRow(c *ui.Context, icon *ui.SVG, title, subtitle string, on bool, action func()) {
	ui.Row(c).FillWidth().MinHeight(64).Padding(8).Gap(12).AlignItems(ui.Center).Children(func() {
		chromeIcon(c, icon, 24, colTxt)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, title).FontSize(14).TextColor(colTxt)
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(12).TextColor(colTxt2)
			}
		})
		ui.Text(c, map[bool]string{true: "开", false: "关"}[on]).FontSize(12).TextColor(colTxt2).NoWrap()
		switchControl(c, title, on, action)
	})
}

func (a *App) settingsChanged() {
	if a.OnSettingsChange != nil {
		a.OnSettingsChange()
	}
}

func (a *App) settingToggle(c *ui.Context, title, subtitle string, on bool, onClick func()) {
	settingsRow(c, iconSettings, title, subtitle, on, onClick)
}

func portRow(c *ui.Context, protocol, port, usage string, header bool) {
	fg := colTxt2
	if header {
		fg = colTxt3
	}
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Children(func() {
		ui.Text(c, protocol).FontSize(10).Bold().TextColor(fg)
		ui.Spacer(c)
		ui.Text(c, port).FontSize(10).TextColor(fg)
		ui.Box(c).Width(70)
		ui.Text(c, usage).FontSize(10).TextColor(fg)
		ui.Box(c).Width(70)
	})
}

func (a *App) aboutPage(c *ui.Context) {
	pageHeader(c, "关于 OpenGV", "开源远程桌面与游戏串流工具")
	space(c, 16)
	hero := ui.Box(c).FillWidth().Height(126).Radius(14).Shrink(0)
	if a.Updates.OnCheck != nil {
		hero.Height(92).Radius(14, 14, 0, 0)
	}
	hero.Gradient(colHero1, colHero2, 115).
		Shadow(0, 8, 22, 0, ui.RGBA(0x2D, 0x6B, 0xFF, 0.16)).Children(func() {
		ui.Row(c).Fill().Padding(12, 22).AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Box(c).Size(58, 58).Radius(16).Background(ui.RGBA(0xFF, 0xFF, 0xFF, 0.18)).
				Center().Children(func() {
				ui.Text(c, "↗").FontSize(30).Bold().TextColor(colWhite)
			})
			ui.Column(c).Grow(1).Gap(5).AlignItems(ui.Start).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c, "OpenGV").FontSize(22).Bold().TextColor(colWhite)
					if a.Version != "" {
						label := a.Version
						if label[0] >= '0' && label[0] <= '9' {
							label = "v" + label
						}
						ui.Box(c).Height(20).PaddingX(8).Radius(10).Background(ui.RGBA(0xFF, 0xFF, 0xFF, 0.18)).
							Center().Children(func() {
							ui.Text(c, label).MaxWidth(170).SingleLine().Tooltip(label).FontSize(10).Bold().TextColor(colWhite)
						})
					}
				})
				about := a.About
				if about == "" {
					about = "自由、开放、低延迟的远程桌面体验"
				}
				ui.Text(c, about).FontSize(10).TextColor(ui.RGB(0xE4, 0xEB, 0xFF))
				ui.Text(c, "Powered by Go").FontSize(8).TextColor(ui.RGB(0xD8, 0xE2, 0xFF))
			})
		})
	})
	if a.Updates.OnCheck != nil {
		a.Updates.aboutRow(c.Key("software-update"))
		// Keep the update action visible when a session notice takes up space.
		ui.Scroll(c.Key("about-details")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			aboutDetails(c)
		})
		space(c, 8)
	} else {
		aboutDetails(c)
		ui.Spacer(c)
	}
	ui.Text(c, "OpenGV · 开源远程桌面").FontSize(8).TextColor(colTxt3)
}

func aboutDetails(c *ui.Context) {
	space(c, 16)
	ui.Text(c, "技术栈").FontSize(11).Bold().TextColor(colTxt)
	space(c, 8)
	tech := [][2]string{
		{"Go 1.27 + cgo", "跨平台核心与原生能力"},
		{"DXGI Desktop Duplication", "高效桌面画面采集"},
		{"MF H.264", "硬件加速视频编码"},
		{"D3D11", "GPU 解码与画面呈现"},
		{"WASAPI loopback", "系统音频采集"},
		{"MyGo UI", "界面库 · 纯 Go GPU 绘制"},
	}
	for i := 0; i < len(tech); i += 2 {
		start := i
		ui.Row(c).FillWidth().Height(54).Gap(10).AlignItems(ui.Stretch).Children(func() {
			for j := 0; j < 2; j++ {
				item := tech[start+j]
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(9, 12).Gap(3).
					AlignItems(ui.Start).Justify(ui.Center).Background(colField).Radius(8).Children(func() {
					ui.Text(c, item[0]).FontSize(10).Bold().TextColor(colTxt).NoWrap()
					ui.Text(c, item[1]).FontSize(8).TextColor(colTxt2).NoWrap()
				})
			}
		})
		space(c, 8)
	}
	space(c, 4)
	ui.Text(c, "能力清单").FontSize(11).Bold().TextColor(colTxt)
	space(c, 6)
	ui.Column(c).FillWidth().Padding(10, 12).Gap(7).Background(colWhite).Radius(10).
		Border(1, colLine).Children(func() {
		capabilities := []string{
			"桌面采集、H.264 编码与低延迟远程控制",
			"高清视频、系统音频与外设输入传输",
			"文件上传下载、远程终端与设备管理",
			"局域网自动发现、访问口令与隐私屏",
		}
		for _, capability := range capabilities {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Size(14, 14).Radius(7).Background(colBluePale).Center().Children(func() {
					ui.Text(c, "✓").FontSize(8).Bold().TextColor(colBlueD)
				})
				ui.Text(c, capability).FontSize(9).TextColor(colTxt2)
			})
		}
	})
}
