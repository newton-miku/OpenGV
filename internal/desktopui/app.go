package desktopui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

var (
	colBG       = s.RGB(0xF2, 0xF7, 0xFA)
	colSide     = s.RGB(0xED, 0xF2, 0xF5)
	colPage     = s.RGB(0xF6, 0xF9, 0xFB)
	colLine     = s.RGB(0xE2, 0xE5, 0xE8)
	colTxt      = s.RGB(0x1F, 0x23, 0x29)
	colTxt2     = s.RGB(0x6F, 0x76, 0x80)
	colTxt3     = s.RGB(0x9D, 0xA5, 0xAF)
	colBlue     = s.RGB(0x37, 0x86, 0xF7)
	colBlueD    = s.RGB(0x35, 0x7F, 0xF5)
	colBluePale = s.RGB(0xEA, 0xF2, 0xFF)
	colField    = s.RGB(0xF5, 0xF7, 0xF9)
	colSel      = s.RGB(0xE2, 0xE8, 0xEC)
	colGreen    = s.RGB(0x27, 0xC8, 0x8B)
	colWhite    = s.RGB(0xFF, 0xFF, 0xFF)
	colHero1    = s.RGB(0x00, 0x55, 0x6C)
	colHero2    = s.RGB(0x16, 0xB7, 0xC5)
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
	Nav                 int
	SettingsTab         int
	Devs                []Device
	Self                Device
	Addr                string
	AccessPassword      string
	ConnectStatus       string
	DiscoveryStatus     string
	selected            Device
	selectedAccountID   string
	Fs                  Files
	Settings            Settings
	About               string
	Version             string
	Updates             SoftwareUpdates
	Window              WindowControls
	OnQuit              func() // explicit application exit, independent of close-to-tray
	Account             AccountPage
	Inbox               AnnouncementInbox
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
	OnCreateWebInvite                 func()
	assistBusy                        bool
	assistConsentOpen                 bool
	assistExpanded                    bool
	assistEnding                      bool
	OnSetAssistance                   func(bool)
	OnWindowConsent                   func(pending bool)
	devicesCollapsed, assistCollapsed bool
	accountDevicesCollapsed           bool
	mainMenuOpen                      bool
	deviceMenuOpen                    bool
	deviceInfoOpen                    bool
	sessionsOpen                      bool
	sessionsError                     string
	openStatus                        detailSessionKey
	moreToolsOpen, editingToolOrder   bool
	toolOrder, draftToolOrder         []deviceToolID
	LANSessionWindows                 func() []LANSessionWindow
	HasControlSession                 func(addr string) bool
	OnShowSession                     func(addr string) error
	OnDisconnectSession               func(addr string) error
	OnConnect                         func(addr, password string) error
	OnWatch                           func(addr, password string) error
	OnNav                             func(nav int)
	OnFiles                           func(addr string)
	OnFilesWithPassword               func(addr, password string)
	OnTool                            func(addr, tool string) error
	OnAccountTool                     func(id, tool string) error
	OnWakeDevice                      func(ip, mac string) error
	wakeRequest                       *wakeRequest
	OnFilesUpLocal                    func()
	OnFilesUpRemote                   func()
	OnFilesUpload                     func()
	OnFilesDownload                   func()
	OnFilesSelLocal                   func(i int)
	OnFilesSelRemote                  func(i int)
	OnSettingsChange                  func()
	// These callbacks save or clear the quality requested on future control sessions.
	// Neither callback runs while preferences are being loaded or displayed.
	OnStreamQuality          func(kbps, fps int32) error
	OnFollowHostQuality      func() error
	StreamQualityUnavailable bool // A read failure is not an empty (automatic) preference.
	streamDraft              streamQualityDraft
	streamLegacy             *streamQualityBaseline
	OnKeyboardPreferences    func(shortcuts shortcut.Bindings, keyEcho bool) error
	KeyboardPreferenceError  string // Host read failure: do not overwrite unreadable preferences.
	keyboardSaveError        string
	keyEditor                keyboardEditDraft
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
	a.Account.CancelQRLogin()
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
	a.Account.removal = nil
	a.Account.onDirectoryChange = nil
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
	// Follow this login and ID, not an index or the last name. A successful
	// removal drops the row even when the subsequent directory refresh fails.
	login, current := a.Account.loginGeneration, d.Current
	a.setNav(navDevice)
	a.Account.onDirectoryChange = func() {
		if a.Nav != navDevice || a.selectedAccountID != id {
			return
		}
		if row, found := a.accountDevice(id); !found || row.Current != current || login != a.Account.loginGeneration {
			a.selectedAccountID, a.selected = "", Device{}
			a.setNav(navDevices)
		}
	}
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

// appSection refreshes a projection of the controller model. Keep scroll
// containers, form editors and modal lifetimes outside these sections.
func appSection(build func()) {
	ui.Dynamic(func() {
		revision()
		build()
	})
}

func (a *App) View() {
	mount()
	ui.Show(func() bool {
		revision()
		return a.assistExpanded && a.outboundBlocked()
	}, func() {
		ui.Column().Key("overview").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch), s.Background(colSide)).Children(func() {
			a.titleBar(true)
			appSection(a.assistanceOverview)
		})
	}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch), s.Background(colBG)).Children(func() {
			a.sidebar()
			a.content()
		})
	})
	a.sessionSwitcher()
	a.deviceInformationDialog()
	a.deviceRemovalDialog()
	a.moreToolsDialog()
	a.deviceWakeDialog()
	a.keyboardEditDialog()
	a.assistanceConsent()
}

func space(h float32) {
	ui.Row().Style(s.Width(s.Fill), s.Height(h), s.NoShrink(true))
}

func mainBrand() {
	ui.Row().Style(s.Width(240), s.Height(48), s.NoShrink(true), s.Padding(0, 16, 0, 16), s.Align(s.Center), s.Gap(9)).DragWindow().Children(func() {
		brandMark(22)
		ui.Text("OpenGV 远程").Style(s.FontSize(13), s.TextColor(colTxt), s.NoWrap(true))
	})
}

