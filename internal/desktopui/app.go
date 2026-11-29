package desktopui

import (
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
	Window            WindowControls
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
	OnTool              func(name string)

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
	partnerPasswordMode     string // "", "code", or "ask"
	showPartnerModeDialog   bool