func (a *App) sidebar() {
	ui.Column().Style(s.Width(240), s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Background(colSide)).Children(func() {
		mainBrand()
		appSection(a.assistanceSidebar)
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			appSection(func() {
				if a.Account.Configured && a.Account.Username != "" {
					a.sidebarGroup("我的设备", iconDeviceGroup, &a.accountDevicesCollapsed)
					if !a.accountDevicesCollapsed {
						if !slices.ContainsFunc(a.Account.Devices, func(d AccountDevice) bool { return !d.Current }) {
							ui.Row().Style(s.Width(s.Fill), s.Height(27), s.NoShrink(true), s.Padding(0, 17, 0, 17), s.Align(s.Center)).Children(func() {
								ui.Text("暂无其他设备").Style(s.FontSize(12), s.TextColor(colTxt2))
							})
						}
						for _, d := range a.Account.Devices {
							if d.Current {
								continue
							}
							link := a.renderedAccountLink(d)
							sidebarItem(d.Name, a.Nav == navDevice && a.selectedAccountID == d.ID, a.selectAccountAction(d), func() {
								dot := colTxt3
								if d.Online || link != deviceLinkNone {
									dot = colGreen
								}
								ui.Box().Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), s.Background(dot))
								deviceIcon(20)
							}, link)
						}
					}
				}
				a.sidebarGroup("局域网设备", iconDeviceGroup, &a.devicesCollapsed)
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
						sidebarItem(d.Name, selected, func() { a.SelectDevice(d.Addr) }, func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), s.Background(colGreen))
							deviceIcon(20)
						}, link)
					}
				}
				sidebarItem("全部设备", a.Nav == navDevices, func() { a.setNav(navDevices) }, func() {
					ui.Box().Style(s.Width(6), s.NoShrink(true))
					ui.Image(iconDevices).Style(s.Width(20), s.Height(20), s.NoShrink(true)).PassThrough(true)
				})
				space(8)
				a.sidebarGroup("远程协助", iconAssist, &a.assistCollapsed)
				if !a.assistCollapsed {
					sidebarItem("开始协助", a.Nav == navRemote, func() { a.setNav(navRemote) }, func() {
						ui.Box().Style(s.Width(6), s.NoShrink(true))
						ui.Box().Style(s.Width(20), s.Height(20), s.NoShrink(true), s.Radius(4), s.Background(colBlue), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							chromeIcon(iconAssist, 17, colWhite)
						})
					})
				}
			})

		})
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Width(s.Fill), s.Background(colLine))
		space(8)
		appSection(func() {
			sidebarItem("设置", a.Nav == navSettings, func() { a.setNav(navSettings) }, func() {
				chromeIcon(iconSettings, 19, colTxt)
			})
		})

		space(8)
	})
}

func (a *App) sidebarGroup(label string, icon *ui.SVG, collapsed *bool) {
	ui.ButtonBase().Style(s.Width(s.Fill), s.Height(43), s.NoShrink(true)).Label(label).
		OnClick(action(func() { *collapsed = !*collapsed })).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 17, 0, 17), s.Gap(9), s.Align(s.Center)).Children(func() {
			chromeIcon(icon, 19, colTxt)
			ui.Text(label).Style(s.FontSize(14), s.TextColor(colTxt), s.NoWrap(true)).PassThrough(true)
			ui.Spacer()
			caret := iconChevronUp
			if *collapsed {
				caret = iconChevronDown
			}
			chromeIcon(caret, 14, colTxt2)
		})
	})
}

func sidebarItem(label string, selected bool, run, icon func(), links ...deviceLink) {
	link := deviceLinkNone
	if len(links) != 0 {
		link = links[0]
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(40), s.NoShrink(true), s.Padding(2, 4)).Children(func() {
		btn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(5)).Label(label).OnClick(action(run))
		if link != deviceLinkNone {
			btn.Description(link.description())
		}
		btn.Style(s.Hover(s.Background(colSel)))
		if selected {
			btn.Style(s.Background(colSel))
		}
		btn.Children(func() {
			u := ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center))
			u.Children(func() {
				bar := ui.Box().Style(s.Width(4), s.Height(16), s.Radius(2), s.NoShrink(true))
				if selected {
					bar.Style(s.Background(colBlueD))
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 10, 0, 10), s.Gap(10), s.Align(s.Center)).Children(func() {
					icon()
					ui.Text(label).Style(s.FontSize(13), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true)).PassThrough(true)
					if link != deviceLinkNone {
						ui.Spacer()
						ui.Row().Style(s.Width(26), s.Height(16), s.NoShrink(true), s.Radius(4), s.BorderWidth(1), s.BorderColor(colBlueD), s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).PassThrough(true).Children(func() {
							chromeIcon(link.icon(), 12, colBlueD)
							ui.Text("1").Style(s.FontSize(10), s.TextColor(colBlueD)).PassThrough(true)
						})
					}
				})
			})
		})
	})
}

func iconButton(label string, icon *ui.SVG, width, height, size float32, selected bool, run func()) ui.Element {
	btn := ui.ButtonBase().Style(s.Width(width), s.Height(height), s.NoShrink(true), s.Radius(5)).Label(label).Tooltip(label)
	color := colTxt
	if run == nil {
		btn = btn.Disabled(true)
		color = colTxt2
	} else {
		btn = btn.OnClick(action(run))
		btn.Style(s.Hover(s.Background(colSel)))
		if selected {
			btn.Style(s.Background(colSel))
		}
	}
	btn.Children(func() { chromeIcon(icon, size, color) })
	return btn
}

func (a *App) titleBar(showBrand bool) {
	var anchor, inboxAnchor ui.Element
	ui.Row().Style(s.Width(s.Fill), s.Height(48), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		if showBrand {
			mainBrand()
		}
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).DragWindow()
		// The switcher returns focus to this exact element when its layer closes.
		iconButton("会话窗口", iconWindows, 48, 36, 20, false, a.openSessionSwitcher).
			Style(s.When(func() bool { revision(); return a.sessionsOpen }, s.Background(colSel)))
		inboxAnchor = a.announcementButton()
		iconButton("账户", iconAccount, 48, 36, 20, false, func() { a.setNav(navAccount) }).
			Style(s.When(func() bool { revision(); return a.Nav == navAccount }, s.Background(colSel)))
		anchor = iconButton("主菜单", iconMenu, 48, 36, 20, false, func() {
			a.Inbox.close()
			a.mainMenuOpen = !a.mainMenuOpen
		}).Style(s.When(func() bool { revision(); return a.mainMenuOpen }, s.Background(colSel)))
		ui.Box().Style(s.Width(1), s.Height(20), s.NoShrink(true), s.Background(colLine))
		windowButton("最小化", iconMin, &a.Window.Minimize, false)
		windowButton("关闭", iconClose, &a.Window.Close, true)
	})
	a.announcementPopup(inboxAnchor)
	appSection(func() {
		if !a.mainMenuOpen {
			return
		}
		a.mainMenu(anchor)
	})
}

func (a *App) mainMenu(anchor ui.Element) {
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
	appPopup(anchor, &a.mainMenuOpen, 148, actions)
}

// The host may bind window callbacks after mounting the title bar.
func windowButton(label string, icon *ui.SVG, run *func(), closeButton bool) {
	btn := ui.ButtonBase().Style(s.Width(44), s.Height(48), s.NoShrink(true), s.Focused(s.Background(colSel))).
		Label(label).Tooltip(label).Disabled(func() bool { revision(); return *run == nil }).
		OnClick(action(func() {
			if fn := *run; fn != nil {
				fn()
			}
		}))
	if closeButton {
		btn.Group().Style(s.Hover(s.Background(s.RGB(0xE8, 0x11, 0x23))))
	} else {
		btn.Style(s.Hover(s.Background(colSel)))
	}
	btn.Children(func() {
		glyph := chromeIcon(icon, 14, colTxt)
		if closeButton {
			glyph.Style(s.GroupHover(s.TextColor(colWhite)))
		}
	})
}

// appPopup is anchored to a real button and dismisses on outside click or Escape.
type appMenuAction struct {
	label string
	icon  *ui.SVG
	run   func()
}

func appPopup(anchor ui.Element, open *bool, width float32, actions []appMenuAction) {
	ui.PopoverBase(anchor, boolSignal(open), func(p ui.Element) {
		p.Style(s.Width(width), s.Height(12+34*float32(len(actions))), s.Radius(8), s.BorderWidth(1), s.BorderColor(colLine),
			s.Background(colWhite), s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Spread: -6, Color: colMenuShade}))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6), s.Align(s.Stretch)).Children(func() {
			for _, item := range actions {
				row := ui.ButtonBase().Key(item.label).Style(s.Width(s.Fill), s.Height(34), s.Radius(5)).
					Label(item.label).Disabled(item.run == nil).DimDisabled(false)
				fg := colTxt
				if item.run == nil {
					fg = colTxt3
				} else {
					row.OnClick(action(func() { *open = false; item.run() }))
					row.Style(s.Hover(s.Background(colField)))
				}
				row.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 9, 0, 9), s.Gap(8), s.Align(s.Center)).PassThrough(true).Children(func() {
						chromeIcon(item.icon, 16, fg)
						ui.Text(item.label).Style(s.FontSize(12), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
					})
				})
			}
		})
	})
}

func (a *App) content() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(colSide)).Children(func() {
		a.titleBar(false)
		appSection(a.assistanceIndicator)
		appSection(a.webInviteIndicator)
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(24, 40, 20, 40), s.Align(s.Stretch), s.Background(colPage), s.BorderWidth(1), s.BorderColor(colLine), s.Radius(8, 0, 0, 0)).Children(func() {
			ui.DynamicOn(func() int {
				revision()
				return a.Nav
			}, a.navPage)
		})
	})
}

func (a *App) navPage(nav int) {
	switch nav {
	case navFiles:
		a.filesPage()
	case navDevices:
		a.devicesPage()
	case navSettings:
		a.settingsPage()
	case navAbout:
		appSection(a.aboutPage)
	case navAccount:
		a.accountPage()
	case navManual:
		a.manualConnectionPage()
	default:
		ui.ScrollView().Key("remote-content").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			if nav == navRemote {
				a.assistancePage()
			} else {
				appSection(a.deviceDetailPage)
			}
		})
		if nav == navDevice {
			a.deviceConnection()
		}
	}
}

func (a *App) deviceConnection() {
	ui.Show(func() bool {
		revision()
		return a.selectedAccountID == "" && !a.hasControlSession(a.selected.Addr)
	}, func() {
		space(12)
		a.connectionForm()
	}, func() {
		appSection(func() {
			if a.selectedAccountID != "" {
				if v := &a.Account.Desktop; v.Outgoing != "" && (v.OutgoingTargetID == "" || v.OutgoingTargetID == a.selectedAccountID) {
					space(4)
					ui.Text(v.Outgoing).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
				}
			} else if a.ConnectStatus != "" {
				space(4)
				ui.Text(a.ConnectStatus).Style(s.FontSize(10), s.TextColor(colTxt2), s.SingleLine(true))
			}
		})
	})
}

func pill(dot s.Color, label string) {
	ui.Row().Style(s.Height(20), s.Padding(0, 10, 0, 10), s.Gap(6), s.Align(s.Center), s.Background(colField), s.Radius(10)).Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot))
		ui.Text(label).Style(s.FontSize(9), s.TextColor(colTxt2), s.NoWrap(true))
	})
}

func primaryButton(label string, w float32, onClick func()) ui.Element {
	return ui.Box().Style(s.Width(w), s.Height(32), s.Radius(6), s.Background(colBlueD), s.Align(s.Center), s.Justify(s.Center)).
		OnClick(action(onClick)).Children(func() {
		ui.Text(label).Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(colWhite), s.NoWrap(true))
	})
}

func secondaryButton(label string, w float32, onClick func()) ui.Element {
	return ui.Box().Style(s.Width(w), s.Height(32), s.Radius(6), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine), s.Align(s.Center), s.Justify(s.Center)).OnClick(action(onClick)).Children(func() {
		ui.Text(label).Style(s.FontSize(10), s.TextColor(colTxt), s.NoWrap(true))
	})
}

func pageHeader(title, subtitle string) {
	ui.Text(title).Style(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(colTxt))
	space(4)
	ui.Text(subtitle).Style(s.FontSize(10), s.TextColor(colTxt2))
}

func assistCard(children func()) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Background(colWhite), s.Radius(8), s.BorderWidth(1), s.BorderColor(colLine)).Children(children)
}

func switchControl(label string, on bool, run func()) {
	styleSettingsSwitch(ui.ButtonBase().Label(label).Disabled(run == nil).OnClick(action(run)), on)
}

func styleSettingsSwitch(sw ui.Element, on bool) {
	track := colTxt3
	align := s.Start
	if on {
		track = colBlueD
		align = s.End
	}
	sw.Style(s.Width(42), s.Height(22), s.Padding(3), s.Align(s.Center), s.Justify(align), s.Radius(11),
		s.Background(track)).Children(func() {
		ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), s.Background(colWhite)).PassThrough(true)
	})
}

// deviceInfoCard mirrors the UU-style detail sheet: identity, resolution and
// the exact address used for manual LAN/IP fallback connections.
func (a *App) deviceInfoCard(d Device) {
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
	assistCard(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			ui.Text("设备信息").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
			settingsDivider()
			for _, r := range rows {
				ui.Row().Style(s.Width(s.Fill), s.Height(24), s.NoShrink(true), s.Align(s.Center)).Children(func() {
					ui.Text(r[0]).Style(s.FontSize(11), s.TextColor(colTxt2))
					ui.Spacer()
					ui.Text(r[1]).Style(s.FontSize(11), s.TextColor(colTxt), s.SingleLine(true))
				})
			}
		})
	})
}

func (a *App) deviceDetailPage() {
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
		if wallpaper := a.Account.Wallpaper; wallpaper != nil {
			d.Preview = wallpaper(account.ID)
		}
		if preview := a.Account.Desktop.DirectoryPreview; d.Preview == nil && link != deviceLinkNone && preview != nil {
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
	ui.Row().Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Align(s.Center), s.Gap(9)).Children(func() {
		ui.Row().Style(s.Height(24), s.Radius(12), s.Padding(0, 10, 0, 10), s.Gap(5), s.Align(s.Center), s.Background(s.RGB(0x20, 0x20, 0x20))).Children(func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dot))
			ui.Text(badge).Style(s.FontSize(11), s.TextColor(colWhite), s.NoWrap(true))
		})
		ui.Text(title).Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
		info = iconButton("设备选项", iconDots, 26, 28, 19, a.deviceMenuOpen, a.toggleDeviceMenu)
	})
	space(16)
	if accountSelected {
		a.Account.deviceNotice()
	}
	if connected || watching {
		link := deviceLinkControl
		if watching {
			link = deviceLinkWatch
		}
		a.deviceStatusStrip(d, detailSessionKey{accountID: a.selectedAccountID, addr: d.Addr, link: link})
		space(16)
	} else {
		a.openStatus = detailSessionKey{}
	}
	primary := a.detailPrimaryAction(d, connected)
	a.FirstUseDeviceTip()
	sessionStatus := ""
	if connected {
		sessionStatus = "已建立远程连接"
	} else if watching {
		sessionStatus = "已建立观看连接"
	}
	a.desktopCard(d, primary, sessionStatus)
	a.deviceToolbar()
	if accountSelected && (connected || watching) && a.Account.Desktop.ShowError != "" {
		space(8)
		ui.Text(a.Account.Desktop.ShowError).Key("show-window-error").Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(12), s.TextColor(colTxt2))
	}
	if reason := a.deviceToolsBlockReason(); reason != "" {
		space(8)
		note := "工具不可用：" + reason
		if run, _ := a.wakeAction(); run != nil && accountSelected && !account.Online {
			note = "设备离线：远控工具不可用，可在「更多功能」尝试局域网唤醒。"
		}
		ui.Text(note).Key("device-tools-reason").Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(12), s.TextColor(colTxt2))
	} else if accountSelected {
		space(8)
		_, _, why := a.accountWatchAction(account.ID)
		note := "文件传输、终端和端口映射会直接打开对应工具窗口。"
		if reason := a.accountToolBlockReason(account.ID); reason != "" {
			note = "远控工具：" + reason + "。"
		} else if why != "" && a.Account.Desktop.OutgoingID == "" {
			note = "观看模式：" + why + "。" + note
		}
		ui.Text(note).Key("account-tools-note").Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(12), s.TextColor(colTxt2))
	}
	if a.deviceMenuOpen {
		var actions []appMenuAction
		if a.selectedAccountID != "" {
			actions = a.accountDeviceMenu(account)
		} else {
			actions = []appMenuAction{primary}
			if d.ID != "" || d.Addr != "" || d.Res != "" {
				actions = append(actions, appMenuAction{"设备信息", iconInfo, func() { a.deviceInfoOpen = true }})
			}
			actions = append(actions,
				appMenuAction{"连接选项", iconAssist, func() { a.setNav(navManual) }},
				appMenuAction{"全部设备", iconDeviceGroup, func() { a.setNav(navDevices) }})
		}
		appPopup(info, &a.deviceMenuOpen, 164, actions)
	}
	space(16)
	ui.Text("快速启动").Style(s.FontSize(14), s.TextColor(colTxt))
	space(8)
	const quickLaunchReason = "暂未支持快速启动"
	ui.ButtonBase().Key("quick-launch-add").Style(s.Width(s.Fill), s.Height(144), s.NoShrink(true), s.Radius(6), s.BorderWidth(1), s.BorderColor(colLine), s.BorderStyle(s.Dashed), s.Background(colPage), s.Align(s.Center), s.Justify(s.Center)).Label("添加快速启动").Disabled(true).DimDisabled(false).Description(quickLaunchReason).Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).PassThrough(true).Children(func() {
			ui.Box().Style(s.Width(48), s.Height(48), s.Radius(24), s.Background(colSel), s.Align(s.Center), s.Justify(s.Center)).Children(func() { chromeIcon(iconPlus, 23, colTxt2) })
			ui.Text("添加").Style(s.FontSize(13), s.TextColor(colTxt2)).PassThrough(true)
			ui.Text(quickLaunchReason).Style(s.FontSize(11), s.TextColor(colTxt2)).PassThrough(true)
		})
	})
}

// deviceInformationDialog reads the currently selected identity, never a previously viewed address.
func (a *App) deviceInformationDialog() {
	c := ui.Current()
	selectedPeer := func() (AccountDevice, bool) {
		d, found := a.accountDevice(a.selectedAccountID)
		return d, found && !d.Current && a.Account.Configured && a.Account.Username != ""
	}
	ui.Watch(func() bool {
		revision()
		if !a.deviceInfoOpen {
			return false
		}
		_, found := selectedPeer()
		return a.Nav != navDevice || (a.selectedAccountID != "" && !found)
	}, func(stale, _ bool) {
		if stale {
			a.deviceInfoOpen = false
			Refresh()
		}
	})
	ui.DialogBase(boolSignal(&a.deviceInfoOpen), func(back, panel ui.Element) {
		back.Style(s.Background(s.RGBA(0, 0, 0, .32)))
		width, height := float32(392), float32(260)
		if a.selectedAccountID != "" {
			width, height = 500, 456
		}
		panel.Label("设备信息").Style(s.Width(func() float32 { return min(width, max(1, c.Size().Get().Width-32)) }),
			s.Height(func() float32 { return min(height, max(1, c.Size().Get().Height-32)) }),
			s.Radius(8), s.Overflow(s.Clip), s.Background(colWhite))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			ui.ScrollView().Key("device-info-values").Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(1)).Children(func() {
				appSection(func() {
					if a.selectedAccountID == "" {
						a.deviceInfoCard(a.selected)
					} else if d, ok := selectedPeer(); ok {
						accountDeviceInfoCard(d)
					}
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				deviceDialogButton("关闭", 80, 32, false, func() { a.deviceInfoOpen = false })
			})
		})
	})
}

// desktopCard blurs the background, not its text or hit target.
func (a *App) desktopCard(d Device, primary appMenuAction, sessionStatus string) {
	label := primary.label
	connected := sessionStatus != ""
	card := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(240), s.NoShrink(true), s.Overflow(s.Clip), s.Background(colHero1), s.Radius(6, 6, 0, 0)).Label(label).Disabled(primary.run == nil).OnClick(action(primary.run))
	if d.Preview == nil {
		card.Description("暂无桌面预览")
	} else if a.selectedAccountID != "" && a.selectedAccountID == d.ID {
		card.Description("设备桌面预览")
	}
	if a.outboundBlocked() {
		card.Tooltip(outboundLockMessage)
	}
	glass := ui.NewAnimated(0, ui.Animation{Duration: 170 * time.Millisecond})
	card.OnHover(func(in bool) {
		if in {
			glass.Set(1)
		} else {
			glass.Set(0)
		}
	})
	card.Children(func() {
		if d.Preview != nil {
			// The roster only supplies a still thumbnail of this device.
			sigma := func() float32 {
				blur := 4.1 * glass.Get()
				if connected {
					blur += 1.8
				}
				return blur
			}
			ui.Image(func() ui.ImageSource { return d.Preview }).Fit(ui.Cover).
				Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill),
					s.Scale(func() float32 { return 1 + sigma()*.012 })).
				Blur(func() float64 { return float64(sigma()) }).PassThrough(true)
		} else {
			ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), ui.GradientFill(ui.LinearGradient{From: colHero1, To: colHero2, Angle: 130})).PassThrough(true)
		}
		if connected {
			ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGBA(0, 0, 0, 0.46))).PassThrough(true)
		} else {
			ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), ui.GradientFill(ui.LinearGradient{From: s.RGBA(0, 0, 0, 0), To: s.RGBA(0, 0, 0, 0.56), Angle: 90})).PassThrough(true)
		}
		ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill),
			ui.GradientFill(ui.LinearGradient{From: s.RGBA(230, 247, 255, .22), To: s.RGBA(102, 163, 230, .04), Angle: 120}),
			s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, .46)), s.Radius(6, 6, 0, 0), s.Opacity(glass.Get)).PassThrough(true)
		if connected {
			ui.Column().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(14)).PassThrough(true).Children(func() {
				chromeIcon(primary.icon, 58, s.RGB(0xE9, 0xED, 0xF0))
				ui.Text(sessionStatus).Style(s.FontSize(14), s.TextColor(colWhite)).PassThrough(true)
				ui.Box().Style(s.Width(124), s.Height(31), s.Radius(5), s.Background(colBlueD), s.Align(s.Center), s.Justify(s.Center)).PassThrough(true).Children(func() {
					ui.Text(label).Style(s.FontSize(13), s.TextColor(colWhite)).PassThrough(true)
				})
			})
			return
		}
		if d.Preview == nil {
			ui.Column().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).PassThrough(true).Children(func() {
				chromeIcon(iconMonitor, 38, colWhite)
				ui.Text("暂无桌面预览").Style(s.FontSize(13), s.TextColor(colWhite)).PassThrough(true)
			})
		}
		ui.Row().Style(s.Position(s.Absolute), s.Bottom(28), s.Left(0), s.Width(s.Fill), s.Height(38), s.Align(s.Center), s.Justify(s.Center)).PassThrough(true).Children(func() {
			cta := ui.Row().Style(s.Height(38), s.Padding(0, 15, 0, 15), s.Gap(12), s.Align(s.Center), s.Radius(19)).PassThrough(true)
			cta.Style(s.Dynamic(func() s.Attr {
				strength := glass.Get()
				if strength <= .02 && !card.Focused() {
					return s.Attr{}
				}
				strength = max(strength, .28)
				return s.Of(ui.GradientFill(ui.LinearGradient{From: s.RGBA(255, 255, 255, .28*strength), To: s.RGBA(46, 74, 107, .48*strength), Angle: 90}),
					s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, .73*strength)),
					s.Shadow(s.BoxShadow{Y: 3, Blur: 12, Color: s.RGBA(0, 0, 0, .28*strength)}))
			}))
			cta.Children(func() {
				ui.Text(label).Style(s.FontSize(16), s.TextColor(colWhite), ui.TextShadow(0, 1, 4, s.RGBA(0, 0, 0, .72))).PassThrough(true)
				chromeIcon(iconArrow, 19, colWhite)
			})
		})
	})
}

// connectionForm stays visible while the device details scroll.
func (a *App) manualConnectionPage() {
	pageHeader("手动连接", "输入被控端地址与访问密码，打开独立远控窗口")
	space(16)
	assistCard(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(18), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			ui.Text("连接到远程设备").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Text("输入对方的局域网地址（含端口），在「访问密码」处填入局域网验证码。连接后可在标题栏申请独立窗口。").Style(s.FontSize(10), s.TextColor(colTxt2))
			settingsDivider()
			a.connectionForm()
		})
	})
}
func (a *App) connectionForm() {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Stretch)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Gap(10), s.Align(s.Center)).Children(func() {
			// Bind the edit to a draft so the change handler can compare the old and new target.
			addrDraft := ui.NewSignal(a.Addr)
			ui.Watch(revision, func(_, _ uint64) { addrDraft.Set(a.Addr) })
			commitAddress := func() { a.setConnectAddress(addrDraft.Peek()) }
			ui.TextInputBase(addrDraft).
				Placeholder("地址或主机名").
				OnSubmit(action(func() {
					commitAddress()
					a.connect()
				})).Style(s.Grow(2), s.Basis(0), s.MinWidth(0), s.Height(34), s.Padding(0, 9, 0, 9), s.Radius(6), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine), s.FontSize(11), s.TextColor(colTxt)).Label("连接地址").
				OnChange(action(commitAddress))
			ui.TextInputBase(editSignal(&a.AccessPassword)).
				Placeholder("访问密码").Password(true).OnSubmit(action(a.connect)).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(34), s.Padding(0, 9, 0, 9), s.Radius(6), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine), s.FontSize(11), s.TextColor(colTxt)).Label("访问密码")
			appSection(func() {
				bg, fg := colBlueD, colWhite
				if a.outboundBlocked() {
					bg, fg = colSel, colTxt3
				}
				ui.ButtonBase().Style(s.Width(96), s.Height(34), s.NoShrink(true), s.Radius(6), s.Background(bg), s.Align(s.Center), s.Justify(s.Center)).
					Label("连接").Disabled(a.outboundBlocked()).OnClick(action(a.connect)).Children(func() {
					ui.Text("连接").Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
				})
			})

		})
		appSection(func() {
			note := a.ConnectStatus
			if a.outboundBlocked() {
				note = outboundLockMessage
			}
			if note != "" {
				space(4)
				ui.Text(note).Style(s.FontSize(10), s.TextColor(colTxt2), s.SingleLine(true))
			}
		})

	})
}

// deviceToolbar keeps the device-detail order and gives the icon-only button
// a tooltip and an accessible name without adding a visible label.
func (a *App) deviceToolbar() {
	ui.Row().Style(s.Width(s.Fill), s.Height(52), s.NoShrink(true), s.Background(colWhite), s.BorderColor(colLine), s.Align(s.Center), s.BorderWidth(0, 1, 1, 1), s.Radius(0, 0, 6, 6)).Children(func() {
		divider := func() {
			ui.Box().Style(s.Width(1), s.Height(20), s.NoShrink(true), s.Background(colLine)).PassThrough(true)
		}
		for _, id := range a.deviceToolsOrder() {
			it, reason := a.availableDeviceTool(id)
			blocked := it.run == nil
			btn := ui.ButtonBase().Key(it.label).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(50)).
				Label(it.label).Disabled(blocked).OnClick(action(it.run))
			fg := colTxt
			if blocked {
				fg = colTxt3
				btn.Description(reason)
			} else {
				btn.Tooltip(it.label)
				btn.Style(s.Hover(s.Background(colField)))
			}
			btn.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(0, 4, 0, 4)).Children(func() {
					chromeIcon(it.icon, 19, fg)
					ui.Text(it.label).Style(s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.FontSize(13), s.TextColor(fg)).PassThrough(true)
				})
			})
			divider()
		}
		iconButton("更多功能", iconMore, 50, 50, 19,
			a.moreToolsOpen, func() {
				a.deviceMenuOpen = false
				a.moreToolsOpen = true
			})
	})
}

func (a *App) toggleDeviceMenu() {
	a.deviceMenuOpen = !a.deviceMenuOpen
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
	if reason := a.accountToolBlockReason(id); reason != "" {
		a.ConnectStatus = reason
		return
	}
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
	a.ConnectStatus = "正在打开" + label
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

func deviceIcon(size float32) {
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(size*.2), ui.GradientFill(ui.LinearGradient{From: colBlue, To: colBlueD, Angle: 90}), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Image(iconDeviceTile).Style(s.Width(size*.82), s.Height(size*.82)).PassThrough(true)
	})
}

func deviceListRow(d Device, local bool, onClick func()) {
	body := func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 16, 0, 16), s.Align(s.Center), s.Gap(14)).Children(func() {
			deviceIcon(32)
			ui.Text(d.Name).Style(s.FontSize(12), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
			if local {
				pill(colBlue, "本机")
			}
			ui.Spacer()
			if onClick != nil {
				chromeIcon(iconInfo, 20, colTxt)
				chromeIcon(iconChevronDown, 18, colTxt)
			}
		})
	}
	if onClick == nil {
		ui.Box().Style(s.Width(s.Fill), s.Height(62), s.NoShrink(true), s.Radius(6), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine)).Children(body)
		return
	}
	ui.ButtonBase().Style(s.Width(s.Fill), s.Height(62), s.NoShrink(true), s.Radius(6), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine)).Label(d.Name).OnClick(action(onClick)).Children(body)
}

func deviceListHeading(label string) {
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
		chromeIcon(iconChevronDown, 18, colTxt)
		ui.Text(label).Style(s.FontSize(14), s.TextColor(colTxt))
	})
	space(8)
}

func (a *App) devicesPage() {
	ui.Text("全部设备").Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(colTxt))
	appSection(a.Account.deviceNotice)
	appSection(func() { a.Account.profileNotice(profileLogin) })
	space(20)
	assistCard(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(82), s.Padding(0, 22, 0, 22), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(28), s.Height(28), s.Radius(14), s.Background(colBlue), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Text("i").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colWhite)) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Start)).Children(func() {
				ui.Text("添加你的其他设备").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
				ui.Text("在其他设备登录 OpenGV 后，即可进行远程控制、观看以及文件传输。").Style(s.FontSize(10), s.TextColor(colTxt2), s.NoWrap(true))
				ui.ButtonBase().Style(s.Width(112), s.Height(28), s.Radius(5)).Label("如何添加设备").OnClick(action(func() { a.setNav(navRemote) })).Children(func() { ui.Text("如何添加设备").Style(s.FontSize(9), s.TextColor(colTxt)) })
			})
			iconButton("关闭提示", iconClose, 32, 32, 17, false, func() {})
		})
	})
	space(20)
	ui.Show(func() bool {
		revision()
		return a.Account.Configured && a.Account.Username == ""
	}, func() {
		assistCard(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(60), s.Padding(0, 22, 0, 22), s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Align(s.Start)).Children(func() {
					ui.Text("登录以查看全部设备").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt))
					ui.Text("登录 OpenGV 账户后，可管理并远程访问你的所有设备。").Style(s.FontSize(10), s.TextColor(colTxt2), s.NoWrap(true))
				})
				primaryButton("立即登录", 80, func() { a.setNav(navAccount) })
			})
		})
		space(20)
	})
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		appSection(a.deviceList)
	})
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.Gap(7)).Children(func() {
		chromeIcon(iconRefresh, 14, colBlue)
		ui.Text(func() string {
			revision()
			if a.DiscoveryStatus != "" {
				return a.DiscoveryStatus
			}
			return "正在监听局域网广播…"
		}).Style(s.FontSize(9), s.TextColor(colTxt3))
	})
}

func (a *App) deviceList() {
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
	deviceListRow(self, true, nil)
	space(12)
	if a.Account.Configured && slices.ContainsFunc(a.Account.Devices, func(d AccountDevice) bool { return !d.Current }) {
		deviceListHeading("我的其他设备")
		for _, d := range a.Account.Devices {
			if d.Current {
				continue
			}
			deviceListRow(Device{Name: d.Name}, false, a.selectAccountAction(d))
			space(8)
		}
	}
	lanCount := 0
	for _, d := range a.Devs {
		if !a.isLocalLANDevice(d) {
			lanCount++
		}
	}
	deviceListHeading(fmt.Sprintf("局域网设备 %d", lanCount))
	if lanCount == 0 {
		ui.Column().Style(s.Width(s.Fill), s.Height(170), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Background(colField), s.Radius(6), s.BorderWidth(1), s.BorderColor(colLine)).Children(func() {
			chromeIcon(iconDeviceGroup, 28, colBlue)
			ui.Text("暂未发现局域网设备").Style(s.FontSize(11), s.TextColor(colTxt2))
			ui.Text("确认对方已开启被控服务，或手动输入地址").Style(s.FontSize(9), s.TextColor(colTxt3))
		})
		return
	}
	for _, d := range a.Devs {
		if a.isLocalLANDevice(d) {
			continue
		}
		deviceListRow(d, false, func() { a.SelectDevice(d.Addr) })
		space(8)
	}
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

func (a *App) filesPage() {
	appSection(func() {
		title := "文件传输"
		if a.selected.Addr != "" && a.Addr == a.selected.Addr {
			title = a.selected.Name + " · 文件传输"
		}
		pageHeader(title, "本地与被控端之间上传、下载文件，目录优先显示")
	})
	space(14)
	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
		a.filePanel(true)
		a.filePanel(false)
	})
	space(12)
	ui.Row().Style(s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		primaryButton("上传 →", 112, a.upload)
		secondaryButton("← 下载", 112, a.download)
	})
	space(7)
	ui.Row().Style(s.Width(s.Fill), s.Height(18), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(func() string {
			revision()
			if a.Fs.Msg != "" {
				return a.Fs.Msg
			}
			return "选择文件后即可传输；传输过程中请勿断开连接"
		}).Style(s.FontSize(9), s.TextColor(colTxt3), s.NoWrap(true))
	})
}

func (a *App) filePanel(local bool) {
	title := "远程文件"
	if local {
		title = "本地文件"
	}
	path := ui.NewMemo(func() string {
		revision()
		dir := a.Fs.RemoteDir
		if local {
			dir = a.Fs.LocalDir
		}
		if dir == "" {
			return "/"
		}
		return dir
	})
	ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch), s.Background(colWhite), s.Radius(10), s.BorderWidth(1), s.BorderColor(colLine)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(64), s.Padding(10, 12), s.Align(s.Center), s.Gap(8), s.BorderColor(colLine), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Start)).Children(func() {
				ui.Text(title).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colTxt))
				ui.Text(path).Style(s.FontSize(9), s.TextColor(colTxt2), s.NoWrap(true))
			})
			secondaryButton("上级", 48, func() { a.filesUp(local) })
		})
		// Keep the selection in view while the model updates. Changing
		// directory starts at the top of the new listing.
		ui.DynamicOn(path.Get, func(string) {
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(5, 6)).Children(func() {
				appSection(func() {
					if local {
						a.fileRows(true, a.Fs.Local, a.Fs.SelL)
					} else {
						a.fileRows(false, a.Fs.Remote, a.Fs.SelR)
					}
				})
			})
		})
	})
}

func (a *App) fileRows(local bool, rows []FileRow, selected int) {
	order := orderedFiles(rows)
	if len(order) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.Height(120), s.Align(s.Center), s.Justify(s.Center), s.Gap(5)).Children(func() {
			ui.Text("□").Style(s.FontSize(22), s.TextColor(colTxt3))
			ui.Text("此目录为空").Style(s.FontSize(9), s.TextColor(colTxt3))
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
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 8, 0, 8), s.Align(s.Center), s.Gap(8), s.Background(bg), s.Radius(5)).OnClick(action(func() { a.selectFile(local, idx) })).Children(func() {
			ui.Text(icon).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(fg))
			ui.Text(f.Name).Style(s.FontSize(10), s.TextColor(fg), s.NoWrap(true))
			ui.Spacer()
			size := f.Size
			if size == "" && f.Dir {
				size = "文件夹"
			}
			ui.Text(size).Style(s.FontSize(8), s.TextColor(colTxt3), s.NoWrap(true))
		})
	}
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

func settingsCard(children func()) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16), s.Align(s.Stretch), s.Background(colWhite), s.Radius(10), s.BorderWidth(1), s.BorderColor(colLine)).Children(children)
}

func (a *App) settingsPage() {
	ui.Text("设置").Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(colTxt))
	space(16)
	ui.DynamicOn(func() int { revision(); return a.SettingsTab }, func(tab int) {
		ui.Row().Style(s.Width(s.Fill), s.Height(38), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			for tab, name := range []string{"常规", "安全", "高级设置", "键盘"} {
				selected := a.SettingsTab == tab
				fg, underline := colTxt2, colTxt3
				if selected {
					fg, underline = colBlue, colBlue
				}
				// Selected also paints the system accent. This light tab strip owns its colors.
				btn := ui.ButtonBase().Key(name).Style(s.Height(38), s.Padding(0, 8, 0, 8), s.MinWidth(46), s.NoShrink(true)).Label(name).
					Checked(selected).FocusRingColor(colBlue).OnClick(action(func() { a.selectSettingsTab(tab) }))
				btn.Style(s.Hover(s.Background(colBluePale)), s.Pressed(s.Background(colSel)))
				btn.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(6)).PassThrough(true).Children(func() {
						ui.Text(name).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
						ui.Box().Style(s.Width(s.Fill), s.Height(3), s.Background(underline)).PassThrough(true)
					})
				})
			}
		})
		space(12)
		// Each page owns its scroll offset; advanced diagnostics never push the basic card offscreen.
		ui.ScrollView().Key(fmt.Sprintf("settings-body-%d", tab)).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			switch tab {
			case settingsSecurityTab:
				a.settingsSecurity()
			case settingsKeyboardTab:
				appSection(a.settingsKeyboard)
			case settingsAdvancedTab:
				a.settingsAdvanced()
			default:
				appSection(a.settingsGeneral)
			}
		})
	})
}

func settingsDivider() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(colLine))
}

func settingsRow(icon *ui.SVG, title, subtitle string, on bool, action func()) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(64), s.Padding(8), s.Gap(12), s.Align(s.Center)).Children(func() {
		chromeIcon(icon, 24, colTxt)
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(3), s.Align(s.Stretch)).Children(func() {
			ui.Text(title).Style(s.FontSize(14), s.TextColor(colTxt))
			if subtitle != "" {
				ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(colTxt2))
			}
		})
		ui.Text(map[bool]string{true: "开", false: "关"}[on]).Style(s.FontSize(12), s.TextColor(colTxt2), s.NoWrap(true))
		switchControl(title, on, action)
	})
}

func (a *App) settingsChanged() {
	if a.OnSettingsChange != nil {
		a.OnSettingsChange()
	}
}

func (a *App) settingToggle(title, subtitle string, on bool, onClick func()) {
	settingsRow(iconSettings, title, subtitle, on, onClick)
}

func portRow(protocol, port, usage string, header bool) {
	fg := colTxt2
	if header {
		fg = colTxt3
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center)).Children(func() {
		ui.Text(protocol).Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(fg))
		ui.Spacer()
		ui.Text(port).Style(s.FontSize(10), s.TextColor(fg))
		ui.Box().Style(s.Width(70))
		ui.Text(usage).Style(s.FontSize(10), s.TextColor(fg))
		ui.Box().Style(s.Width(70))
	})
}

func (a *App) aboutPage() {
	pageHeader("关于 OpenGV", "开源远程桌面与游戏串流工具")
	space(16)
	hero := ui.Box().Style(s.Width(s.Fill), s.Height(126), s.Radius(14), s.NoShrink(true))
	if a.Updates.OnCheck != nil {
		hero.Style(s.Height(92), s.Radius(14, 14, 0, 0))
	}
	hero.Style(ui.GradientFill(ui.LinearGradient{From: colHero1, To: colHero2, Angle: 115}),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0x2D, 0x6B, 0xFF, 0.16)})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12, 22), s.Align(s.Center), s.Gap(16)).Children(func() {
			ui.Box().Style(s.Width(58), s.Height(58), s.Radius(16), s.Background(s.RGBA(0xFF, 0xFF, 0xFF, 0.18)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("↗").Style(s.FontSize(30), s.FontWeight(s.Bold), s.TextColor(colWhite))
			})
			ui.Column().Style(s.Grow(1), s.Gap(5), s.Align(s.Start)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Text("OpenGV").Style(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(colWhite))
					if a.Version != "" {
						label := a.Version
						if label[0] >= '0' && label[0] <= '9' {
							label = "v" + label
						}
						ui.Box().Style(s.Height(20), s.Padding(0, 8, 0, 8), s.Radius(10), s.Background(s.RGBA(0xFF, 0xFF, 0xFF, 0.18)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(label).Style(s.MaxWidth(170), s.SingleLine(true), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(colWhite)).Tooltip(label)
						})
					}
				})
				about := a.About
				if about == "" {
					about = "自由、开放、低延迟的远程桌面体验"
				}
				ui.Text(about).Style(s.FontSize(10), s.TextColor(s.RGB(0xE4, 0xEB, 0xFF)))
				ui.Text("Powered by Go").Style(s.FontSize(8), s.TextColor(s.RGB(0xD8, 0xE2, 0xFF)))
			})
		})
	})
	if a.Updates.OnCheck != nil {
		a.Updates.aboutRow()
		// Keep the update action visible when a session notice takes up space.
		ui.ScrollView().Key("about-details").Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			aboutDetails()
		})
		space(8)
	} else {
		aboutDetails()
		ui.Spacer()
	}
	ui.Text("OpenGV · 开源远程桌面").Style(s.FontSize(8), s.TextColor(colTxt3))
}

func aboutDetails() {
	space(16)
	ui.Text("技术栈").Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colTxt))
	space(8)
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
		ui.Row().Style(s.Width(s.Fill), s.Height(54), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			for j := 0; j < 2; j++ {
				item := tech[start+j]
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(9, 12), s.Gap(3), s.Align(s.Start), s.Justify(s.Center), s.Background(colField), s.Radius(8)).Children(func() {
					ui.Text(item[0]).Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(colTxt), s.NoWrap(true))
					ui.Text(item[1]).Style(s.FontSize(8), s.TextColor(colTxt2), s.NoWrap(true))
				})
			}
		})
		space(8)
	}
	space(4)
	ui.Text("能力清单").Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colTxt))
	space(6)
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(7), s.Background(colWhite), s.Radius(10), s.BorderWidth(1), s.BorderColor(colLine)).Children(func() {
		capabilities := []string{
			"桌面采集、H.264 编码与低延迟远程控制",
			"高清视频、系统音频与外设输入传输",
			"文件上传下载、远程终端与设备管理",
			"局域网自动发现、访问口令与隐私屏",
		}
		for _, capability := range capabilities {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(colBluePale), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("✓").Style(s.FontSize(8), s.FontWeight(s.Bold), s.TextColor(colBlueD))
				})
				ui.Text(capability).Style(s.FontSize(9), s.TextColor(colTxt2))
			})
		}
	})
}
